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
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

func testMemory(mode crewkubev1alpha1.MemoryMode) *crewkubev1alpha1.AgentMemory {
	return &crewkubev1alpha1.AgentMemory{Name: "customer", Namespace: "shop", Spec: crewkubev1alpha1.AgentMemorySpec{
		Description: "What we know about a customer.",
		Retention:   &crewkubev1alpha1.MemoryRetention{TTL: &metav1.Duration{Duration: 48 * time.Hour}},
		Access: []crewkubev1alpha1.MemoryAccess{
			{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "support"}}, Mode: mode},
			{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "other"}}, Mode: crewkubev1alpha1.MemoryReadWrite},
		}}}
}

// TestMemoryAccess: the effective mode is the lower of both sides; a missing or ungranting memory and a
// missing store hold the Agent back; the store shares the session store's password when it is the same.
func TestMemoryAccess(t *testing.T) {
	a := testAgent()
	a.Labels = map[string]string{"app": "support"}
	a.Spec.Memory = []crewkubev1alpha1.MemoryRef{{Name: "customer", Mode: crewkubev1alpha1.MemoryReadWrite}}
	store := &crewkubev1alpha1.StateStore{Spec: crewkubev1alpha1.StateStoreSpec{Type: crewkubev1alpha1.StateStorePostgreSQL,
		URL: "postgresql://pg.data.svc:5432/crewkube", Username: "crewkube_shop",
		CredentialRef: crewkubev1alpha1.SecretKeyRef{Name: "pg", Key: "password"}}}
	add := func(m *crewkubev1alpha1.AgentMemory, s *crewkubev1alpha1.StateStore) (*effective, string) {
		e := &effective{toolSecrets: map[string]corev1.SecretKeySelector{}}
		e.gate.SessionStore = &gate.StoreConfig{URL: store.Spec.URL, Username: store.Spec.Username}
		refs := &references{memories: map[string]*crewkubev1alpha1.AgentMemory{}, memoryStore: s}
		if m != nil {
			refs.memories[m.Name] = m
		}
		var invalid *invalidSpec
		if err := e.addMemories(a, refs); errors.As(err, &invalid) {
			return e, invalid.reason
		} else if err != nil {
			t.Fatal(err)
		}
		return e, ""
	}
	if _, reason := add(nil, store); reason != "MemoryAccessDenied" {
		t.Errorf("missing memory: %q", reason)
	}
	a.Labels["app"] = "billing"
	if _, reason := add(testMemory(crewkubev1alpha1.MemoryRead), store); reason != "MemoryAccessDenied" {
		t.Errorf("not granted: %q", reason)
	}
	a.Labels["app"] = "support"
	if _, reason := add(testMemory(crewkubev1alpha1.MemoryRead), nil); reason != "MemoryStoreUnavailable" {
		t.Errorf("no store: %q", reason)
	}
	e, reason := add(testMemory(crewkubev1alpha1.MemoryRead), store)
	if m := e.gate.Memories; reason != "" || len(m) != 1 || m[0].Write || m[0].TTLSeconds != 48*3600 || m[0].MaxRecords != 1000 ||
		m[0].Partition != "user" || e.gate.MemoryStore.PasswordFile != serviceAccountDir+sessionStoreFile {
		t.Errorf("granted read: %q %+v %+v", reason, e.gate.Memories, e.gate.MemoryStore)
	}
	if e, _ := add(testMemory(crewkubev1alpha1.MemoryReadWrite), store); !e.gate.Memories[0].Write {
		t.Error("both sides readWrite: the agent may write")
	}
	a.Spec.Memory[0].Mode = crewkubev1alpha1.MemoryRead
	if e, _ := add(testMemory(crewkubev1alpha1.MemoryReadWrite), store); e.gate.Memories[0].Write {
		t.Error("the Agent asks for read only")
	}
	a.Spec.Tools = []crewkubev1alpha1.Tool{{Name: "customer_lookup"}}
	if _, reason := add(testMemory(crewkubev1alpha1.MemoryRead), store); reason != "InvalidTool" {
		t.Errorf("tool named like a memory tool: %q", reason)
	}
}

func TestMemoryPolicy(t *testing.T) {
	a := testAgent()
	a.Labels = map[string]string{"app": "support"}
	a.Spec.Memory = []crewkubev1alpha1.MemoryRef{{Name: "customer"}}
	e := &effective{}
	e.gate.Memories = []gate.Memory{{Name: "customer", TTLSeconds: 48 * 3600}}
	rule := func(name string, max time.Duration) crewkubev1alpha1.AgentPolicy {
		return testPolicy(name, func(s *crewkubev1alpha1.AgentPolicySpec) {
			s.Memory = &crewkubev1alpha1.MemoryRule{Enforcement: crewkubev1alpha1.EnforcementSoft, MaxRetention: metav1.Duration{Duration: max}}
		})
	}
	res := e.evaluatePolicies(a, []crewkubev1alpha1.AgentPolicy{rule("week", 168*time.Hour), rule("day", 24*time.Hour)}, &references{})
	if strings.Join(res.violations, "|") != "AgentPolicy day: memory rule, spec.memory[0]" || res.file.MemoryMaxRetentionSeconds != 24*3600 {
		t.Errorf("violations %q, cap %d", res.violations, res.file.MemoryMaxRetentionSeconds)
	}
	ttls := memoryTTLs([]crewkubev1alpha1.AgentMemory{*testMemory(crewkubev1alpha1.MemoryRead), {Name: "plain"}})
	if ttls["customer"] != 48*time.Hour || ttls["plain"] != defaultMemoryTTL {
		t.Errorf("ttls %v", ttls)
	}
}
