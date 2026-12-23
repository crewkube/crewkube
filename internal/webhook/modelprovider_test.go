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
	"errors"
	"strings"
	"testing"

	authenticationv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// validator answers SubjectAccessReviews: only admin may read Secrets, and only the Secret openai-key.
func validator(t *testing.T, reviews *[]authorizationv1.SubjectAccessReviewSpec, fail bool) *ModelProviderValidator {
	t.Helper()
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		Create: func(_ context.Context, _ client.WithWatch, obj client.Object, _ ...client.CreateOption) error {
			if fail {
				return errors.New("api server down")
			}
			sar := obj.(*authorizationv1.SubjectAccessReview)
			*reviews = append(*reviews, sar.Spec)
			a := sar.Spec.ResourceAttributes
			sar.Status.Allowed = sar.Spec.User == "admin" && a.Verb == "get" && a.Resource == "secrets" && a.Name == "openai-key"
			return nil
		},
	}).Build()
	return &ModelProviderValidator{Client: c}
}

func request(t *testing.T, user string, p, old *crewkubev1alpha1.ModelProvider) admission.Request {
	t.Helper()
	raw := func(o *crewkubev1alpha1.ModelProvider) runtime.RawExtension {
		if o == nil {
			return runtime.RawExtension{}
		}
		data, _ := json.Marshal(o)
		return runtime.RawExtension{Raw: data}
	}
	return admission.Request{
		Namespace: "shop", UserInfo: authenticationv1.UserInfo{Username: user, Groups: []string{"devs"},
			Extra: map[string]authenticationv1.ExtraValue{"scope": {"x"}}},
		Object: raw(p), OldObject: raw(old),
	}
}

func provider(secret string) *crewkubev1alpha1.ModelProvider {
	p := &crewkubev1alpha1.ModelProvider{Name: "openai", Namespace: "shop",
		Spec: crewkubev1alpha1.ModelProviderSpec{Type: crewkubev1alpha1.ProviderOpenAI}}
	if secret != "" {
		p.Spec.CredentialRef = &crewkubev1alpha1.SecretKeyRef{Name: secret, Key: "api-key"}
	}
	return p
}

func TestModelProviderValidator(t *testing.T) {
	var reviews []authorizationv1.SubjectAccessReviewSpec
	v := validator(t, &reviews, false)
	for name, tc := range map[string]struct {
		user     string
		p, old   *crewkubev1alpha1.ModelProvider
		allowed  bool
		reviewed bool
	}{
		"no credential":               {"dev", provider(""), nil, true, false},
		"user can read the Secret":    {"admin", provider("openai-key"), nil, true, true},
		"user cannot read the Secret": {"dev", provider("openai-key"), nil, false, true},
		"other Secret":                {"admin", provider("billing-key"), nil, false, true},
		"update keeps the Secret":     {"dev", provider("openai-key"), provider("openai-key"), true, false},
		"update changes the Secret":   {"dev", provider("billing-key"), provider("openai-key"), false, true},
		"update adds a Secret":        {"dev", provider("openai-key"), provider(""), false, true},
	} {
		t.Run(name, func(t *testing.T) {
			reviews = nil
			resp := v.Handle(context.Background(), request(t, tc.user, tc.p, tc.old))
			if resp.Allowed != tc.allowed || (len(reviews) > 0) != tc.reviewed {
				t.Errorf("allowed %v (%s), reviews %d", resp.Allowed, resp.Result.Message, len(reviews))
			}
			if tc.reviewed {
				r := reviews[0]
				if r.User != tc.user || r.Groups[0] != "devs" || r.Extra["scope"][0] != "x" || r.ResourceAttributes.Namespace != "shop" {
					t.Errorf("the review is for the requesting user: %+v", r)
				}
			}
		})
	}
	if resp := validator(t, &reviews, true).Handle(context.Background(), request(t, "admin", provider("openai-key"), nil)); resp.Allowed {
		t.Error("a failed review refuses")
	}
	if resp := v.Handle(context.Background(), admission.Request{
		Object: runtime.RawExtension{Raw: []byte("{")}}); resp.Allowed {
		t.Error("an unreadable object is refused")
	}
}

