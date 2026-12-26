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
	"slices"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// TestKnowledgeAccess: a missing or ungranting knowledge, a name shared with a memory or a tool, and a
// missing store hold the Agent back; editors become ServiceAccount subjects.
func TestKnowledgeAccess(t *testing.T) {
	a := testAgent()
	a.Labels = map[string]string{"app": "support"}
	a.Spec.Knowledge = []crewkubev1alpha1.KnowledgeRef{{Name: "billing"}}
	store := &crewkubev1alpha1.StateStore{Spec: crewkubev1alpha1.StateStoreSpec{Type: crewkubev1alpha1.StateStorePostgreSQL,
		URL: "postgresql://pg.data.svc:5432/crewkube", Username: "crewkube_shop",
		CredentialRef: crewkubev1alpha1.SecretKeyRef{Name: "pg", Key: "password"}}}
	billing := &crewkubev1alpha1.AgentKnowledge{Name: "billing", Namespace: "shop", Spec: crewkubev1alpha1.AgentKnowledgeSpec{
		Description: "Plans and prices.",
		Retention:   &crewkubev1alpha1.KnowledgeRetention{TTL: metav1.Duration{Duration: time.Hour}},
		Editors:     []crewkubev1alpha1.KnowledgeEditor{{ServiceAccount: "billing-sync"}},
		Access:      []crewkubev1alpha1.KnowledgeAccess{{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "support"}}}},
	}}
	memories := map[string]*crewkubev1alpha1.AgentMemory{}
	add := func(k *crewkubev1alpha1.AgentKnowledge, s *crewkubev1alpha1.StateStore) (*effective, string) {
		e := &effective{toolSecrets: map[string]corev1.SecretKeySelector{}}
		refs := &references{knowledge: map[string]*crewkubev1alpha1.AgentKnowledge{}, memories: memories, memoryStore: s}
		if k != nil {
			refs.knowledge[k.Name] = k
		}
		var invalid *invalidSpec
		if err := e.addMemories(a, refs); errors.As(err, &invalid) {
			return e, invalid.reason
		} else if err != nil {
			t.Fatal(err)
		}
		return e, ""
	}
	if _, reason := add(nil, store); reason != "KnowledgeAccessDenied" {
		t.Errorf("missing knowledge: %q", reason)
	}
	a.Labels["app"] = "triage"
	if _, reason := add(billing, store); reason != "KnowledgeAccessDenied" {
		t.Errorf("not granted: %q", reason)
	}
	a.Labels["app"] = "support"
	if _, reason := add(billing, nil); reason != "MemoryStoreUnavailable" {
		t.Errorf("no store: %q", reason)
	}
	e, reason := add(billing, store)
	if k := e.gate.Knowledge; reason != "" || len(k) != 1 || k[0].MaxRecords != 10000 || k[0].TTLSeconds != 3600 ||
		!slices.Equal(k[0].Editors, []string{"system:serviceaccount:shop:billing-sync"}) || e.gate.MemoryStore == nil {
		t.Errorf("granted: %q %+v", reason, e.gate.Knowledge)
	}

	a.Spec.Tools = []crewkubev1alpha1.Tool{{Name: "billing_lookup"}}
	if _, reason := add(billing, store); reason != reasonInvalidTool {
		t.Errorf("a tool with the knowledge's prefix: %q", reason)
	}
	a.Spec.Tools = nil
	a.Spec.Memory = []crewkubev1alpha1.MemoryRef{{Name: "billing"}}
	memories["billing"] = testMemory(crewkubev1alpha1.MemoryRead)
	memories["billing"].Name = "billing"
	if _, reason := add(billing, store); reason != reasonInvalidTool {
		t.Errorf("a memory of the same name: %q", reason)
	}
}
