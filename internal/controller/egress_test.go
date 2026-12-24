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
	"testing"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/oci"
)

func TestServiceOf(t *testing.T) {
	for raw, want := range map[string]string{
		"http://orders/cgi-bin/lookup":                          "shop/orders",
		"http://orders.shop.svc:80/x":                           "shop/orders",
		"http://ollama.models:11434/v1":                         "models/ollama",
		"http://otel.monitoring.svc.cluster.local:4318":         "monitoring/otel",
		"oci://registry.skills.svc:5000/team/skill@sha256:0123": "skills/registry",
		"https://api.openai.com/v1":                             "",
		"http://10.0.0.7:8080":                                  "",
		"::bad":                                                 "",
	} {
		name, ok := serviceOf(raw, "shop")
		if got := name.String(); (ok && got != want) || (!ok && want != "") {
			t.Errorf("serviceOf(%q) = %q, %v; want %q", raw, got, ok, want)
		}
	}
}

func TestEgressPeers(t *testing.T) {
	svc := func(ns, name string, selector map[string]string) *corev1.Service {
		return &corev1.Service{Namespace: ns, Name: name,
			Spec: corev1.ServiceSpec{Selector: selector}}
	}
	reader := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(
		svc("shop", "orders", map[string]string{"app": "orders"}),
		svc("models", "ollama", map[string]string{"app": "ollama"}),
		svc("shop", "manual", nil), // endpoints set by hand: no Pods to name
	).Build()

	e := &effective{
		gate: gate.File{ModelURL: "http://ollama.models:11434/v1", Tools: []gate.Tool{
			{URL: "http://orders.shop.svc:80/lookup"},
			{URL: "http://billing.shop.svc/v1/interfaces/ask/v1", Peer: true},
			{URL: "http://orders.shop.svc:80/other"}, // the same Pods once
			{URL: "http://manual.shop.svc/x"},
			{URL: "http://missing.shop.svc/x"},
		}},
		ociSkills: []oci.FetchItem{{Reference: "registry.skills.svc:5000/team/skill@sha256:0123"}},
	}
	peers, err := egressPeers(t.Context(), reader, "shop", "keda", destinations(e, ""))
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(peers))
	for _, p := range peers {
		got = append(got, peerKey(p))
	}
	want := []string{"/app=orders", "/crewkube.com/agent=billing", "models/app=ollama"}
	if len(got) != len(want) {
		t.Fatalf("peers = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("peers = %v, want %v", got, want)
		}
	}
	// A peer in another namespace is selected there, one of the agent's namespace without a namespace selector.
	for _, p := range peers {
		if ns := p.NamespaceSelector; (ns != nil) != (peerKey(p)[0] != '/') {
			t.Errorf("namespace selector of %s: %+v", peerKey(p), ns)
		}
	}

	// Through the model gateway, the gateway's own Pods are admitted, not the provider's.
	e = &effective{viaGateway: true, gate: gate.File{ModelURL: gatewayURL("shop", "openai")}}
	peers, err = egressPeers(t.Context(), reader, "shop", "keda", destinations(e, "http://otel.monitoring:4318"))
	if err != nil {
		t.Fatal(err)
	}
	if len(peers) != 1 || peers[0].PodSelector.MatchLabels[labelName] != gatewayName {
		t.Errorf("gateway peers = %+v", peers)
	}
	if _, ok := serviceOf(gatewayURL("shop", "openai"), "x"); !ok {
		t.Error("the gateway URL must name its Service")
	}
}
