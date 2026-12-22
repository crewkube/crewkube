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

package controller

import (
	"errors"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const lookupInput = `{"type":"object","properties":{"orderId":{"type":"string"}},"required":["orderId"]}`

func toolAgent() *crewkubev1alpha1.Agent {
	a := testAgent()
	a.Spec.Tools = []crewkubev1alpha1.Tool{
		{Name: "summarize", Description: "Summarize logs.", Target: crewkubev1alpha1.ToolTarget{
			Agent: &crewkubev1alpha1.AgentTarget{Name: "log-summary"}}},
		{Name: "lookupOrder", Description: "Look up an order.", Target: crewkubev1alpha1.ToolTarget{
			Service: &crewkubev1alpha1.ServiceTarget{
				ServiceRef: crewkubev1alpha1.ServiceRef{Name: "orders", Port: 8080}, Path: "/orders/lookup",
				InputSchema: apiextensionsv1.JSON{Raw: []byte(lookupInput)}}}},
	}
	return a
}

func toolRefs() *references {
	peer := testAgent()
	peer.Name = "log-summary"
	return &references{
		agents:   map[string]*crewkubev1alpha1.Agent{"log-summary": peer},
		services: map[string]*corev1.Service{"orders": {Name: "orders", Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 8080}}}}},
	}
}

func TestToolsResolveToTheirTargets(t *testing.T) {
	a := toolAgent()
	a.Spec.Limits = &crewkubev1alpha1.Limits{Budget: &crewkubev1alpha1.Budget{MaxToolCalls: new(int32(5))}}
	e, err := effectiveConfig(a, testProvider(), toolRefs(), "r")
	if err != nil {
		t.Fatal(err)
	}
	tools := e.gate.Tools
	if len(tools) != 2 {
		t.Fatalf("tools: %+v", tools)
	}
	peer, svc := tools[0], tools[1]
	if peer.URL != "http://log-summary.shop.svc/v1/interfaces/ask/v1" || peer.Method != "POST" ||
		string(peer.InputSchema) != string(askInput) || peer.TokenFile != serviceAccountDir+peerTokenFile {
		t.Errorf("peer tool: %+v", peer)
	}
	if svc.URL != "http://orders.shop.svc:8080/orders/lookup" || svc.Method != "POST" ||
		svc.TokenFile != serviceAccountDir+"service-token-orders" || len(svc.OutputSchema) != 0 {
		t.Errorf("service tool: %+v", svc)
	}
	if e.gate.Limits == nil || e.gate.Limits.ToolCalls != 5 {
		t.Errorf("limits: %+v", e.gate.Limits)
	}

	objs, err := render(e, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	audiences := map[string]string{}
	for _, o := range objs {
		if d, ok := o.(*appsv1.Deployment); ok {
			for _, s := range d.Spec.Template.Spec.Volumes[0].Projected.Sources {
				if s.ServiceAccountToken != nil {
					audiences[s.ServiceAccountToken.Path] = s.ServiceAccountToken.Audience
				}
			}
		}
	}
	if audiences[peerTokenFile] != "crewkube.com/shop" || audiences["service-token-orders"] != "crewkube.com/shop/orders" {
		t.Errorf("token audiences: %v", audiences)
	}

	without, _ := effectiveConfig(testAgent(), testProvider(), nil, "r")
	if without.digest == e.digest {
		t.Error("tools must be part of the configuration digest")
	}
}

func TestToolsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, reason, message string
		change                func(*crewkubev1alpha1.Agent, *references)
	}{
		{"missing peer", "ToolTargetNotFound", "Agent log-summary does not exist",
			func(_ *crewkubev1alpha1.Agent, r *references) { delete(r.agents, "log-summary") }},
		{"missing interface", "ToolTargetNotFound", "Agent log-summary has no interface summarize/v2",
			func(a *crewkubev1alpha1.Agent, _ *references) {
				a.Spec.Tools[0].Target.Agent.Interface, a.Spec.Tools[0].Target.Agent.Version = "summarize", "v2"
			}},
		{"missing service", "ToolTargetNotFound", "Service orders does not exist",
			func(_ *crewkubev1alpha1.Agent, r *references) { delete(r.services, "orders") }},
		{"missing port", "ToolTargetNotFound", "Service orders has no port 9000",
			func(a *crewkubev1alpha1.Agent, _ *references) { a.Spec.Tools[1].Target.Service.ServiceRef.Port = 9000 }},
		{"itself", "InvalidTool", "an agent cannot call itself",
			func(a *crewkubev1alpha1.Agent, r *references) {
				a.Spec.Tools[0].Target.Agent.Name = a.Name
				r.agents[a.Name] = a
			}},
		{"bad schema", "InvalidTool", "tool lookupOrder: input schema",
			func(a *crewkubev1alpha1.Agent, _ *references) {
				a.Spec.Tools[1].Target.Service.InputSchema.Raw = []byte(`{"type":"nonsense"}`)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, refs := toolAgent(), toolRefs()
			tc.change(a, refs)
			_, err := effectiveConfig(a, testProvider(), refs, "r")
			var invalid *invalidSpec
			if !errors.As(err, &invalid) || invalid.reason != tc.reason || !strings.Contains(invalid.message, tc.message) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestSkillRequiresADeclaredTool(t *testing.T) {
	a, refs := toolAgent(), toolRefs()
	a.Spec.Skills = []crewkubev1alpha1.SkillRef{{Name: "incident-triage"}}
	s := testSkill()
	s.Spec.Requires = &crewkubev1alpha1.SkillRequirements{Tools: []string{"lookupOrder"}}
	refs.skills = map[string]*crewkubev1alpha1.Skill{s.Name: s}
	if _, err := effectiveConfig(a, testProvider(), refs, "r"); err != nil {
		t.Errorf("a declared required tool: %v", err)
	}
	s.Spec.Requires.Tools = []string{"refundOrder"}
	var invalid *invalidSpec
	if _, err := effectiveConfig(a, testProvider(), refs, "r"); !errors.As(err, &invalid) || invalid.reason != "SkillToolMissing" {
		t.Errorf("an undeclared required tool: %v", err)
	}
}
