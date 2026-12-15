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

package runner

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

const (
	textOut  = `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`
	orderOut = `{"type":"object","properties":{"id":{"type":"integer"},"state":{"enum":["open","closed"]}},"required":["id","state"],"additionalProperties":false}`
	anyIn    = `{"type":"object"}`
)

func config(baseURL string) *protocol.AgentConfig {
	return &protocol.AgentConfig{
		Contract:     protocol.ContractVersion,
		Agent:        protocol.AgentRef{Namespace: "shop", Name: "support"},
		Instructions: "You help with orders.",
		Model:        protocol.ModelConfig{Provider: "local", Protocol: protocol.OpenAIChat, Name: "m", BaseURL: baseURL},
		Interfaces: []protocol.InterfaceConfig{
			{Name: "ask", Version: "v1", InputSchema: json.RawMessage(anyIn), OutputSchema: json.RawMessage(textOut)},
			{Name: "lookup", Version: "v2", Instructions: "Look the order up.",
				InputSchema: json.RawMessage(anyIn), OutputSchema: json.RawMessage(orderOut)},
			{Name: "route", Version: "v1", InputSchema: json.RawMessage(anyIn), OutputSchema: json.RawMessage(`{}`),
				Decision: &protocol.Decision{
					Options:  []protocol.DecisionOption{{Name: "billing", Description: "Money questions"}, {Name: "shipping", Description: "Where is my parcel"}},
					Reason:   true,
					Examples: []protocol.DecisionExample{{Input: json.RawMessage(`{"q":"refund?"}`), Decision: "billing"}},
				}},
		},
	}
}

func serve(t *testing.T, replies ...fakemodel.Reply) (*httptest.Server, *fakemodel.Server, *Nano) {
	t.Helper()
	model := fakemodel.New(replies...)
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	n, err := New(config(modelSrv.URL + "/v1"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)
	return srv, model, n
}

// execute sends one execution; extra fields of the request can be given as JSON.
func execute(t *testing.T, url, iface, input, extra string) (int, http.Header, string) {
	t.Helper()
	name, version, _ := strings.Cut(iface, "/")
	body := fmt.Sprintf(`{"runId":"r1","executionToken":"tok","interface":{"name":%q,"version":%q},"input":%s%s}`,
		name, version, input, extra)
	resp, err := http.Post(url+"/v1/execute", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, strings.TrimSpace(string(b))
}

func messages(t *testing.T, req fakemodel.Request) []message {
	t.Helper()
	b, _ := json.Marshal(req.Body["messages"])
	var m []message
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestTextInterface(t *testing.T) {
	srv, model, _ := serve(t, fakemodel.Reply{Text: "Order 4711 is on its way."})
	status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"Where is 4711?"}`, "")
	if status != 200 || body != `{"output":{"text":"Order 4711 is on its way."}}` {
		t.Fatalf("got %d %s", status, body)
	}
	req := model.Requests()[0]
	if req.Header.Get("Authorization") != "Bearer tok" {
		t.Errorf("execution token: %q", req.Header.Get("Authorization"))
	}
	if _, ok := req.Body["response_format"]; ok {
		t.Error("a text interface must not ask for structured output")
	}
	m := messages(t, req)
	if len(m) != 2 || m[0] != (message{"system", "You help with orders."}) || m[1] != (message{"user", "Where is 4711?"}) {
		t.Errorf("messages: %+v", m)
	}
}

func TestStructuredInterface(t *testing.T) {
	srv, model, _ := serve(t, fakemodel.Reply{Text: "```json\n{\"id\": 4711, \"state\": \"open\"}\n```"})
	status, _, body := execute(t, srv.URL, "lookup/v2", `{"order":4711,"customer":"c-1"}`, "")
	if status != 200 || body != `{"output":{"id":4711,"state":"open"}}` {
		t.Fatalf("got %d %s", status, body)
	}
	req := model.Requests()[0]
	var rf struct {
		Type       string `json:"type"`
		JSONSchema struct {
			Name   string          `json:"name"`
			Schema json.RawMessage `json:"schema"`
		} `json:"json_schema"`
	}
	b, _ := json.Marshal(req.Body["response_format"])
	if json.Unmarshal(b, &rf) != nil || rf.Type != "json_schema" || rf.JSONSchema.Name != "lookup_v2" ||
		!strings.Contains(string(rf.JSONSchema.Schema), `"enum"`) {
		t.Errorf("response_format: %s", b)
	}
	m := messages(t, req)
	if !strings.Contains(m[0].Content, "You help with orders.\n\nLook the order up.\n\nAnswer only with JSON") {
		t.Errorf("system prompt: %q", m[0].Content)
	}
	if m[1].Content != `{"order":4711,"customer":"c-1"}` {
		t.Errorf("an input other than {prompt} is sent as JSON: %q", m[1].Content)
	}
}

func TestRepairOnce(t *testing.T) {
	srv, model, _ := serve(t,
		fakemodel.Reply{Text: `{"id": 4711, "state": "lost"}`},
		fakemodel.Reply{Text: `{"id": 4711, "state": "closed"}`})
	status, _, body := execute(t, srv.URL, "lookup/v2", `{"order":4711}`, "")
	if status != 200 || body != `{"output":{"id":4711,"state":"closed"}}` {
		t.Fatalf("got %d %s", status, body)
	}
	reqs := model.Requests()
	if len(reqs) != 2 {
		t.Fatalf("%d model calls, want 2", len(reqs))
	}
	m := messages(t, reqs[1])
	if len(m) != 4 || m[2].Role != "assistant" || m[2].Content != `{"id": 4711, "state": "lost"}` ||
		!strings.Contains(m[3].Content, "at '/state': value must be one of 'open', 'closed'") {
		t.Errorf("repair conversation: %+v", m)
	}
}

func TestInvalidOutputAfterOneRepair(t *testing.T) {
	srv, model, _ := serve(t, fakemodel.Reply{Text: `not json at all`}, fakemodel.Reply{Text: `{"id":"x"}`})
	status, _, body := execute(t, srv.URL, "lookup/v2", `{"order":4711}`, "")
	if status != 502 || !strings.Contains(body, `"code":"InvalidOutput"`) {
		t.Fatalf("got %d %s", status, body)
	}
	if n := len(model.Requests()); n != 2 {
		t.Errorf("%d model calls, want exactly 2", n)
	}
}

func TestLimits(t *testing.T) {
	tests := []struct {
		name, limits string
		calls        int
	}{
		{"one model call leaves no room for a repair", `,"limits":{"modelCalls":1}`, 1},
		{"tokens used up by the first call", `,"limits":{"tokens":10}`, 1}, // the fake model reports 15 tokens per call
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, model, _ := serve(t, fakemodel.Reply{Text: `{"id":"wrong"}`})
			status, _, body := execute(t, srv.URL, "lookup/v2", `{}`, tt.limits)
			if status != 422 || !strings.Contains(body, `"code":"BudgetExceeded"`) {
				t.Fatalf("got %d %s", status, body)
			}
			if n := len(model.Requests()); n != tt.calls {
				t.Errorf("%d model calls, want %d", n, tt.calls)
			}
		})
	}
}

