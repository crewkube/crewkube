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
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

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
	if len(m) != 2 || m[0].Role != "system" || m[0].Content != "You help with orders." || m[1].Role != "user" || m[1].Content != "Where is 4711?" {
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

// TestProviderMessage: a failed model call passes on why the provider refused, on one short line,
// with anything that looks like a key masked.
func TestProviderMessage(t *testing.T) {
	srv, _, _ := serve(t, fakemodel.Reply{Status: 404})
	if status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"x"}`, ""); status != 503 ||
		!strings.Contains(body, `"detail":"the model answered 404 Not Found: Not Found"`) {
		t.Errorf("got %d %s", status, body)
	}
	for body, want := range map[string]string{
		`{"error":{"message":"The model gpt-5-mini does not exist or you do not have access to it."}}`: "The model gpt-5-mini does not exist or you do not have access to it.",
		`{"type":"error","error":{"type":"not_found_error","message":"model: claude-x"}}`:              "model: claude-x",
		`{"error":"Too many\n  requests"}`: "Too many requests",
		`{"title":"Unauthenticated","detail":"a gate token for the model gateway is required"}`: "a gate token for the model gateway is required",
		`{"error":{"message":"Incorrect API key provided: sk-proj-abc123****wxyz."}}`:           "Incorrect API key provided: [redacted]",
		`{"error":{"message":"bad token 0123456789abcdef0123456789abcdef01"}}`:                  "bad token [redacted]",
		`not json`: "",
		`{}`:       "",
	} {
		if got := providerMessage(strings.NewReader(body)); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
	if got := providerMessage(strings.NewReader(`{"error":"` + strings.Repeat("ab ", 100) + `"}`)); len([]rune(got)) != 201 {
		t.Errorf("not cut to 200 characters: %d", len([]rune(got)))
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
		"other protocol":     func(c *protocol.AgentConfig) { c.Model.Protocol = "gemini-native" },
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

// withSkill writes a skill as the operator mounts it and adds it to the configuration.
func withSkill(t *testing.T, cfg *protocol.AgentConfig) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "incident-triage")
	if err := os.MkdirAll(filepath.Join(dir, "references"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"SKILL.md":            "---\nname: incident-triage\n---\n\nRate the severity with references/scale.md.",
		"references/scale.md": "critical: outage",
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg.Skills = []protocol.SkillConfig{{Name: "incident-triage", Description: "Triage an incident.", Path: dir,
		Files: []string{"SKILL.md", "references/scale.md"}, Digest: "d"}}
}

func TestLoadSkill(t *testing.T) {
	model := fakemodel.New(
		fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "load_skill", Arguments: `{"name":"incident-triage"}`}}},
		fakemodel.Reply{Text: "Severity: critical."})
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	cfg := config(modelSrv.URL + "/v1")
	withSkill(t, cfg)
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)

	status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"DB down"}`, "")
	if status != 200 || body != `{"output":{"text":"Severity: critical."},"skillsLoaded":["incident-triage"]}` {
		t.Fatalf("got %d %s", status, body)
	}
	reqs := model.Requests()
	if len(reqs) != 2 {
		t.Fatalf("model calls: %d", len(reqs))
	}
	first := messages(t, reqs[0])
	if !strings.Contains(first[0].Content, "- incident-triage: Triage an incident.") {
		t.Errorf("the system prompt lists the skill: %s", first[0].Content)
	}
	if tools, _ := json.Marshal(reqs[0].Body["tools"]); !strings.Contains(string(tools), `"enum":["incident-triage"]`) {
		t.Errorf("load_skill offered with the skill names: %s", tools)
	}
	second := messages(t, reqs[1])
	last := second[len(second)-1]
	if last.Role != "tool" || last.ToolCallID != "c1" || !strings.Contains(last.Content, "Rate the severity") ||
		!strings.Contains(last.Content, "--- file references/scale.md ---\ncritical: outage") {
		t.Errorf("tool result: %+v", last)
	}
	if _, offered := reqs[1].Body["tools"]; offered {
		t.Error("once every skill is loaded, load_skill is no longer offered")
	}
}

