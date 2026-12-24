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
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

func writePolicy(t *testing.T, path string, f PolicyFile) {
	t.Helper()
	b, _ := json.Marshal(f)
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	var audit lockedBuffer
	e := newEnv(t, options{policyPath: path, audit: &audit}, fakemodel.Reply{Text: "fine"})
	ask := func() (int, string) {
		resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"a forbidden word"}`)
		return resp.StatusCode, body
	}
	if status, body := ask(); status != http.StatusOK {
		t.Fatalf("no policy file is no policy: %d %s", status, body)
	}

	// A required guardrail arrives without a restart.
	writePolicy(t, path, PolicyFile{Guardrails: map[string]*crewkubev1alpha1.Guardrails{"ask/v1": {
		Input: []crewkubev1alpha1.Guardrail{{Check: checkDenylist, Words: []string{"forbidden"}}}}}})
	e.gate.reloadPolicy()
	if status, body := ask(); status != http.StatusUnprocessableEntity || !strings.Contains(body, protocol.GuardrailViolation) {
		t.Errorf("the required guardrail applies: %d %s", status, body)
	}
	digest := e.gate.currentPolicy().digest
	if lines := audit.lines(t); digest == "" || lines[len(lines)-1]["policy"] != digest {
		t.Errorf("the audit line records the applied policy %q: %v", digest, lines[len(lines)-1])
	}
	if !strings.Contains(scrape(t, e.gate), `crewkube_gate_policy_applied{digest="`+digest+`"} 1`) {
		t.Error("the applied digest is a metric")
	}

	// An invalid file keeps the last good one.
	if err := os.WriteFile(path, []byte(`{"guardrails":{"ask/v1":{"input":[{"cel":"self.("}]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.gate.reloadPolicy()
	if e.gate.currentPolicy().digest != digest || !strings.Contains(scrape(t, e.gate), "crewkube_gate_policy_reload_errors_total 1") {
		t.Error("an invalid policy file is refused and counted")
	}

	writePolicy(t, path, PolicyFile{Suspended: "AgentPolicy production: models rule, spec.model"})
	e.gate.reloadPolicy()
	if status, body := ask(); status != http.StatusServiceUnavailable || !strings.Contains(body, protocol.PolicyViolation) ||
		!strings.Contains(body, "spec.model") {
		t.Errorf("a suspended agent refuses calls: %d %s", status, body)
	}
}

func TestPolicyCeilings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	g := toolGate(t, &protocol.Limits{ModelCalls: 10}, nil)
	g.cfg.PolicyPath = path
	writePolicy(t, path, PolicyFile{TimeoutSeconds: 5, Limits: protocol.Limits{ModelCalls: 3, ToolCalls: 2},
		MaxDelegationDepth: new(1), MaxAgentInvocations: 4})
	g.reloadPolicy()
	if g.timeout() != 5*time.Second {
		t.Errorf("timeout: %v", g.timeout())
	}
	// A caller's larger budget is capped, not refused.
	in, err := parseBudget("modelCalls=50,toolCalls=50,depth=5")
	if err != nil {
		t.Fatal(err)
	}
	b := g.newRunBudget(in)
	if got := b.runnerLimits(); got == nil || got.ModelCalls != 3 || got.ToolCalls != 2 {
		t.Errorf("the ceilings cap the agent's and the caller's limits: %+v", got)
	}
	if b.depth != 1 {
		t.Errorf("depth: %d", b.depth)
	}
	if ceiling(0, 3) != 3 || ceiling(5, 0) != 5 || ceiling(5, 3) != 3 || ceiling(2, 3) != 2 {
		t.Error("ceiling")
	}
}