func TestDeadline(t *testing.T) {
	srv, _, _ := serve(t, fakemodel.Reply{Text: "late", Delay: 5 * time.Second})
	deadline := time.Now().Add(100 * time.Millisecond).UTC().Format(time.RFC3339Nano)
	start := time.Now()
	status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"x"}`, `,"deadline":"`+deadline+`"`)
	if status != 504 || !strings.Contains(body, `"code":"DeadlineExceeded"`) {
		t.Fatalf("got %d %s", status, body)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("stopped after %v, want right after the deadline", d)
	}
}

func TestModelFailures(t *testing.T) {
	srv, _, _ := serve(t, fakemodel.Reply{Status: 429, RetryAfter: "12"})
	status, header, body := execute(t, srv.URL, "ask/v1", `{"prompt":"x"}`, "")
	if status != 503 || !strings.Contains(body, `"code":"ModelUnavailable"`) || header.Get("Retry-After") != "12" {
		t.Errorf("rate limited: %d %s, Retry-After %q", status, body, header.Get("Retry-After"))
	}

	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	n, _ := New(config(down.URL))
	nano := httptest.NewServer(n.Handler())
	defer nano.Close()
	if status, _, body := execute(t, nano.URL, "ask/v1", `{"prompt":"x"}`, ""); status != 503 {
		t.Errorf("model down: %d %s", status, body)
	}
}

func TestBadRequests(t *testing.T) {
	srv, model, _ := serve(t)
	if status, _, body := execute(t, srv.URL, "other/v1", `{}`, ""); status != 400 {
		t.Errorf("unknown interface: %d %s", status, body)
	}
	resp, _ := http.Post(srv.URL+"/v1/execute", "application/json", strings.NewReader("nonsense"))
	if resp.StatusCode != 400 {
		t.Errorf("not a request: %d", resp.StatusCode)
	}
	if n := len(model.Requests()); n != 0 {
		t.Errorf("bad requests reached the model %d times", n)
	}
}

func TestRoutesAndDrain(t *testing.T) {
	srv, _, n := serve(t)
	for _, path := range []string{"/health/live", "/health/ready", "/v1/capabilities"} {
		resp, err := http.Get(srv.URL + path)
		if err != nil || resp.StatusCode != 200 {
			t.Errorf("%s: %v %v", path, resp, err)
		}
	}
	n.Drain()
	if resp, _ := http.Get(srv.URL + "/health/ready"); resp.StatusCode != 503 {
		t.Errorf("ready while draining: %d", resp.StatusCode)
	}
	if resp, _ := http.Get(srv.URL + "/health/live"); resp.StatusCode != 200 {
		t.Errorf("live while draining: %d", resp.StatusCode)
	}
}

func TestNewRefuses(t *testing.T) {
	for name, edit := range map[string]func(*protocol.AgentConfig){
		"anthropic not yet":  func(c *protocol.AgentConfig) { c.Model.Protocol = protocol.AnthropicMessages },
		"no base URL":        func(c *protocol.AgentConfig) { c.Model.BaseURL = "" },
		"invalid out schema": func(c *protocol.AgentConfig) { c.Interfaces[1].OutputSchema = json.RawMessage(`{"type":1}`) },
	} {
		c := config("http://gate")
		edit(c)
		if _, err := New(c); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestHelpers(t *testing.T) {
	for in, want := range map[string]bool{
		textOut: true,
		`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`: true,
		orderOut: false,
		`{"type":"object","properties":{"text":{"type":"integer"}}}`:                         false,
		`{"type":"object","properties":{"text":{"type":"string"},"lang":{"type":"string"}}}`: false,
		`{"type":"string"}`: false,
	} {
		if got := isTextOutput(json.RawMessage(in)); got != want {
			t.Errorf("isTextOutput(%s) = %v", in, got)
		}
	}
	for in, want := range map[string]string{
		`{"prompt":"hi"}`:       "hi",
		`{"prompt":"hi","x":1}`: `{"prompt":"hi","x":1}`,
		`{"prompt":3}`:          `{"prompt":3}`,
		`{"question":"hi"}`:     `{"question":"hi"}`,
	} {
		if got := userPrompt(json.RawMessage(in)); got != want {
			t.Errorf("userPrompt(%s) = %q", in, got)
		}
	}
	for in, want := range map[string]string{
		"{\"a\":1}":               "{\"a\":1}",
		"```json\n{\"a\":1}\n```": "{\"a\":1}",
		"```\n{\"a\":1}\n```":     "{\"a\":1}",
		"  ```{\"a\":1}```  ":     "{\"a\":1}",
		"```":                     "```",
	} {
		if got := stripFences(in); got != want {
			t.Errorf("stripFences(%q) = %q", in, got)
		}
	}
}