// TestLoadSkillStructured: a call that offers load_skill has no response_format, which Ollama and
// vLLM would enforce on every token, so the model could never call the tool; the strict schema
// comes back once every skill is loaded, and on the repair call, which no longer offers the tool.
func TestLoadSkillStructured(t *testing.T) {
	for name, tt := range map[string]struct {
		replies []fakemodel.Reply
		want    string
	}{
		"loads the skill": {[]fakemodel.Reply{
			{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "load_skill", Arguments: `{"name":"incident-triage"}`}}},
			{Text: `{"id": 4711, "state": "open"}`},
		}, `{"output":{"id":4711,"state":"open"},"skillsLoaded":["incident-triage"]}`},
		"skips the skill, then repairs": {[]fakemodel.Reply{
			{Text: `{"id": 4711, "state": "lost"}`},
			{Text: `{"id": 4711, "state": "open"}`},
		}, `{"output":{"id":4711,"state":"open"}}`},
	} {
		t.Run(name, func(t *testing.T) {
			model := fakemodel.New(tt.replies...)
			modelSrv := httptest.NewServer(model)
			t.Cleanup(modelSrv.Close)
			cfg := config(modelSrv.URL + "/v1")
			withSkill(t, cfg)
			n, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(n.Handler())
			t.Cleanup(srv.Close)

			status, _, body := execute(t, srv.URL, "lookup/v2", `{"order":4711}`, "")
			if status != 200 || body != tt.want {
				t.Fatalf("got %d %s", status, body)
			}
			reqs := model.Requests()
			if len(reqs) != 2 {
				t.Fatalf("model calls: %d", len(reqs))
			}
			_, tools := reqs[0].Body["tools"]
			_, format := reqs[0].Body["response_format"]
			if !tools || format {
				t.Errorf("first call: tools %v, response_format %v; want tools only", tools, format)
			}
			_, tools = reqs[1].Body["tools"]
			_, format = reqs[1].Body["response_format"]
			if tools || !format {
				t.Errorf("second call: tools %v, response_format %v; want response_format only", tools, format)
			}
		})
	}
}

func TestSkillMissingOnDisk(t *testing.T) {
	cfg := config("http://model/v1")
	withSkill(t, cfg)
	cfg.Skills[0].Files = append(cfg.Skills[0].Files, "missing.md")
	if _, err := New(cfg); err == nil || !strings.Contains(err.Error(), "missing.md") {
		t.Errorf("a missing skill file keeps nano from starting: %v", err)
	}
}

