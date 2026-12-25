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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"

	admissionv1 "k8s.io/api/admission/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// FlowRunPath is where the API server sends FlowRun admission reviews.
const FlowRunPath = "/validate-crewkube-com-v1alpha1-flowrun"

// Kubernetes is the issuer of a user context that names a Kubernetes user (proposal 0005 §2.3).
const Kubernetes = "kubernetes"

const annotationCaller = "crewkube.com/caller"

// FlowRunValidator guards what RBAC cannot (proposal 0005 §2.1, §2.3): an approval names the
// requesting user, who must be an approver of a waiting step, and is never changed afterwards; a run's
// user is the requesting Kubernetes user; flow, input, and user never change. Only the flow engine
// sets another user or the caller annotation, because it has checked the caller itself.
type FlowRunValidator struct {
	Client client.Client
	// Engine is the flow engine's username, system:serviceaccount:<namespace>:<name>.
	Engine string
}

// Handle checks a create or an update of a FlowRun's spec and annotations; status updates do not come here.
func (v *FlowRunValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	var run, old crewkubev1alpha1.FlowRun
	if err := decode(req, &run, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	engine := v.Engine != "" && req.UserInfo.Username == v.Engine
	if !engine && run.Annotations[annotationCaller] != old.Annotations[annotationCaller] {
		return admission.Denied("only the flow engine sets " + annotationCaller)
	}
	if req.Operation == admissionv1.Create {
		if u := run.Spec.User; u != nil && !engine && (u.Username != req.UserInfo.Username || u.Issuer != Kubernetes) {
			return admission.Denied(fmt.Sprintf("spec.user may only name you: {username: %s, issuer: %s}",
				req.UserInfo.Username, Kubernetes))
		}
		if len(run.Spec.Approvals) > 0 {
			return admission.Denied("a new run has no approvals")
		}
		return admission.Allowed("")
	}
	if run.Spec.Flow != old.Spec.Flow || !sameJSON(run.Spec.Input, old.Spec.Input) || !sameUser(run.Spec.User, old.Spec.User) {
		return admission.Denied("flow, input, and user of a run cannot change")
	}
	if len(run.Spec.Approvals) < len(old.Spec.Approvals) ||
		!slices.Equal(run.Spec.Approvals[:len(old.Spec.Approvals)], old.Spec.Approvals) {
		return admission.Denied("approvals are only added, never changed or removed")
	}
	added := run.Spec.Approvals[len(old.Spec.Approvals):]
	if len(added) == 0 {
		return admission.Allowed("")
	}
	var f crewkubev1alpha1.Flow
	if err := v.Client.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Spec.Flow}, &f); err != nil {
		return admission.Errored(http.StatusInternalServerError, err)
	}
	given := map[string]bool{}
	for _, a := range old.Spec.Approvals {
		given[a.Step] = true
	}
	for _, a := range added {
		if a.User != req.UserInfo.Username {
			return admission.Denied(fmt.Sprintf("an approval names its approver: user must be %s", req.UserInfo.Username))
		}
		if given[a.Step] {
			return admission.Denied("step " + a.Step + " is decided already")
		}
		given[a.Step] = true
		i := slices.IndexFunc(f.Spec.Steps, func(s crewkubev1alpha1.FlowStep) bool { return s.Name == a.Step })
		if i < 0 || f.Spec.Steps[i].Approval == nil {
			return admission.Denied("step " + a.Step + " is no approval step of Flow " + f.Name)
		}
		if !approver(f.Spec.Steps[i].Approval.Approvers, req.UserInfo.Username, req.UserInfo.Groups) {
			return admission.Denied(fmt.Sprintf("%s is no approver of step %s", req.UserInfo.Username, a.Step))
		}
		j := slices.IndexFunc(old.Status.Steps, func(s crewkubev1alpha1.FlowStepStatus) bool { return s.Name == a.Step })
		if j < 0 || old.Status.Steps[j].Phase != crewkubev1alpha1.StepAwaitingApproval {
			return admission.Denied("step " + a.Step + " is not waiting for approval")
		}
	}
	return admission.Allowed("")
}

func approver(approvers []crewkubev1alpha1.Approver, user string, groups []string) bool {
	return slices.ContainsFunc(approvers, func(a crewkubev1alpha1.Approver) bool {
		return a.User != "" && a.User == user || a.Group != "" && slices.Contains(groups, a.Group)
	})
}

func sameJSON(a, b *apiextensionsv1.JSON) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	var cx, cy bytes.Buffer
	_ = json.Compact(&cx, x)
	_ = json.Compact(&cy, y)
	return bytes.Equal(cx.Bytes(), cy.Bytes())
}

func sameUser(a, b *crewkubev1alpha1.FlowRunUser) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}
