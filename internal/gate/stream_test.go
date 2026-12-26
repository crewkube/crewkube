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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// streamCall asks the interface for a stream, after the gate has read the runner's descriptor.
func streamCall(t *testing.T, e *env, path, body string, headers map[string]string) (*http.Response, string) {
	t.Helper()
	if resp, err := http.Get(e.public.URL + "/health/ready"); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("not ready: %v", err)
	}
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func TestStreamDeltasThenOutput(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Text: "Order 4711 is on its way."})
	resp, body := streamCall(t, e, "/v1/interfaces/ask/v1", `{"prompt":"4711?"}`, nil)
	want := "event: delta\ndata: {\"text\":\"Order 4711 i\"}\n\nevent: delta\ndata: {\"text\":\"s on its way.\"}\n\n" +
		"event: output\ndata: {\"text\":\"Order 4711 is on its way.\"}\n\n"
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" || body != want {
		t.Fatalf("got %d %q", resp.StatusCode, body)
	}
	if resp.Header.Get("Crewkube-Run-Id") == "" {
		t.Error("no run ID")
	}
	if req := e.model.Requests()[0].Body; req["stream"] != true {
		t.Errorf("the runner did not stream the model call: %v", req)
	}
}

func TestStreamWithoutDeltas(t *testing.T) {
	for name, o := range map[string]options{
		"blocking output guardrail": {guardrails: &crewkubev1alpha1.Guardrails{
			Output: []crewkubev1alpha1.Guardrail{{Check: "secrets", Action: "block"}}}},
		"runner without streaming": {runnerURL: "nostream"},
	} {
		t.Run(name, func(t *testing.T) {
			if o.runnerURL == "nostream" {
				o.runnerURL = noStreamRunner(t)
			}
			e := newEnv(t, o, fakemodel.Reply{Text: "Order 4711 is on its way."})
			resp, body := streamCall(t, e, "/v1/interfaces/ask/v1", `{"prompt":"4711?"}`, nil)
			if resp.StatusCode != http.StatusOK || body != "event: output\ndata: {\"text\":\"Order 4711 is on its way.\"}\n\n" {
				t.Errorf("got %d %q", resp.StatusCode, body)
			}
		})
	}
}

// noStreamRunner is a runner that serves only /v1/execute: it answers every execution with one text.
func noStreamRunner(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/ready", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.Capabilities{Contract: protocol.ContractVersion, Harness: "plain",
			Protocols: []string{protocol.OpenAIChat}, MaxConcurrency: 4})
	})
	mux.HandleFunc("POST /v1/execute", func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"output": map[string]string{"text": "Order 4711 is on its way."}})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestStreamFailures(t *testing.T) {
	// Before the first event, a failure is a plain problem.
	e := newEnv(t, options{}, fakemodel.Reply{Status: http.StatusServiceUnavailable})
	resp, body := streamCall(t, e, "/v1/interfaces/ask/v1", `{"prompt":"4711?"}`, nil)
	if resp.StatusCode != http.StatusServiceUnavailable || code(t, body) != protocol.ModelUnavailable {
		t.Errorf("model down: %d %s", resp.StatusCode, body)
	}
	// After deltas, the error is the stream's last event and nothing else follows.
	e = newEnv(t, options{}, fakemodel.Reply{Text: "not json"})
	resp, body = streamCall(t, e, "/v1/interfaces/classify/v1", `{"prompt":"4711?"}`, nil)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(body, "event: delta") ||
		!strings.HasSuffix(body, "\n\n") || !strings.Contains(body, "event: error\ndata: {\"title\":\"Bad Gateway\",\"status\":502,") ||
		!strings.Contains(body, `"code":"InvalidOutput"`) || strings.Contains(body, "event: output") {
		t.Errorf("invalid output: %d %s", resp.StatusCode, body)
	}
	resp, body = streamCall(t, e, "/v1/interfaces/ask/v1", `{"prompt":"4711?"}`, map[string]string{"Prefer": "respond-async"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("async stream: %d %s", resp.StatusCode, body)
	}
}

func TestStreamSessionTurn(t *testing.T) {
	e, store, _ := sessionEnv(t, userSession, "", fakemodel.Reply{Text: "hello"})
	resp, body := streamCall(t, e, "/v1/interfaces/ask/v1", `{"prompt":"hi"}`, nil)
	id := resp.Header.Get(sessionHeader)
	if id == "" || !strings.HasSuffix(body, "event: output\nid: 1\ndata: {\"text\":\"hello\"}\n\n") {
		t.Fatalf("got %v %q", resp.Header, body)
	}
	if rec, _ := store.load(t.Context(), id); rec == nil || rec.Count != 1 {
		t.Errorf("stored %+v", rec)
	}
}

func TestStreamUsageCharged(t *testing.T) {
	g := &Gate{cfg: Config{Pricing: &Pricing{Input: 3, Output: 15}}, metrics: newMetrics()}
	for name, events := range map[string]string{
		"openai":    "data: {\"model\":\"m-1\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"total_tokens\":15}}\n\ndata: [DONE]\n\n",
		"anthropic": "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"m-1\",\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":5}}\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			current := &run{budget: g.newRunBudget(noBudget)}
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader(events))}
			if err := g.countTokens(resp, current); err != nil {
				t.Fatal(err)
			}
			if b, _ := io.ReadAll(resp.Body); string(b) != events {
				t.Errorf("the stream changed: %q", b)
			}
			_ = resp.Body.Close()
			// 10 input tokens at 3 and 5 output tokens at 15 per million: 105 millionths.
			if used := current.budget.usedHeader(); !strings.Contains(used, "tokens=15") || !strings.Contains(used, "cost=0.000105") ||
				current.servedModel() != "m-1" {
				t.Errorf("used %s, model %q", used, current.servedModel())
			}
		})
	}
}