func TestUnknownToolCalls(t *testing.T) {
	model := fakemodel.New(
		fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{
			{ID: "a", Name: "shell", Arguments: `{}`},
			{ID: "b", Name: "load_skill", Arguments: `{"name":"nope"}`}}},
		fakemodel.Reply{Text: "done"})
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	cfg := config(modelSrv.URL + "/v1")
	withSkill(t, cfg)
	n, _ := New(cfg)
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)
	if status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"x"}`, ""); status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	m := messages(t, model.Requests()[1])
	if !strings.Contains(m[len(m)-2].Content, `There is no tool "shell"`) || !strings.Contains(m[len(m)-1].Content, `no skill "nope"`) {
		t.Errorf("tool results: %+v", m[len(m)-2:])
	}
}

// TestAnthropicMessages runs the text, structured, and skill paths over the Messages API.
func TestAnthropicMessages(t *testing.T) {
	model := fakemodel.New(
		fakemodel.Reply{Text: "Hello."},
		fakemodel.Reply{Text: `{"id": 4711, "state": "open"}`},
		fakemodel.Reply{Text: "Severity: critical.", CallTools: true})
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	cfg := config(modelSrv.URL) // the gate's model route; nano appends /v1/messages
	cfg.Model.Protocol = protocol.AnthropicMessages
	withSkill(t, cfg)
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)

	if status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"hi"}`, ""); status != 200 ||
		body != `{"output":{"text":"Hello."}}` {
		t.Fatalf("text: %d %s", status, body)
	}
	if status, _, body := execute(t, srv.URL, "lookup/v2", `{"order":4711}`, ""); status != 200 ||
		body != `{"output":{"id":4711,"state":"open"}}` {
		t.Fatalf("structured: %d %s", status, body)
	}
	if status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"DB down"}`, ""); status != 200 ||
		!strings.Contains(body, "Severity: critical.") {
		t.Fatalf("skill: %d %s", status, body)
	}

	reqs := model.Requests()
	if len(reqs) != 4 { // ask, lookup, ask answered with load_skill, then the answer after the tool result
		t.Fatalf("model calls: %d", len(reqs))
	}
	first := reqs[0]
	if first.Path != "/v1/messages" || first.Header.Get("X-Api-Key") != "tok" || first.Header.Get("Authorization") != "" ||
		first.Header.Get("Anthropic-Version") != anthropicVersion {
		t.Errorf("request: %s %v", first.Path, first.Header)
	}
	if first.Body["max_tokens"] == nil || !strings.Contains(first.Body["system"].(string), "You help with orders.") {
		t.Errorf("body: %v", first.Body)
	}
	format, _ := json.Marshal(reqs[1].Body["output_config"])
	if _, ok := reqs[1].Body["response_format"]; ok || !strings.Contains(reqs[1].Body["system"].(string), "JSON Schema") ||
		!strings.Contains(string(format), `{"format":{"schema":{`) || !strings.Contains(string(format), `"type":"json_schema"`) {
		t.Errorf("structured output is asked for in output_config and the system prompt: %v", reqs[1].Body)
	}
	if _, ok := reqs[2].Body["output_config"]; ok {
		t.Errorf("a text interface asks for no output format: %v", reqs[2].Body)
	}
	tools, _ := json.Marshal(reqs[2].Body["tools"])
	if !strings.Contains(string(tools), `"input_schema"`) || !strings.Contains(string(tools), `"name":"load_skill"`) {
		t.Errorf("tools in Messages API shape: %s", tools)
	}
	msgs, _ := json.Marshal(reqs[3].Body["messages"])
	// The recorded body was decoded into maps, so its keys come back sorted.
	if !strings.Contains(string(msgs), `"id":"call_1","input":{"name":"incident-triage"},"name":"load_skill","type":"tool_use"`) ||
		!strings.Contains(string(msgs), `"tool_use_id":"call_1","type":"tool_result"`) {
		t.Errorf("tool call and result as content blocks: %s", msgs)
	}
}

func TestAnthropicBody(t *testing.T) {
	var call toolCall
	call.ID, call.Function.Name, call.Function.Arguments = "a", "x", "not json"
	req := anthropicBody("m", []message{
		{Role: roleSystem, Content: "s"},
		{Role: roleUser, Content: "u"},
		{Role: roleAssistant, ToolCalls: []toolCall{call, call}},
		{Role: roleTool, ToolCallID: "a", Content: "r1"},
		{Role: roleTool, ToolCallID: "a", Content: "r2"},
	}, nil)
	if req.System != "s" || len(req.Messages) != 3 {
		t.Fatalf("%+v", req)
	}
	if string(req.Messages[1].Content[0].Input) != "{}" || len(req.Messages[1].Content) != 2 {
		t.Errorf("tool calls without text, invalid arguments as {}: %+v", req.Messages[1])
	}
	if len(req.Messages[2].Content) != 2 || req.Messages[2].Role != roleUser {
		t.Errorf("both tool results in one user message: %+v", req.Messages[2])
	}
	empty := anthropicResponse{}
	if _, _, ok := empty.reply(); ok {
		t.Error("an answer without content is not a reply")
	}
}

// TestRefusedResponseFormat: a provider that refuses the schema gets JSON asked for in the prompt instead.
func TestRefusedResponseFormat(t *testing.T) {
	srv, model, _ := serve(t, fakemodel.Reply{Text: `{"id": 4711, "state": "open"}`})
	model.RefuseResponseFormat = true
	for range 2 {
		if status, _, body := execute(t, srv.URL, "lookup/v2", `{"order":4711}`, ""); status != 200 ||
			body != `{"output":{"id":4711,"state":"open"}}` {
			t.Fatalf("%d %s", status, body)
		}
	}
	for _, r := range model.Requests() {
		if _, ok := r.Body["response_format"]; ok {
			t.Error("the refused response_format is not sent again")
		}
	}
	if len(model.Requests()) != 2 {
		t.Errorf("answered calls: %d", len(model.Requests()))
	}
}

// TestReasoningModel: an OpenAI reasoning model refuses logprobs and tools at its default reasoning
// effort; nano calls again without logprobs, and with reasoning_effort none for tools, then and later.
func TestReasoningModel(t *testing.T) {
	model := fakemodel.New(
		fakemodel.Reply{Text: `{"decision":"shipping","reason":"r"}`},
		fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "load_skill", Arguments: `{"name":"incident-triage"}`}}},
		fakemodel.Reply{Text: "done"}, fakemodel.Reply{Text: "done again"})
	model.ReasoningModel = true
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	cfg := config(modelSrv.URL + "/v1")
	cfg.Model.TokenProbabilities = true
	withSkill(t, cfg)
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)

	if status, _, body := execute(t, srv.URL, "route/v1", `{"q":"Where is 4711?"}`, ""); status != 200 ||
		!strings.Contains(body, `"decision":"shipping"`) || strings.Contains(body, "confidence") {
		t.Fatalf("a decision without token probabilities: %d %s", status, body)
	}
	for _, want := range []string{"done", "done again"} {
		if status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"x"}`, ""); status != 200 || !strings.Contains(body, want) {
			t.Fatalf("%d %s", status, body)
		}
	}
	for _, r := range model.Requests() {
		if r.Body["logprobs"] == true || r.Body["tools"] != nil && r.Body["reasoning_effort"] != "none" {
			t.Errorf("a refused setting was answered: %v", r.Body)
		}
	}
	if len(model.Requests()) != 4 {
		t.Errorf("answered calls: %d", len(model.Requests()))
	}
}

