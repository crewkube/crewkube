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

package gate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"time"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// PolicyFilePath is where the operator mounts an agent's policy settings, outside its revision (0001 §7.4).
const PolicyFilePath = "/etc/crewkube/policy/policy.json"

// policyReload is how often the gate re-reads the policy file: the kubelet updates it without an event.
const policyReload = 10 * time.Second

// PolicyFile is what the AgentPolicies covering the agent add to its configuration. A change reaches the
// gate without a rollout: the operator writes it into a ConfigMap of its own, which the gate re-reads.
type PolicyFile struct {
	// Suspended, when set, says which Hard rule the agent violates; the gate refuses every call.
	Suspended string `json:"suspended,omitempty"`
	// Guardrails replace gate.json's for each "name/version": the Agent's merged with the required ones.
	Guardrails map[string]*crewkubev1alpha1.Guardrails `json:"guardrails,omitempty"`
	// Guards are the guard agents of the Guardrails, by GuardKey.
	Guards map[string]Guard `json:"guards,omitempty"`
	// Ceilings cap the agent's own limits and every budget a caller sends.
	TimeoutSeconds      int             `json:"timeoutSeconds,omitempty"`
	Limits              protocol.Limits `json:"limits,omitzero"`
	MaxDelegationDepth  *int            `json:"maxDelegationDepth,omitempty"`
	MaxAgentInvocations int             `json:"maxAgentInvocations,omitempty"`
	MaxCost             int64           `json:"maxCostMicros,omitempty"`
	// MemoryMaxRetentionSeconds caps every memory's record retention; 0 is no cap.
	MemoryMaxRetentionSeconds int `json:"memoryMaxRetentionSeconds,omitempty"`
	// MemoryMaxRecords caps every memory's capacity; 0 is no cap.
	MemoryMaxRecords int `json:"memoryMaxRecords,omitempty"`
	// MaxArtifactBytes caps limits.maxArtifactBytes; 0 is no cap.
	MaxArtifactBytes int64 `json:"maxArtifactBytes,omitempty"`
}

// policy is a validated policy file, as the gate applies it.
type policy struct {
	PolicyFile
	digest string
	guards map[protocol.Interface]*guards
}

// loadPolicy reads and checks a policy file; a missing file is no policy.
func loadPolicy(path string) (*policy, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return &policy{}, nil
	}
	if err != nil {
		return nil, err
	}
	p := &policy{guards: map[protocol.Interface]*guards{}}
	if err := json.Unmarshal(b, &p.PolicyFile); err != nil {
		return nil, err
	}
	for key, g := range p.Guardrails {
		gs, err := compileGuardrails(g)
		if err != nil {
			return nil, fmt.Errorf("interface %s: %w", key, err)
		}
		if gs == nil {
			gs = &guards{}
		}
		p.guards[interfaceOf(key)] = gs
	}
	if len(b) > 2 { // "{}" is no policy, with no digest
		sum := sha256.Sum256(b)
		p.digest = hex.EncodeToString(sum[:])[:12]
	}
	return p, nil
}

// reloadPolicy applies the policy file if it changed and is valid; an invalid one leaves the last good one.
func (g *Gate) reloadPolicy() {
	p, err := loadPolicy(g.cfg.PolicyPath)
	if err != nil {
		g.metrics.policyErrors.Inc()
		g.cfg.Audit.Warn("the policy file is invalid; the last valid one stays", "error", err.Error())
		return
	}
	if old := g.policy.Load(); old != nil && old.digest == p.digest {
		return
	}
	g.policy.Store(p)
	g.metrics.policyApplied.Reset()
	g.metrics.policyApplied.WithLabelValues(p.digest).Set(1)
}

// WatchPolicy re-reads the policy file until ctx ends; requests in flight keep the settings they began with.
func (g *Gate) WatchPolicy(ctx context.Context) {
	t := time.NewTicker(policyReload)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			g.reloadPolicy()
		}
	}
}

// currentPolicy is the policy the gate applies now; never nil.
func (g *Gate) currentPolicy() *policy {
	if p := g.policy.Load(); p != nil {
		return p
	}
	return &policy{}
}

// guardsOf are the interface's guardrails: the policy's merged ones when a policy sets them.
func (g *Gate) guardsOf(iface protocol.Interface, sc schemas) *guards {
	if gs, ok := g.currentPolicy().guards[iface]; ok {
		return gs
	}
	return sc.guards
}

// guardTarget finds a guard agent, in the policy first.
func (g *Gate) guardTarget(key string) (Guard, bool) {
	if t, ok := g.currentPolicy().Guards[key]; ok {
		return t, true
	}
	t, ok := g.cfg.Guards[key]
	return t, ok
}

// timeout is the agent's call deadline under the policy's ceiling.
func (g *Gate) timeout() time.Duration {
	if s := g.currentPolicy().TimeoutSeconds; s > 0 {
		return min(g.cfg.Timeout, time.Duration(s)*time.Second)
	}
	return g.cfg.Timeout
}

// ceiling is the lower of two limits, where 0 means none.
func ceiling(own, policy int64) int64 {
	if own == 0 || (policy > 0 && policy < own) {
		return policy
	}
	return own
}

// MergeGuards is both sets of guard agents, the second's taking precedence.
func MergeGuards(a, b map[string]Guard) map[string]Guard {
	out := map[string]Guard{}
	maps.Copy(out, a)
	maps.Copy(out, b)
	return out
}
