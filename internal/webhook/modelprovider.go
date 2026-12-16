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

// Package webhook holds CrewKube's validating admission webhook (0001 §8): it checks Secret
// references against the requesting user and never mutates, so GitOps tools see no drift.
package webhook

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	authorizationv1 "k8s.io/api/authorization/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// ModelProviderPath is where the API server sends ModelProvider admission reviews.
const ModelProviderPath = "/validate-crewkube-com-v1alpha1-modelprovider"

// +kubebuilder:rbac:groups=authorization.k8s.io,resources=subjectaccessreviews,verbs=create

// ModelProviderValidator refuses a ModelProvider whose credential the requesting user cannot read:
// creating a provider must never be a way to use a Secret (0001 §7.2).
type ModelProviderValidator struct {
	Client client.Client
}

// Handle checks a create, and an update that changes the credential reference.
func (v *ModelProviderValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	var p crewkubev1alpha1.ModelProvider
	if err := json.Unmarshal(req.Object.Raw, &p); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	ref := p.Spec.CredentialRef
	if ref == nil {
		return admission.Allowed("")
	}
	if len(req.OldObject.Raw) > 0 {
		var old crewkubev1alpha1.ModelProvider
		if err := json.Unmarshal(req.OldObject.Raw, &old); err != nil {
			return admission.Errored(http.StatusBadRequest, err)
		}
		if old.Spec.CredentialRef != nil && old.Spec.CredentialRef.Name == ref.Name {
			return admission.Allowed("")
		}
	}
	extra := map[string]authorizationv1.ExtraValue{}
	for k, vals := range req.UserInfo.Extra {
		extra[k] = authorizationv1.ExtraValue(vals)
	}
	sar := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
		User: req.UserInfo.Username, UID: req.UserInfo.UID, Groups: req.UserInfo.Groups, Extra: extra,
		ResourceAttributes: &authorizationv1.ResourceAttributes{
			Namespace: req.Namespace, Verb: "get", Resource: "secrets", Name: ref.Name,
		},
	}}
	if err := v.Client.Create(ctx, sar); err != nil {
		return admission.Errored(http.StatusInternalServerError, err)
	}
	if !sar.Status.Allowed {
		return admission.Denied(fmt.Sprintf("you cannot read Secret %s in namespace %s, so you cannot reference it", ref.Name, req.Namespace))
	}
	return admission.Allowed("")
}
