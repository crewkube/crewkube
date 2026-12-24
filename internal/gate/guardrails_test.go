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
	"slices"
	"strings"
	"testing"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

func mustGuards(t *testing.T, input ...crewkubev1alpha1.Guardrail) []guard {
	t.Helper()
	g, err := compileGuardrails(&crewkubev1alpha1.Guardrails{Input: input})
	if err != nil {
		t.Fatal(err)
	}
	return g.input
}

func TestBuiltInChecksFindTheirTypes(t *testing.T) {
	for text, want := range map[string]string{
		"-----BEGIN RSA PRIVATE KEY-----\nMIIE\n-----END RSA PRIVATE KEY-----":  "[REDACTED:secret]",
		"key AKIAIOSFODNN7EXAMPLE here":                                         "key [REDACTED:secret] here",
		"ghp_" + strings.Repeat("a", 36):                                        "[REDACTED:secret]",
		"sk-ant-" + strings.Repeat("b", 24):                                     "[REDACTED:secret]",
		"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fw": "[REDACTED:secret]",
		"mail ada@example.com":                                                  "mail [REDACTED:email]",
		"call +49 30 1234 5678":                                                 "call [REDACTED:phone]",
		"call (555) 123-4567":                                                   "call [REDACTED:phone]",
		"IBAN DE89 3704 0044 0532 0130 00":                                      "IBAN [REDACTED:iban]",
		"card 4111 1111 1111 1111":                                              "card [REDACTED:card]",
		"from 10.0.0.12 and 2001:db8::1":                                        "from [REDACTED:ip] and [REDACTED:ip]",
		// Look-alikes stay: a date, a card number that fails the Luhn check, an IBAN with a bad checksum.
		"on 2026-12-23":                    "on 2026-12-23",
		"card 4111 1111 1111 1112":         "card 4111 1111 1111 1112",
		"IBAN DE00 3704 0044 0532 0130 00": "IBAN DE00 3704 0044 0532 0130 00",
	} {
		list := mustGuards(t, crewkubev1alpha1.Guardrail{Check: "secrets", Action: actionRedact},
			crewkubev1alpha1.Guardrail{Check: "pii", Action: actionRedact})
		in, _ := json.Marshal(map[string]string{"text": text})
		out, blocked, _ := apply(list, in, nil)
		var got map[string]string
		_ = json.Unmarshal(out, &got)
		if blocked != "" || got["text"] != want {
			t.Errorf("%q: got %q (blocked %q), want %q", text, got["text"], blocked, want)
		}
	}
}

func TestGuardrailActionsAndOrder(t *testing.T) {
	in := json.RawMessage(`{"note":"write to ada@example.com","refund":{"amount":600},"items":["drop table"]}`)
	for name, tc := range map[string]struct {
		guards    []crewkubev1alpha1.Guardrail
		blocked   string
		decisions []string
		contains  string
	}{
		"flag passes and records":   {[]crewkubev1alpha1.Guardrail{{Check: "pii", Action: actionFlag}}, "", []string{"pii:flag"}, "ada@example.com"},
		"block stops at the first":  {[]crewkubev1alpha1.Guardrail{{Check: "pii"}, {CEL: "false"}}, "pii", []string{"pii:block"}, ""},
		"pii types limit the check": {[]crewkubev1alpha1.Guardrail{{Check: "pii", Types: []string{"iban"}}}, "", nil, ""},
		"size bytes":                {[]crewkubev1alpha1.Guardrail{{Check: checkSize, MaxBytes: new(int32(20))}}, checkSize, []string{"size:block"}, ""},
		"size length":               {[]crewkubev1alpha1.Guardrail{{Check: checkSize, MaxLength: new(int32(10))}}, checkSize, []string{"size:block"}, ""},
		"denylist word, any case": {[]crewkubev1alpha1.Guardrail{{Check: "denylist", Words: []string{"DROP"}, Action: actionRedact}},
			"", []string{"denylist:redact"}, "[REDACTED:denylist] table"},
		"denylist word is whole": {[]crewkubev1alpha1.Guardrail{{Check: "denylist", Words: []string{"tab"}}}, "", nil, ""},
		"denylist pattern":       {[]crewkubev1alpha1.Guardrail{{Check: "denylist", Patterns: []string{`ad[a-z]@`}}}, "denylist", []string{"denylist:block"}, ""},
		"cel rule holds":         {[]crewkubev1alpha1.Guardrail{{CEL: "self.refund.amount <= 1000"}}, "", nil, ""},
		"cel rule fails":         {[]crewkubev1alpha1.Guardrail{{CEL: "self.refund.amount <= 500"}}, checkCEL, []string{"cel:block"}, ""},
		"cel on a missing field": {[]crewkubev1alpha1.Guardrail{{CEL: "self.discount < 10"}}, checkCEL, []string{"cel:block"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			out, blocked, decisions := apply(mustGuards(t, tc.guards...), in, nil)
			if blocked != tc.blocked || !slices.Equal(decisions, tc.decisions) || !strings.Contains(string(out), tc.contains) {
				t.Errorf("got blocked %q, decisions %v, %s", blocked, decisions, out)
			}
		})
	}
}

func TestInvalidGuardrails(t *testing.T) {
	for _, g := range []crewkubev1alpha1.Guardrail{
		{CEL: "self.("}, {Check: "denylist", Patterns: []string{"("}}, {Check: checkSize, MaxBytes: new(int32(1)), Action: actionRedact},
	} {
		if CheckGuardrails(&crewkubev1alpha1.Guardrails{Output: []crewkubev1alpha1.Guardrail{g}}) == nil {
			t.Errorf("%+v is accepted", g)
		}
	}
}

func TestGuardrailsInTheGate(t *testing.T) {
	var audit lockedBuffer
	e := newEnv(t, options{audit: &audit, guardrails: &crewkubev1alpha1.Guardrails{
		Input:  []crewkubev1alpha1.Guardrail{{Check: "pii", Action: actionRedact}},
		Output: []crewkubev1alpha1.Guardrail{{Check: "secrets"}},
	}}, fakemodel.Reply{Text: "fine"}, fakemodel.Reply{Text: "the key is sk-proj-" + strings.Repeat("x", 30)})
	resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"I am ada@ex.io"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	if sent, _ := json.Marshal(e.model.Requests()[0].Body); strings.Contains(string(sent), "ada@ex.io") ||
		!strings.Contains(string(sent), "[REDACTED:email]") {
		t.Errorf("the model sees only the redacted input: %s", sent)
	}
	if got := audit.lines(t)[0]["guardrails"]; got == nil || got.([]any)[0] != "input/pii:redact" {
		t.Errorf("the decision is in the audit line, without the content: %v", got)
	}

	resp, body = call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	if resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, protocol.OutputBlocked) || strings.Contains(body, "sk-proj") {
		t.Errorf("a secret in the output is blocked: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(scrape(t, e.gate), `crewkube_guardrail_decisions_total{action="block",check="secrets",interface="ask",point="output",version="v1"} 1`) {
		t.Error("guardrail decisions are counted")
	}
}
