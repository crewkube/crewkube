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
	var p, old crewkubev1alpha1.ModelProvider
	if err := decode(req, &p, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	var name, oldName string
	if ref := p.Spec.CredentialRef; ref != nil {
		name = ref.Name
	}
	if ref := old.Spec.CredentialRef; ref != nil {
		oldName = ref.Name
	}
	return checkSecretRef(ctx, v.Client, req, name, oldName)
}

// ToolProviderPath is where the API server sends ToolProvider admission reviews.
const ToolProviderPath = "/validate-crewkube-com-v1alpha1-toolprovider"

// ToolProviderValidator refuses a ToolProvider whose credential the requesting user cannot read, as
// for ModelProviders (0003 §3).
type ToolProviderValidator struct {
	Client client.Client
}

// Handle checks a create, and an update that changes the credential reference.
func (v *ToolProviderValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	var p, old crewkubev1alpha1.ToolProvider
	if err := decode(req, &p, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	var name, oldName string
	if ref := p.Spec.CredentialRef; ref != nil {
		name = ref.Name
	}
	if ref := old.Spec.CredentialRef; ref != nil {
		oldName = ref.Name
	}
	return checkSecretRef(ctx, v.Client, req, name, oldName)
}

// StateStorePath is where the API server sends StateStore admission reviews.
const StateStorePath = "/validate-crewkube-com-v1alpha1-statestore"

// StateStoreValidator refuses a StateStore whose credential the requesting user cannot read, as for
// ModelProviders: pointing a namespace's state at a database is as sensitive as its Secrets (0003 §4).
type StateStoreValidator struct {
	Client client.Client
}

// Handle checks a create, and an update that changes the credential reference.
func (v *StateStoreValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	var s, old crewkubev1alpha1.StateStore
	if err := decode(req, &s, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	return checkSecretRef(ctx, v.Client, req, s.Spec.CredentialRef.Name, old.Spec.CredentialRef.Name)
}

// SkillPath is where the API server sends Skill admission reviews.
const SkillPath = "/validate-crewkube-com-v1alpha1-skill"

// SkillValidator refuses a Skill whose registry pull secret the requesting user cannot read, as for
// ModelProviders: the pull secret is a credential too (0001 §5, Skills).
type SkillValidator struct {
	Client client.Client
}

// Handle checks a create, and an update that changes the pull secret reference.
func (v *SkillValidator) Handle(ctx context.Context, req admission.Request) admission.Response {
	var s, old crewkubev1alpha1.Skill
	if err := decode(req, &s, &old); err != nil {
		return admission.Errored(http.StatusBadRequest, err)
	}
	return checkSecretRef(ctx, v.Client, req, pullSecret(&s), pullSecret(&old))
}

// pullSecret is the name of a Skill's registry pull secret, or empty.
func pullSecret(s *crewkubev1alpha1.Skill) string {
	if s.Spec.Source == nil || s.Spec.Source.OCI.PullSecretRef == nil {
		return ""
	}
	return s.Spec.Source.OCI.PullSecretRef.Name
}

// decode reads the object and, on an update, the old object.
func decode(req admission.Request, obj, old any) error {
	if err := json.Unmarshal(req.Object.Raw, obj); err != nil {
		return err
	}
	if len(req.OldObject.Raw) > 0 {
		return json.Unmarshal(req.OldObject.Raw, old)
	}
	return nil
}

// checkSecretRef allows a reference to Secret name only if the requesting user may read it. No
// reference, or one unchanged by an update, needs no check.
func checkSecretRef(ctx context.Context, c client.Client, req admission.Request, name, oldName string) admission.Response {
	if name == "" || name == oldName {
		return admission.Allowed("")
	}
	extra := map[string]authorizationv1.ExtraValue{}
	for k, vals := range req.UserInfo.Extra {
		extra[k] = authorizationv1.ExtraValue(vals)
	}
	sar := &authorizationv1.SubjectAccessReview{Spec: authorizationv1.SubjectAccessReviewSpec{
		User: req.UserInfo.Username, UID: req.UserInfo.UID, Groups: req.UserInfo.Groups, Extra: extra,
		ResourceAttributes: &authorizationv1.ResourceAttributes{
			Namespace: req.Namespace, Verb: "get", Resource: "secrets", Name: name,
		},
	}}
	if err := c.Create(ctx, sar); err != nil {
		return admission.Errored(http.StatusInternalServerError, err)
	}
	if !sar.Status.Allowed {
		return admission.Denied(fmt.Sprintf("you cannot read Secret %s in namespace %s, so you cannot reference it", name, req.Namespace))
	}
	return admission.Allowed("")
}
