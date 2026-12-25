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

package webhook

import (
	"context"
	"encoding/json"
	"testing"

	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const engineUser = "system:serviceaccount:crewkube-system:crewkube-flow-engine"

func flowRunValidator(t *testing.T) *FlowRunValidator {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = crewkubev1alpha1.AddToScheme(scheme)
	f := &crewkubev1alpha1.Flow{Name: "incident", Namespace: "shop", Spec: crewkubev1alpha1.FlowSpec{Steps: []crewkubev1alpha1.FlowStep{
		{Name: "classify", Call: &crewkubev1alpha1.StepTarget{Agent: "c"}},
		{Name: "approve", Approval: &crewkubev1alpha1.StepApproval{Approvers: []crewkubev1alpha1.Approver{
			{User: "alice"}, {Group: "oncall"}}}},
	}}}
	return &FlowRunValidator{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(f).Build(), Engine: engineUser}
}

func runRequest(t *testing.T, user string, groups []string, run, old *crewkubev1alpha1.FlowRun) admission.Request {
	t.Helper()
	raw := func(o *crewkubev1alpha1.FlowRun) runtime.RawExtension {
		if o == nil {
			return runtime.RawExtension{}
		}
		data, _ := json.Marshal(o)
		return runtime.RawExtension{Raw: data}
	}
	op := admissionv1.Create
	if old != nil {
		op = admissionv1.Update
	}
	return admission.Request{
		Operation: op, Namespace: "shop", UserInfo: authenticationv1.UserInfo{Username: user, Groups: groups},
		Object: raw(run), OldObject: raw(old)}
}

func waitingRun() *crewkubev1alpha1.FlowRun {
	return &crewkubev1alpha1.FlowRun{Name: "incident-1", Namespace: "shop",
		Spec: crewkubev1alpha1.FlowRunSpec{Flow: "incident", Input: &apiextensionsv1.JSON{Raw: []byte(`{"id":"INC-1"}`)},
			User: &crewkubev1alpha1.FlowRunUser{Username: "bob", Issuer: Kubernetes}},
		Status: crewkubev1alpha1.FlowRunStatus{Steps: []crewkubev1alpha1.FlowStepStatus{
			{Name: "classify", Phase: crewkubev1alpha1.StepSucceeded}, {Name: "approve", Phase: crewkubev1alpha1.StepAwaitingApproval}}}}
}

func approved(run *crewkubev1alpha1.FlowRun, step, user string) *crewkubev1alpha1.FlowRun {
	next := run.DeepCopy()
	next.Spec.Approvals = append(next.Spec.Approvals,
		crewkubev1alpha1.FlowApproval{Step: step, Decision: crewkubev1alpha1.Approve, User: user})
	return next
}

func TestFlowRunCreate(t *testing.T) {
	v := flowRunValidator(t)
	run := waitingRun()
	for _, c := range []struct {
		name, user string
		mutate     func(*crewkubev1alpha1.FlowRun)
		allowed    bool
	}{
		{"own user", "bob", func(*crewkubev1alpha1.FlowRun) {}, true},
		{"no user", "bob", func(r *crewkubev1alpha1.FlowRun) { r.Spec.User = nil }, true},
		{"another user", "mallory", func(*crewkubev1alpha1.FlowRun) {}, false},
		{"another issuer", "bob", func(r *crewkubev1alpha1.FlowRun) { r.Spec.User.Issuer = "https://login.example.com" }, false},
		{"the engine sets any user", engineUser, func(r *crewkubev1alpha1.FlowRun) {
			r.Spec.User.Issuer = "https://login.example.com"
			r.Annotations = map[string]string{annotationCaller: "system:serviceaccount:shop:api"}
		}, true},
		{"a caller annotation", "bob", func(r *crewkubev1alpha1.FlowRun) {
			r.Annotations = map[string]string{annotationCaller: "system:serviceaccount:shop:api"}
		}, false},
		{"approvals at creation", "bob", func(r *crewkubev1alpha1.FlowRun) {
			r.Spec.Approvals = []crewkubev1alpha1.FlowApproval{{Step: "approve", Decision: crewkubev1alpha1.Approve, User: "bob"}}
		}, false},
	} {
		r := run.DeepCopy()
		c.mutate(r)
		if got := v.Handle(context.Background(), runRequest(t, c.user, nil, r, nil)); got.Allowed != c.allowed {
			t.Errorf("%s: allowed %v, want %v (%v)", c.name, got.Allowed, c.allowed, got.Result)
		}
	}
}

func TestFlowRunApproval(t *testing.T) {
	v := flowRunValidator(t)
	run := waitingRun()
	ctx := context.Background()
	if got := v.Handle(ctx, runRequest(t, "alice", nil, approved(run, "approve", "alice"), run)); !got.Allowed {
		t.Errorf("an approver approves: %v", got.Result)
	}
	if got := v.Handle(ctx, runRequest(t, "carol", []string{"oncall"}, approved(run, "approve", "carol"), run)); !got.Allowed {
		t.Errorf("an approver by group approves: %v", got.Result)
	}
	for name, req := range map[string]admission.Request{
		"no approver":             runRequest(t, "mallory", []string{"devs"}, approved(run, "approve", "mallory"), run),
		"another approver's name": runRequest(t, "mallory", nil, approved(run, "approve", "alice"), run),
		"not an approval step":    runRequest(t, "alice", nil, approved(run, "classify", "alice"), run),
		"twice": runRequest(t, "carol", []string{"oncall"},
			approved(approved(run, "approve", "alice"), "approve", "carol"), approved(run, "approve", "alice")),
		"a changed approval": runRequest(t, "alice", nil, func() *crewkubev1alpha1.FlowRun {
			r := approved(run, "approve", "alice")
			r.Spec.Approvals[0].Decision = crewkubev1alpha1.Reject
			return r
		}(), approved(run, "approve", "alice")),
		"a changed input": runRequest(t, "alice", nil, func() *crewkubev1alpha1.FlowRun {
			r := run.DeepCopy()
			r.Spec.Input = &apiextensionsv1.JSON{Raw: []byte(`{"id":"INC-2"}`)}
			return r
		}(), run),
		"a step not waiting": runRequest(t, "alice", nil, approved(run, "approve", "alice"), func() *crewkubev1alpha1.FlowRun {
			r := run.DeepCopy()
			r.Status.Steps[1].Phase = crewkubev1alpha1.StepPending
			return r
		}()),
	} {
		if got := v.Handle(ctx, req); got.Allowed {
			t.Errorf("%s: allowed", name)
		}
	}
}
