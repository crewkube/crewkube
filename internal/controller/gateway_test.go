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
	"encoding/json"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
)

func TestInCluster(t *testing.T) {
	for raw, want := range map[string]bool{
		"http://ollama:11434/v1":                  true,
		"http://vllm.models.svc/v1":               true,
		"http://vllm.models.svc.cluster.local/v1": true,
		"https://api.openai.com/v1":               false,
		"http://10.0.0.5:8000/v1":                 false,
		"https://gateway.example.com/v1":          false,
		"://bad":                                  false,
	} {
		if got := inCluster(raw); got != want {
			t.Errorf("%s: %v", raw, got)
		}
	}
}

func TestViaGateway(t *testing.T) {
	p := testProvider()
	if viaGateway(p) {
		t.Error("an in-cluster provider without a key is called directly")
	}
	p.Spec.CredentialRef = &crewkubev1alpha1.SecretKeyRef{Name: "k", Key: "k"}
	if !viaGateway(p) {
		t.Error("a key needs the gateway")
	}
	if !viaGateway(&crewkubev1alpha1.ModelProvider{Spec: crewkubev1alpha1.ModelProviderSpec{Type: crewkubev1alpha1.ProviderGemini}}) {
		t.Error("a provider outside the cluster needs the gateway")
	}
}

func TestUsableBy(t *testing.T) {
	for annotation, want := range map[string]bool{
		"":                                      false,
		"modelprovider/openai":                  true,
		"agent/x, modelprovider/openai":         true,
		"*":                                     true,
		"modelprovider/openai2":                 false,
		"modelprovider/other,modelprovider/opn": false,
	} {
		s := &metav1.PartialObjectMetadata{Annotations: map[string]string{annotationUsableBy: annotation}}
		if got := usableBy(s, "modelprovider/openai"); got != want {
			t.Errorf("%q: %v", annotation, got)
		}
	}
}