func TestSpans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(prevTP); otel.SetTextMapPropagator(prevProp) })

	model := fakemodel.New(
		fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "load_skill", Arguments: `{"name":"incident-triage"}`}}},
		fakemodel.Reply{Text: "done"},
		fakemodel.Reply{Status: 429})
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	cfg := config(modelSrv.URL + "/v1")
	cfg.Model.Type = "anthropic-like"
	withSkill(t, cfg)
	n, _ := New(cfg)
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)

	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	exec := func() int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/execute", strings.NewReader(
			`{"runId":"r","executionToken":"tok","interface":{"name":"ask","version":"v1"},"input":{"prompt":"x"}}`))
		req.Header.Set("Traceparent", parent)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if status := exec(); status != 200 {
		t.Fatalf("status %d", status)
	}
	if status := exec(); status != 503 {
		t.Fatalf("the failing call: %d", status)
	}

	names := make([]string, 0, len(rec.Ended()))
	attrs := map[string]map[string]string{}
	for _, s := range rec.Ended() {
		if s.SpanContext().TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" {
			t.Errorf("%s does not continue the gate's trace", s.Name())
		}
		names = append(names, s.Name())
		a := map[string]string{}
		for _, kv := range s.Attributes() {
			a[string(kv.Key)] = kv.Value.String()
		}
		attrs[s.Name()+"#"+strconv.Itoa(len(names))] = a
	}
	if strings.Join(names, ",") != "chat m,execute_tool load_skill,chat m,chat m" {
		t.Fatalf("spans: %v", names)
	}
	if a := attrs["chat m#3"]; a["gen_ai.operation.name"] != "chat" || a["gen_ai.provider.name"] != "anthropic-like" ||
		a["gen_ai.request.model"] != "m" || a["gen_ai.usage.input_tokens"] != "10" || a["gen_ai.usage.output_tokens"] != "5" {
		t.Errorf("inference span: %v", a)
	}
	if a := attrs["execute_tool load_skill#2"]; a["gen_ai.tool.name"] != "load_skill" || a["gen_ai.tool.call.id"] != "c1" {
		t.Errorf("tool span: %v", a)
	}
	if a := attrs["chat m#4"]; a["error.type"] != "429" {
		t.Errorf("failed call: %v", a)
	}
	if got := model.Requests()[0].Header.Get("Traceparent"); !strings.Contains(got, "4bf92f3577b34da6a3ce929d0e0e4736") {
		t.Errorf("the model call carries the trace: %q", got)
	}
	if errorType(0, errors.New("x")) != "_OTHER" || providerNames["gemini"] != "gcp.gemini" {
		t.Error("helpers")
	}
}

