/*
Copyright 2026 The CrewKube Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	clienttesting "k8s.io/client-go/testing"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// secret is in every payload of the test objects; no page may show it.
const secret = "TOP-SECRET-PAYLOAD"

func dashboardObjects(t *testing.T) []runtime.Object {
	gv := crewkubev1alpha1.GroupVersion.String()
	now := metav1.NewTime(time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC))
	later := metav1.NewTime(now.Add(2 * time.Second))
	payload := apiextensionsv1.JSON{Raw: []byte(`{"text":"` + secret + `"}`)}
	agent := &crewkubev1alpha1.Agent{APIVersion: gv, Kind: "Agent",
		Name: "support", Namespace: "shop",
		Spec: crewkubev1alpha1.AgentSpec{Instructions: secret,
			Model:  crewkubev1alpha1.ModelRef{Provider: "local", Name: "qwen3"},
			Skills: []crewkubev1alpha1.SkillRef{{Name: "triage"}},
			Interfaces: []crewkubev1alpha1.Interface{{Name: "ask", Version: "v1", Instructions: secret,
				AllowedCallers: []crewkubev1alpha1.Caller{{ServiceAccount: "web"}, {Flow: "onboarding"}}}},
			Tools: []crewkubev1alpha1.Tool{{Name: "lookup", Target: crewkubev1alpha1.ToolTarget{
				Agent: &crewkubev1alpha1.AgentTarget{Name: "billing"}}}}},
		Status: crewkubev1alpha1.AgentStatus{Revision: 3, Conditions: []metav1.Condition{{Type: "Ready",
			Status: metav1.ConditionTrue,
			Reason: "Available", LastTransitionTime: now}}}}
	run := &crewkubev1alpha1.AgentRun{APIVersion: gv, Kind: "AgentRun",
		Name: "run-1", Namespace: "shop", CreationTimestamp: now,
		Labels: map[string]string{crewkubev1alpha1.RunLabelAgent: "support"},
		Spec: crewkubev1alpha1.AgentRunSpec{Agent: "support", Interface: "ask", Version: "v1", Caller: "web",
			Input: payload},
		Status: crewkubev1alpha1.AgentRunStatus{Phase: crewkubev1alpha1.RunFailed, StartTime: &now, CompletionTime: &later,
			Output: &payload, Error: &crewkubev1alpha1.RunError{Code: "ToolFailed", Detail: secret},
			Timeline: []crewkubev1alpha1.TimelineEntry{{Time: now, Phase: crewkubev1alpha1.RunRunning},
				{Time: later, Tool: "lookup", Status: 200, DurationMs: 412, PeerRunID: "peer-7"}},
			Approvals: map[string]crewkubev1alpha1.ToolCallApproval{"k": {Tool: "refund", Arguments: payload, Expires: later}}}}
	other := run.DeepCopy()
	other.Name, other.Labels = "run-of-billing", map[string]string{crewkubev1alpha1.RunLabelAgent: "billing"}
	skill := &crewkubev1alpha1.Skill{APIVersion: gv, Kind: "Skill",
		Name: "triage", Namespace: "shop",
		Spec:   crewkubev1alpha1.SkillSpec{Instructions: secret},
		Status: crewkubev1alpha1.SkillStatus{Description: "Sorts tickets.", Source: "inline"}}
	flow := &crewkubev1alpha1.Flow{APIVersion: gv, Kind: "Flow",
		Name: "onboarding", Namespace: "shop",
		Spec: crewkubev1alpha1.FlowSpec{Steps: []crewkubev1alpha1.FlowStep{{Name: "check"},
			{Name: "approve", DependsOn: []string{"check"}}}}}
	flowRun := &crewkubev1alpha1.FlowRun{APIVersion: gv, Kind: "FlowRun",
		Name: "onboarding-1", Namespace: "shop",
		Spec: crewkubev1alpha1.FlowRunSpec{Flow: "onboarding", Input: &payload},
		Status: crewkubev1alpha1.FlowRunStatus{Phase: crewkubev1alpha1.FlowRunAwaitingApproval, Outputs: secret,
			Steps: []crewkubev1alpha1.FlowStepStatus{{Name: "check", Phase: crewkubev1alpha1.StepSucceeded, Message: secret},
				{Name: "approve", Phase: crewkubev1alpha1.StepAwaitingApproval}}}}
	out := make([]runtime.Object, 0, 6)
	for _, o := range []any{agent, run, other, skill, flow, flowRun} {
		out = append(out, object(t, o))
	}
	return out
}

func fakeDynamic(t *testing.T) *dynamicfake.FakeDynamicClient {
	objects := dashboardObjects(t)
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), dashboardLists, objects...)
}

var dashboardLists = map[schema.GroupVersionResource]string{}

func init() {
	for _, kind := range []string{"Agent", "AgentRun", "Skill", "Flow", "FlowRun"} {
		resource := strings.ToLower(kind) + "s"
		dashboardLists[crewkubev1alpha1.GroupVersion.WithResource(resource)] = kind + "List"
	}
}

func serveDashboard(t *testing.T, d *dash) func(path string) (int, string) {
	srv := httptest.NewServer(nil)
	srv.Config.Handler = d.handler(srv.Listener.Addr().String())
	t.Cleanup(srv.Close)
	return func(path string) (int, string) {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
}

// TestDashboardPages: every page renders from the viewer's API reads, and none shows a payload.
func TestDashboardPages(t *testing.T) {
	dyn := fakeDynamic(t)
	get := serveDashboard(t, &dash{dyn: dyn, namespace: "shop"})
	for _, c := range []struct {
		path string
		want []string
	}{
		{"/", []string{"support", "Ready", "ask/v1", "serviceaccount web", "flow onboarding", "agent billing", "tool lookup",
			"triage", "Sorts tickets.", "approve ← check", "onboarding-1", "AwaitingApproval"}},
		{"/agents/support", []string{"Available", "local qwen3", `href="/runs/run-1"`, "Failed", "2s"}},
		{"/runs/run-1", []string{"ToolFailed", "lookup", "412 ms", "peer-7", "refund", "waiting", "web"}},
		{"/flowruns/onboarding-1", []string{"check", "Succeeded", "approve", "AwaitingApproval"}},
	} {
		status, body := get(c.path)
		if status != http.StatusOK {
			t.Fatalf("%s: %d %s", c.path, status, body)
		}
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: no %q", c.path, w)
			}
		}
		if strings.Contains(body, secret) {
			t.Errorf("%s shows a payload", c.path)
		}
	}
	if _, body := get("/agents/support"); strings.Contains(body, "run-of-billing") {
		t.Error("another agent's run listed")
	}
	if status, _ := get("/runs/nope"); status != http.StatusNotFound {
		t.Errorf("unknown run: %d", status)
	}
}

// TestDashboardRBAC: what the viewer may not list is a note, the rest of the page still renders.
func TestDashboardRBAC(t *testing.T) {
	dyn := fakeDynamic(t)
	dyn.PrependReactor("list", "skills", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "crewkube.com", Resource: "skills"}, "", nil)
	})
	dyn.PrependReactor("list", "agentruns", func(clienttesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "crewkube.com", Resource: "agentruns"}, "", nil)
	})
	get := serveDashboard(t, &dash{dyn: dyn, namespace: "shop"})
	if status, body := get("/"); status != http.StatusOK || !strings.Contains(body, "may not list skills") ||
		!strings.Contains(body, "support") {
		t.Errorf("overview: %d %s", status, body)
	}
	status, body := get("/agents/support")
	if status != http.StatusOK || !strings.Contains(body, "may not list agentruns") {
		t.Errorf("agent: %d %s", status, body)
	}
}

// TestDashboardHost: a page answers only for its own address, never through another host name.
func TestDashboardHost(t *testing.T) {
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), dashboardLists)
	d := &dash{dyn: dyn, namespace: "shop"}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://evil.example.com/", nil)
	d.handler("127.0.0.1:8000").ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("another host: %d", rec.Code)
	}
}