func TestDecisionInterface(t *testing.T) {
	srv, model, _ := serve(t,
		fakemodel.Reply{Text: `{"decision":"returns","reason":"r"}`},
		fakemodel.Reply{Text: `{"decision":"shipping","reason":"asks for the parcel"}`})
	status, _, body := execute(t, srv.URL, "route/v1", `{"q":"Where is 4711?"}`, "")
	if status != 200 || body != `{"output":{"decision":"shipping","reason":"asks for the parcel","unsure":false}}` {
		t.Fatalf("got %d %s", status, body)
	}
	reqs := model.Requests()
	if len(reqs) != 2 {
		t.Fatalf("an unknown option gets one repair; got %d model calls", len(reqs))
	}
	system := messages(t, reqs[0])[0].Content
	for _, want := range []string{"- billing: Money questions", "- shipping: Where is my parcel", "Give a short reason.",
		`Input: {"q":"refund?"}` + "\nDecision: billing"} {
		if !strings.Contains(system, want) {
			t.Errorf("system prompt lacks %q:\n%s", want, system)
		}
	}
	format, _ := json.Marshal(reqs[0].Body["response_format"])
	if !strings.Contains(string(format), `"enum":["billing","shipping"]`) || strings.Contains(string(format), "unsure") {
		t.Errorf("the model is asked for the option and reason only: %s", format)
	}
}