func TestOptionConfidence(t *testing.T) {
	tokens := []tokenLogprob{{`{"`, -0.1}, {"dec", 0}, {`ision":"`, -0.2}, {"esc", -0.3}, {"alate", -0.4}, {`"}`, -0.5}}
	if c, ok := optionConfidence(tokens, "escalate"); !ok || math.Abs(c-math.Exp(-0.7)) > 1e-9 {
		t.Errorf("the joint probability of the option's tokens only: %v %v", c, ok)
	}
	if _, ok := optionConfidence(tokens, "esc"); ok {
		t.Error("an option that is only a prefix of the value has no confidence")
	}
	if _, ok := optionConfidence(nil, "escalate"); ok {
		t.Error("no tokens, no confidence")
	}
}

func TestDecisionConfidence(t *testing.T) {
	model := fakemodel.New(fakemodel.Reply{Text: `{"decision":"shipping","reason":"r"}`, TokenLogprob: -0.1})
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	cfg := config(modelSrv.URL + "/v1")
	cfg.Model.TokenProbabilities = true
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)
	status, _, body := execute(t, srv.URL, "route/v1", `{"q":"Where is 4711?"}`, "")
	var out struct {
		Output struct {
			Decision   string   `json:"decision"`
			Confidence *float64 `json:"confidence"`
		} `json:"output"`
	}
	_ = json.Unmarshal([]byte(body), &out)
	if status != 200 || out.Output.Confidence == nil || *out.Output.Confidence <= 0 || *out.Output.Confidence >= 1 {
		t.Fatalf("a decision gets a confidence from the token probabilities: %d %s", status, body)
	}
	if asked, _ := model.Requests()[0].Body["logprobs"].(bool); !asked {
		t.Error("nano asks for token probabilities in a decision")
	}

	_, _, body = execute(t, srv.URL, "ask/v1", `{"prompt":"hi"}`, "")
	if asked, _ := model.Requests()[1].Body["logprobs"].(bool); asked || strings.Contains(body, "confidence") {
		t.Error("only decisions ask for token probabilities")
	}
}

// The model's settings reach the Messages API; the token limit caps the output tokens asked for (0002 §2).
func TestAnthropicModelSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		settings *protocol.ModelSettings
		extra    string
		want     float64
	}{
		"default cap":   {nil, "", anthropicMaxTokens},
		"settings":      {&protocol.ModelSettings{MaxOutputTokens: 300}, "", 300},
		"token limit":   {&protocol.ModelSettings{MaxOutputTokens: 300}, `,"limits":{"tokens":120}`, 120},
		"limit, no cap": {nil, `,"limits":{"tokens":5000}`, anthropicMaxTokens},
	} {
		t.Run(name, func(t *testing.T) {
			model := fakemodel.New(fakemodel.Reply{Text: "Hello."})
			modelSrv := httptest.NewServer(model)
			t.Cleanup(modelSrv.Close)
			cfg := config(modelSrv.URL)
			cfg.Model.Protocol, cfg.Model.Settings = protocol.AnthropicMessages, tc.settings
			n, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(n.Handler())
			t.Cleanup(srv.Close)
			if status, _, body := execute(t, srv.URL, "ask/v1", `{"prompt":"hi"}`, tc.extra); status != 200 {
				t.Fatalf("%d %s", status, body)
			}
			if got := model.Requests()[0].Body["max_tokens"]; got != tc.want {
				t.Errorf("max_tokens %v, want %v", got, tc.want)
			}
		})
	}
}