func TestToolProviderValidator(t *testing.T) {
	var reviews []authorizationv1.SubjectAccessReviewSpec
	v := &ToolProviderValidator{Client: validator(t, &reviews, false).Client}
	tp := func(secret string) *crewkubev1alpha1.ToolProvider {
		p := &crewkubev1alpha1.ToolProvider{Name: "tools", Namespace: "shop",
			Spec: crewkubev1alpha1.ToolProviderSpec{Protocol: crewkubev1alpha1.ProtocolMCP, URL: "http://x.tools.svc/mcp"}}
		if secret != "" {
			p.Spec.CredentialRef = &crewkubev1alpha1.ToolCredentialRef{Name: secret, Key: "token"}
		}
		return p
	}
	req := func(user string, p, old *crewkubev1alpha1.ToolProvider) admission.Request {
		r := request(t, user, nil, nil)
		r.Object.Raw, _ = json.Marshal(p)
		if old != nil {
			r.OldObject.Raw, _ = json.Marshal(old)
		}
		return r
	}
	for name, tc := range map[string]struct {
		user    string
		p, old  *crewkubev1alpha1.ToolProvider
		allowed bool
	}{
		"no credential":               {"dev", tp(""), nil, true},
		"user can read the Secret":    {"admin", tp("openai-key"), nil, true},
		"user cannot read the Secret": {"dev", tp("openai-key"), nil, false},
		"update keeps the Secret":     {"dev", tp("openai-key"), tp("openai-key"), true},
		"update changes the Secret":   {"dev", tp("billing-key"), tp("openai-key"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if resp := v.Handle(context.Background(), req(tc.user, tc.p, tc.old)); resp.Allowed != tc.allowed {
				t.Errorf("allowed %v (%s)", resp.Allowed, resp.Result.Message)
			}
		})
	}
}

func TestSkillValidator(t *testing.T) {
	var reviews []authorizationv1.SubjectAccessReviewSpec
	v := &SkillValidator{Client: validator(t, &reviews, false).Client}
	skill := func(secret string) *crewkubev1alpha1.Skill {
		s := &crewkubev1alpha1.Skill{Name: "playbook", Namespace: "shop"}
		if secret == "inline" {
			s.Spec.Description, s.Spec.Instructions = "d", "i"
			return s
		}
		s.Spec.Source = &crewkubev1alpha1.SkillSource{OCI: crewkubev1alpha1.OCISkillSource{
			Reference: "registry.skills.svc:5000/legal/playbook@sha256:" + strings.Repeat("0", 64)}}
		if secret != "" {
			s.Spec.Source.OCI.PullSecretRef = &corev1.LocalObjectReference{Name: secret}
		}
		return s
	}
	req := func(user string, s, old *crewkubev1alpha1.Skill) admission.Request {
		r := request(t, user, nil, nil)
		r.Object.Raw, _ = json.Marshal(s)
		if old != nil {
			r.OldObject.Raw, _ = json.Marshal(old)
		}
		return r
	}
	for name, tc := range map[string]struct {
		user    string
		s, old  *crewkubev1alpha1.Skill
		allowed bool
	}{
		"inline skill":                     {"dev", skill("inline"), nil, true},
		"public registry":                  {"dev", skill(""), nil, true},
		"user can read the pull secret":    {"admin", skill("openai-key"), nil, true},
		"user cannot read the pull secret": {"dev", skill("openai-key"), nil, false},
		"update keeps the pull secret":     {"dev", skill("openai-key"), skill("openai-key"), true},
		"update changes the pull secret":   {"dev", skill("billing-key"), skill("openai-key"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if resp := v.Handle(context.Background(), req(tc.user, tc.s, tc.old)); resp.Allowed != tc.allowed {
				t.Errorf("allowed %v (%s)", resp.Allowed, resp.Result.Message)
			}
		})
	}
}