func TestEffectiveViaGateway(t *testing.T) {
	p := testProvider()
	p.Spec.CredentialRef = &crewkubev1alpha1.SecretKeyRef{Name: "k", Key: "k"}
	e, err := effectiveConfig(testAgent(), p, nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	if e.gate.ModelURL != "http://crewkube-model-gateway.shop.svc/providers/local" ||
		e.gate.ModelTokenFile != serviceAccountDir+gatewayTokenFile {
		t.Errorf("gate file: %+v", e.gate)
	}
	direct, _ := effectiveConfig(testAgent(), testProvider(), nil, "r")
	if direct.digest == e.digest || direct.gate.ModelTokenFile != "" {
		t.Error("the route to the model is part of the configuration")
	}
}

// TestProviderTypes checks each type's protocol, upstream, and key header (0002 §5). The runner appends
// the protocol's route to the upstream through the gateway: chat/completions, or v1/messages for anthropic.
func TestProviderTypes(t *testing.T) {
	azure := "https://shop.openai.azure.com/openai/v1"
	for typ, want := range map[crewkubev1alpha1.ModelProviderType]struct{ protocol, upstream, keyHeader, url string }{
		crewkubev1alpha1.ProviderOpenAI:      {protocol.OpenAIChat, "https://api.openai.com/v1", keyAsBearer, ""},
		crewkubev1alpha1.ProviderAzureOpenAI: {protocol.OpenAIChat, azure, "api-key", azure},
		crewkubev1alpha1.ProviderGemini: {protocol.OpenAIChat,
			"https://generativelanguage.googleapis.com/v1beta/openai", keyAsBearer, ""},
		crewkubev1alpha1.ProviderOpenAICompatible: {protocol.OpenAIChat, "https://llm.example.com/v1", keyAsBearer,
			"https://llm.example.com/v1"},
		crewkubev1alpha1.ProviderAnthropic: {protocol.AnthropicMessages, "https://api.anthropic.com", "x-api-key", ""},
	} {
		t.Run(string(typ), func(t *testing.T) {
			p := testProvider()
			p.Spec.Type, p.Spec.URL = typ, want.url
			p.Spec.CredentialRef = &crewkubev1alpha1.SecretKeyRef{Name: "k", Key: "k"}
			e, err := effectiveConfig(testAgent(), p, nil, "r")
			if err != nil {
				t.Fatal(err)
			}
			if e.agent.Model.Protocol != want.protocol {
				t.Errorf("protocol %q, want %q", e.agent.Model.Protocol, want.protocol)
			}
			objs, err := renderGateway("shop", []*crewkubev1alpha1.ModelProvider{p}, time.Minute, testCluster)
			if err != nil {
				t.Fatal(err)
			}
			var f gate.GatewayFile
			for _, o := range objs {
				if cm, ok := o.(*corev1.ConfigMap); ok {
					_ = json.Unmarshal([]byte(cm.Data["config.json"]), &f)
				}
			}
			got := f.Providers["local"]
			if got.Protocol != want.protocol || got.Upstream != want.upstream || got.KeyHeader != want.keyHeader {
				t.Errorf("gateway provider %+v, want %+v", got, want)
			}
		})
	}
}

func TestRenderGateway(t *testing.T) {
	openai := &crewkubev1alpha1.ModelProvider{Name: "openai", Namespace: "shop",
		Spec: crewkubev1alpha1.ModelProviderSpec{Type: crewkubev1alpha1.ProviderOpenAI,
			CredentialRef: &crewkubev1alpha1.SecretKeyRef{Name: "openai-key", Key: "api-key"}}}
	litellm := &crewkubev1alpha1.ModelProvider{Name: "litellm", Namespace: "shop",
		Spec: crewkubev1alpha1.ModelProviderSpec{Type: crewkubev1alpha1.ProviderOpenAICompatible,
			URL: "http://litellm.gateways.svc:4000/v1", CredentialRef: &crewkubev1alpha1.SecretKeyRef{Name: "litellm", Key: "key"}}}
	azure := &crewkubev1alpha1.ModelProvider{Name: "azure", Namespace: "shop",
		Spec: crewkubev1alpha1.ModelProviderSpec{Type: crewkubev1alpha1.ProviderAzureOpenAI,
			URL: "https://res.openai.azure.com:8443/openai/v1"}}
	objs, err := renderGateway("shop", []*crewkubev1alpha1.ModelProvider{azure, litellm, openai}, 90*time.Second, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	if len(objs) != len(gatewayObjects("shop")) {
		t.Fatalf("render and removal list differ: %d vs %d", len(objs), len(gatewayObjects("shop")))
	}
	for i, o := range objs {
		if o.GetName() != gatewayObjects("shop")[i].GetName() {
			t.Errorf("object %d: %s vs %s", i, o.GetName(), gatewayObjects("shop")[i].GetName())
		}
	}

	var file gate.GatewayFile
	if err := json.Unmarshal([]byte(objs[3].(*corev1.ConfigMap).Data["config.json"]), &file); err != nil {
		t.Fatal(err)
	}
	if o := file.Providers["openai"]; o.Upstream != "https://api.openai.com/v1" || o.KeyHeader != "Authorization" ||
		o.KeyFile != "/etc/crewkube/keys/openai" || o.Protocol != "openai-chat" {
		t.Errorf("openai: %+v", o)
	}
	if a := file.Providers["azure"]; a.KeyFile != "" || a.Upstream != azure.Spec.URL {
		t.Errorf("azure without a key: %+v", a)
	}

	d := objs[4].(*appsv1.Deployment)
	pod := d.Spec.Template.Spec
	if *pod.TerminationGracePeriodSeconds != 105 {
		t.Errorf("grace period: the longest run plus 15 s, got %d", *pod.TerminationGracePeriodSeconds)
	}
	if *d.Spec.Replicas != 2 || pod.Containers[0].Args[0] != "--gateway-config="+gate.GatewayFilePath ||
		pod.Containers[0].Image != testCluster.gateImage || pod.AutomountServiceAccountToken != nil {
		t.Errorf("deployment: %+v", d.Spec)
	}
	keys := pod.Volumes[1].Projected.Sources
	if len(keys) != 2 || keys[0].Secret.Name != "litellm" || keys[0].Secret.Items[0].Path != "litellm" {
		t.Errorf("keys: %+v", keys)
	}

	in := objs[6].(*networkingv1.NetworkPolicy).Spec.Ingress
	if in[0].From[0].PodSelector.MatchLabels["app.kubernetes.io/name"] != "crewkube-agent" || in[0].From[0].NamespaceSelector != nil {
		t.Errorf("only agent Pods of the namespace reach the gateway: %+v", in[0])
	}
	egress := objs[7].(*networkingv1.NetworkPolicy).Spec.Egress
	var outside []int32
	for _, r := range egress {
		if len(r.To) == 2 && r.To[0].IPBlock != nil && r.To[0].IPBlock.CIDR == "0.0.0.0/0" {
			outside = append(outside, r.Ports[0].Port.IntVal)
		}
	}
	if len(outside) != 2 || outside[0] != 443 || outside[1] != 8443 {
		t.Errorf("only the ports of providers outside the cluster are open to any address: %v", outside)
	}

	again, _ := renderGateway("shop", []*crewkubev1alpha1.ModelProvider{azure, litellm}, time.Minute, testCluster)
	if again[4].(*appsv1.Deployment).Spec.Template.Annotations[annotationDigest] == d.Spec.Template.Annotations[annotationDigest] {
		t.Error("a changed provider list must roll the gateway out")
	}
}
