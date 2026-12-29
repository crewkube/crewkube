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

// Package contract checks a runner against the runtime contract (proposal 0002, §11).
// A runner's test calls Run with a function that starts the runner against a fake gate.
package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	crewgate "github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// Start starts the runner under test with an agent configuration, Config(gateURL) or a variant of it:
// its model calls go to the fake gate's passthrough, its tool calls to the fake gate's tool route.
// It returns the runner's base URL and stops the runner when the test ends.
type Start func(t *testing.T, cfg *protocol.AgentConfig) (runnerURL string)

// Provider is the ModelProvider name in the test configuration; its passthrough is
// gateURL + "/internal/models/" + Provider.
const Provider = "default"

// Config is the agent configuration every runner under test gets (0002 §2): one interface ask/v1
// with {prompt} in and {text} out, the OpenAI-compatible protocol, and the fake gate at gateURL.
func Config(gateURL string) *protocol.AgentConfig {
	return &protocol.AgentConfig{
		Contract: protocol.ContractVersion,
		GateURL:  gateURL,
		Agent:    protocol.AgentRef{Namespace: "contract", Name: "runner"},
		Model: protocol.ModelConfig{Provider: Provider, Protocol: protocol.OpenAIChat, Name: "m",
			BaseURL: gateURL + "/internal/models/" + Provider},
		Interfaces: []protocol.InterfaceConfig{{Name: "ask", Version: "v1",
			InputSchema:  json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"]}`),
			OutputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`)}},
	}
}

// Run checks the runner that start starts against the runtime contract.
func Run(t *testing.T, start Start) {
	t.Run("mandatory routes", func(t *testing.T) { mandatoryRoutes(t, start) })
	t.Run("descriptor", func(t *testing.T) { descriptor(t, start) })
	t.Run("sync execution", func(t *testing.T) { syncExecution(t, start) })
	t.Run("cancellation", func(t *testing.T) { cancellation(t, start) })
	t.Run("isolation", func(t *testing.T) { isolation(t, start) })
	t.Run("model failure", func(t *testing.T) { modelFailure(t, start) })
	t.Run("tool definitions", func(t *testing.T) { toolDefinitions(t, start) })
	t.Run("tool call", func(t *testing.T) { toolCall(t, start) })
	t.Run("tool error", func(t *testing.T) { toolError(t, start) })
	t.Run("tool budget", func(t *testing.T) { toolBudget(t, start) })
	t.Run("unknown tool", func(t *testing.T) { unknownTool(t, start) })
	t.Run("model settings", func(t *testing.T) { modelSettings(t, start) })
	t.Run("history", func(t *testing.T) { history(t, start) })
	t.Run("state", func(t *testing.T) { state(t, start) })
	t.Run("streaming", func(t *testing.T) { streaming(t, start) })
	t.Run("approval wait", func(t *testing.T) { approvalWait(t, start) })
	t.Run("checkpoints", func(t *testing.T) { checkpoints(t, start) })
	t.Run("provider-run tools", func(t *testing.T) { providerRunTools(t, start) })
}

// gate is a fake gate: the internal model passthrough backed by the fake model, and the tool route
// (0002 §4.3) with the tools in tools, each answered by answer. It records each model call's execution
// token, when a call was cancelled, and each request to the tool route.
type gate struct {
	model  *fakemodel.Server
	url    string
	tools  []protocol.ToolDefinition
	answer func(name string, args json.RawMessage) (status int, body string)

	mu          sync.Mutex
	calls       []call
	cancelled   []time.Time
	toolReqs    []toolReq
	checkpoints []checkpoint
	refuse      string // a problem code the model route answers instead of the model
}

// checkpoint is one checkpoint the runner saved, as the gate saw it.
type checkpoint struct {
	token, runID string
	value        json.RawMessage
}

// toolReq is one request to the tool route as the gate saw it.
type toolReq struct {
	token, path string
	arguments   json.RawMessage
}

// call is one model call as the gate saw it.
type call struct {
	token, body string
}

func newGate(t *testing.T, replies ...fakemodel.Reply) *gate {
	t.Helper()
	g := &gate{model: fakemodel.New(replies...), tools: []protocol.ToolDefinition{}}
	mcp := crewgate.ToolRouteMCP(func(*http.Request) []protocol.ToolDefinition { return g.tools },
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			g.tool(w, r, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		}))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" {
			token = r.Header.Get("X-Api-Key")
		}
		if strings.HasPrefix(r.URL.Path, "/internal/tools") {
			g.tool(w, r, token)
			return
		}
		if id, ok := strings.CutPrefix(r.URL.Path, "/internal/checkpoints/"); ok && r.Method == http.MethodPut {
			value, _ := io.ReadAll(r.Body)
			g.mu.Lock()
			g.checkpoints = append(g.checkpoints, checkpoint{token: token, runID: id, value: value})
			g.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/internal/mcp" { // the tool route over MCP (0002 §4.4), with the gate's own adapter
			g.mu.Lock()
			g.toolReqs = append(g.toolReqs, toolReq{token: token, path: "MCP /internal/mcp"})
			g.mu.Unlock()
			mcp.ServeHTTP(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		g.mu.Lock()
		g.calls = append(g.calls, call{token: token, body: string(body)})
		refuse := g.refuse
		g.mu.Unlock()
		if refuse != "" {
			protocol.WriteProblem(w, http.StatusBadRequest, refuse, "refused by the gate")
			return
		}
		g.model.ServeHTTP(w, r)
		if r.Context().Err() != nil {
			g.mu.Lock()
			g.cancelled = append(g.cancelled, time.Now())
			g.mu.Unlock()
		}
	}))
	t.Cleanup(srv.Close)
	g.url = srv.URL
	return g
}

func (g *gate) tool(w http.ResponseWriter, r *http.Request, token string) {
	var inv protocol.ToolInvocation
	_ = json.NewDecoder(r.Body).Decode(&inv)
	g.mu.Lock()
	g.toolReqs = append(g.toolReqs, toolReq{token: token, path: r.Method + " " + r.URL.Path, arguments: inv.Arguments})
	g.mu.Unlock()
	if r.Method == http.MethodGet && r.URL.Path == "/internal/tools" {
		protocol.WriteJSON(w, http.StatusOK, protocol.ToolList{Tools: g.tools})
		return
	}
	name, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/internal/tools/"), "/invoke")
	if !ok || r.Method != http.MethodPost || g.answer == nil {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "no such tool")
		return
	}
	status, body := g.answer(name, inv.Arguments)
	w.Header().Set("Content-Type", "application/json")
	if status != http.StatusOK {
		w.Header().Set("Content-Type", "application/problem+json")
	}
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (g *gate) seenTools() []toolReq {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.toolReqs)
}

func (g *gate) seen() (calls []call, cancelled []time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.calls), slices.Clone(g.cancelled)
}

func executeBody(token, prompt string) []byte { return sessionRequest(token, prompt, nil, nil) }

func execute(ctx context.Context, runnerURL, token, prompt string) (int, []byte, error) {
	return post(ctx, runnerURL+"/v1/execute", executeBody(token, prompt))
}

func post(ctx context.Context, url string, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	return resp.StatusCode, answer, err
}

func get(t *testing.T, url string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, body
}

func mandatoryRoutes(t *testing.T, start Start) {
	runner := start(t, Config(newGate(t, fakemodel.Reply{Text: "ok"}).url))
	for _, path := range []string{"/health/live", "/health/ready", "/v1/capabilities"} {
		if status, _ := get(t, runner+path); status != http.StatusOK {
			t.Errorf("GET %s: %d", path, status)
		}
	}
	if status, body, err := execute(t.Context(), runner, "t1", "hi"); err != nil || status != http.StatusOK {
		t.Errorf("POST /v1/execute: %d %s %v", status, body, err)
	}
}

func descriptor(t *testing.T, start Start) {
	runner := start(t, Config(newGate(t).url))
	_, body := get(t, runner+"/v1/capabilities")
	var d protocol.Capabilities
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatalf("not a descriptor: %s", body)
	}
	if !protocol.RunsRunner(d.Contract) {
		t.Errorf("contract %q, which a gate of contract %s does not run", d.Contract, protocol.ContractVersion)
	}
	if d.Harness == "" || d.Version == "" {
		t.Errorf("harness and version are required: %+v", d)
	}
	if len(d.Protocols) == 0 {
		t.Errorf("no model protocols")
	}
	for _, p := range d.Protocols {
		if p != protocol.OpenAIChat && p != protocol.OpenAIResponses && p != protocol.AnthropicMessages {
			t.Errorf("unknown protocol %q", p)
		}
	}
	if d.MaxConcurrency < 1 {
		t.Errorf("maxConcurrency %d, want at least 1", d.MaxConcurrency)
	}
}

func syncExecution(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "Paris"})
	runner := start(t, Config(g.url))
	status, body, err := execute(t.Context(), runner, "token-sync", "Capital of France?")
	if err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	var res struct {
		Output map[string]any `json:"output"`
	}
	if json.Unmarshal(body, &res) != nil || res.Output == nil {
		t.Fatalf("no output object: %s", body)
	}
	calls, _ := g.seen()
	if len(calls) == 0 {
		t.Fatal("the runner made no model call through the gate")
	}
	for _, c := range calls {
		if c.token != "token-sync" {
			t.Errorf("model call with token %q, want the execution's token", c.token)
		}
	}
}

func cancellation(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "late", Delay: 30 * time.Second})
	runner := start(t, Config(g.url))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		_, _, _ = execute(ctx, runner, "token-cancel", "hi")
		close(done)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for len(g.model.Requests()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the runner made no model call")
		}
		time.Sleep(10 * time.Millisecond)
	}
	closed := time.Now()
	cancel()
	<-done

	for time.Now().Before(closed.Add(2 * time.Second)) {
		if _, cancelled := g.seen(); len(cancelled) > 0 {
			if d := cancelled[0].Sub(closed); d > time.Second {
				t.Errorf("model call cancelled after %v, want within 1s", d)
			}
			time.Sleep(200 * time.Millisecond) // a new call would show up here
			if n := len(g.model.Requests()); n != 1 {
				t.Errorf("%d model calls, want no new call after cancellation", n)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("the in-flight model call was not cancelled within 2s")
}

func isolation(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "ok", Delay: 50 * time.Millisecond})
	runner := start(t, Config(g.url))
	const n = 8
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			status, body, err := execute(t.Context(), runner, fmt.Sprintf("token-%d", i), fmt.Sprintf("prompt-%d", i))
			if err != nil || status != http.StatusOK {
				t.Errorf("execution %d: %d %s %v", i, status, body, err)
			}
		})
	}
	wg.Wait()

	// Every model call carries the token of the execution whose prompt it sends.
	calls, _ := g.seen()
	if len(calls) < n {
		t.Fatalf("%d model calls, want at least %d", len(calls), n)
	}
	for _, c := range calls {
		want := "prompt-" + strings.TrimPrefix(c.token, "token-")
		if !strings.Contains(c.body, `"`+want+`"`) {
			t.Errorf("model call with token %s does not carry %s: %s", c.token, want, c.body)
		}
	}
}

func modelFailure(t *testing.T, start Start) {
	runner := start(t, Config(newGate(t, fakemodel.Reply{Status: http.StatusServiceUnavailable}).url))
	status, body, err := execute(t.Context(), runner, "token-fail", "hi")
	var p protocol.Problem
	if err != nil || status != http.StatusServiceUnavailable ||
		json.Unmarshal(body, &p) != nil || p.Code != protocol.ModelUnavailable {
		t.Errorf("got %d %s %v, want 503 ModelUnavailable", status, body, err)
	}
}

// providerRunTools: a model request the gate refuses for a provider-run tool ends the execution with
// the gate's code, not as a model failure (0002 §4.2, from 0.5).
func providerRunTools(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "hi"})
	g.mu.Lock()
	g.refuse = protocol.ServerToolNotAllowed
	g.mu.Unlock()
	runner := start(t, Config(g.url))
	requires(t, runner, "0.5", "")
	status, body, err := execute(t.Context(), runner, "token-refused", "hi")
	var p protocol.Problem
	if err != nil || status != http.StatusBadRequest ||
		json.Unmarshal(body, &p) != nil || p.Code != protocol.ServerToolNotAllowed {
		t.Errorf("got %d %s %v, want 400 ServerToolNotAllowed", status, body, err)
	}
}

// lookup is the tool the tool tests offer.
var lookup = protocol.ToolDefinition{Name: "lookupOrder", Description: "Look up an order by its ID.",
	InputSchema: json.RawMessage(`{"type":"object","properties":{"orderId":{"type":"string"}},"required":["orderId"]}`)}

// offered returns the names of the tools a model request offered: Chat Completions functions, or
// Responses functions, also those grouped in a namespace (such as an MCP server's).
func offered(r fakemodel.Request) []string {
	var names []string
	var add func(tools []any)
	add = func(tools []any) {
		for _, t := range tools {
			tool, _ := t.(map[string]any)
			fn, ok := tool["function"].(map[string]any)
			if !ok {
				fn = tool
			}
			name, _ := fn["name"].(string)
			names = append(names, name)
			inner, _ := tool["tools"].([]any)
			add(inner)
		}
	}
	tools, _ := r.Body["tools"].([]any)
	add(tools)
	return names
}

// toolResults returns the contents of the tool results a model request carries: Chat Completions
// tool messages or Responses function_call_output items.
func toolResults(r fakemodel.Request) []string {
	var results []string
	messages, _ := r.Body["messages"].([]any)
	items, _ := r.Body["input"].([]any)
	for _, m := range append(messages, items...) {
		msg, _ := m.(map[string]any)
		if msg["role"] == "tool" || msg["type"] == "function_call_output" {
			content, _ := msg["content"].(string)
			output, ok := msg["output"].(string)
			if !ok && msg["output"] != nil { // a list of content parts
				b, _ := json.Marshal(msg["output"])
				output = string(b)
			}
			results = append(results, content+output)
		}
	}
	return results
}

// lastResults describes the tool results of the last model request, for a failure message.
func lastResults(reqs []fakemodel.Request) string {
	if len(reqs) == 0 {
		return "no model request"
	}
	return fmt.Sprintf("%d model requests, the last with tool results %q", len(reqs), toolResults(reqs[len(reqs)-1]))
}

func callLookup(id string) fakemodel.Reply {
	args := `{"orderId":"` + id + `"}`
	return fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: lookup.Name, Arguments: args}}}
}

func toolDefinitions(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "ok"})
	g.tools = []protocol.ToolDefinition{lookup}
	runner := start(t, Config(g.url))
	if status, body, err := execute(t.Context(), runner, "token-defs", "hi"); err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	reqs := g.seenTools()
	if len(reqs) == 0 || (reqs[0].path != "GET /internal/tools" && reqs[0].path != "MCP /internal/mcp") ||
		reqs[0].token != "token-defs" {
		t.Fatalf("the runner did not read its tools from the tool route with the execution's token: %+v", reqs)
	}
	if got := offered(g.model.Requests()[0]); !slices.Contains(got, lookup.Name) {
		t.Errorf("the model was offered %v, want %s", got, lookup.Name)
	}
}

func toolCall(t *testing.T, start Start) {
	g := newGate(t, callLookup("4711"), fakemodel.Reply{Text: "shipped"})
	g.tools = []protocol.ToolDefinition{lookup}
	g.answer = func(string, json.RawMessage) (int, string) {
		return http.StatusOK, `{"result":{"status":"shipped-4711"}}`
	}
	runner := start(t, Config(g.url))
	status, body, err := execute(t.Context(), runner, "token-tool", "Where is 4711?")
	if err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	var invoke *toolReq
	for _, r := range g.seenTools() {
		if r.path == "POST /internal/tools/lookupOrder/invoke" {
			invoke = &r
		}
	}
	if invoke == nil || invoke.token != "token-tool" || !strings.Contains(string(invoke.arguments), `"4711"`) {
		t.Fatalf("no invoke with the execution's token and the model's arguments: %+v", g.seenTools())
	}
	reqs := g.model.Requests()
	if len(reqs) < 2 || !strings.Contains(strings.Join(toolResults(reqs[1]), " "), "shipped-4711") {
		t.Errorf("the tool result did not reach the model: %s", lastResults(reqs))
	}
}

func toolError(t *testing.T, start Start) {
	g := newGate(t, callLookup("x"), fakemodel.Reply{Text: "sorry"})
	g.tools = []protocol.ToolDefinition{lookup}
	g.answer = func(string, json.RawMessage) (int, string) {
		return http.StatusOK, `{"error":{"code":"ToolFailed","detail":"orders service unavailable"}}`
	}
	runner := start(t, Config(g.url))
	status, body, err := execute(t.Context(), runner, "token-err", "Where is x?")
	if err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v, want the execution to go on", status, body, err)
	}
	reqs := g.model.Requests()
	if len(reqs) < 2 || !strings.Contains(strings.Join(toolResults(reqs[1]), " "), "orders service unavailable") {
		t.Errorf("the tool error did not reach the model: %s", lastResults(reqs))
	}
}

// approvalWait: a tool call held for an approval answers after several seconds, within the deadline,
// and its rejection reaches the model as a tool result (0002 §4.3, from 0.4).
func approvalWait(t *testing.T, start Start) {
	g := newGate(t, callLookup("9"), fakemodel.Reply{Text: "not refunded"})
	g.tools = []protocol.ToolDefinition{lookup}
	g.answer = func(string, json.RawMessage) (int, string) {
		time.Sleep(approvalDelay)
		return http.StatusOK, `{"error":{"code":"` + protocol.ApprovalRejected +
			`","detail":"rejected by alice: not this order"}}`
	}
	runner := start(t, Config(g.url))
	requires(t, runner, "0.4", "")
	status, body, err := execute(t.Context(), runner, "token-approval", "Refund 9")
	if err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v, want the execution to wait and go on", status, body, err)
	}
	reqs := g.model.Requests()
	if len(reqs) < 2 || !strings.Contains(strings.Join(toolResults(reqs[1]), " "), protocol.ApprovalRejected) {
		t.Errorf("the rejection did not reach the model: %s", lastResults(reqs))
	}
}

// checkpoints: a runner with the capability saves a checkpoint with the execution's token, and resumes
// from it with a valid output (0002 §3.6, from 0.4).
func checkpoints(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "first"}, fakemodel.Reply{Text: "resumed"})
	runner := start(t, Config(g.url))
	requires(t, runner, "0.4", protocol.Checkpoints)
	if status, body, err := execute(t.Context(), runner, "token-cp", "work"); err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	g.mu.Lock()
	saved := slices.Clone(g.checkpoints)
	g.mu.Unlock()
	if len(saved) == 0 || saved[len(saved)-1].token != "token-cp" || saved[len(saved)-1].runID != "run-token-cp" ||
		!json.Valid(saved[len(saved)-1].value) {
		t.Fatalf("no checkpoint saved with the execution's token: %+v", saved)
	}
	var req map[string]any
	_ = json.Unmarshal(executeBody("token-resume", "work"), &req)
	req["runId"], req["checkpoint"] = "run-token-cp", saved[len(saved)-1].value
	body, _ := json.Marshal(req)
	status, out, err := post(t.Context(), runner+"/v1/executions/resume", body)
	if err != nil || status != http.StatusOK {
		t.Fatalf("resume: %d %s %v", status, out, err)
	}
	var resp protocol.ExecuteResponse
	if err := json.Unmarshal(out, &resp); err != nil || resp.Output == nil {
		t.Errorf("resume answered no output: %s", out)
	}
}

// approvalDelay is how long the fake gate holds a tool call for an approval: longer than an HTTP
// client's usual short timeout, far below the execution's deadline.
const approvalDelay = 5 * time.Second

func toolBudget(t *testing.T, start Start) {
	// One subtest per code: a runner image binds the runner port of the host, so one must stop before the next starts.
	for _, code := range []string{protocol.BudgetExceeded, protocol.CallCycle} {
		t.Run(code, func(t *testing.T) {
			g := newGate(t, callLookup("1"), fakemodel.Reply{Text: "never"})
			g.tools = []protocol.ToolDefinition{lookup}
			g.answer = func(string, json.RawMessage) (int, string) {
				return http.StatusUnprocessableEntity, `{"title":"` + code + `","status":422,"code":"` + code + `"}`
			}
			runner := start(t, Config(g.url))
			status, body, err := execute(t.Context(), runner, "token-budget", "hi")
			var p protocol.Problem
			if err != nil || status != http.StatusUnprocessableEntity || json.Unmarshal(body, &p) != nil || p.Code != code {
				t.Errorf("got %d %s %v, want 422 %s", status, body, err, code)
			}
		})
	}
}

func unknownTool(t *testing.T, start Start) {
	invented := fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "deleteEverything", Arguments: `{}`}}}
	g := newGate(t, invented, fakemodel.Reply{Text: "ok"})
	g.tools = []protocol.ToolDefinition{lookup}
	runner := start(t, Config(g.url))
	if status, body, err := execute(t.Context(), runner, "token-unknown", "hi"); err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	for _, r := range g.seenTools() {
		if strings.HasPrefix(r.path, "POST") {
			t.Errorf("the runner called the gate for an invented tool: %s", r.path)
		}
	}
}

// capabilities reads the runner's descriptor; tests of a later contract version or of an optional
// capability skip runners without them (0002 §11).
func capabilities(t *testing.T, runnerURL string) protocol.Capabilities {
	t.Helper()
	_, body := get(t, runnerURL+"/v1/capabilities")
	var d protocol.Capabilities
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatalf("not a descriptor: %s", body)
	}
	return d
}

// requires skips a runner of a contract older than since, or one without the capability, when
// capability is not empty.
func requires(t *testing.T, runnerURL, since, capability string) {
	t.Helper()
	d := capabilities(t, runnerURL)
	if older(d.Contract, since) {
		t.Skipf("contract %s, the test needs %s", d.Contract, since)
	}
	if capability != "" && !slices.Contains(d.Capabilities, capability) {
		t.Skipf("no %s capability", capability)
	}
}

// minor is the minor version of a 0.x contract version.
// older says whether contract version a comes before b.
func older(a, b string) bool {
	part := func(v string) (int, int) {
		major, minor, _ := strings.Cut(v, ".")
		x, _ := strconv.Atoi(major)
		y, _ := strconv.Atoi(minor)
		return x, y
	}
	am, an := part(a)
	bm, bn := part(b)
	return am < bm || am == bm && an < bn
}

// modelBody is the first model request the fake gate saw.
func (g *gate) modelBody(t *testing.T) map[string]any {
	t.Helper()
	reqs := g.model.Requests()
	if len(reqs) == 0 {
		t.Fatal("the runner made no model call")
	}
	return reqs[0].Body
}

func modelSettings(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "ok"})
	cfg := Config(g.url)
	temperature := 0.25
	cfg.Model.Settings = &protocol.ModelSettings{Temperature: &temperature, MaxOutputTokens: 64}
	runner := start(t, cfg)
	requires(t, runner, "0.3", "")
	if status, body, err := execute(t.Context(), runner, "token-settings", "hi"); err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	body := g.modelBody(t)
	maxTokens := body["max_tokens"]
	if _, responses := body["input"]; responses {
		maxTokens = body["max_output_tokens"]
	}
	if body["temperature"] != 0.25 || maxTokens != float64(64) {
		t.Errorf("temperature %v and maximum output tokens %v, want 0.25 and 64", body["temperature"], maxTokens)
	}
}

// sessionRequest is an execute request of interface ask/v1, for a session with history and state.
func sessionRequest(token, prompt string, turns []protocol.Turn, state json.RawMessage) []byte {
	b, _ := json.Marshal(protocol.ExecuteRequest{
		RunID: "run-" + token, ExecutionToken: token,
		Interface: protocol.Interface{Name: "ask", Version: "v1"},
		Input:     json.RawMessage(fmt.Sprintf(`{"prompt":%q}`, prompt)),
		Deadline:  time.Now().Add(time.Minute), History: turns, State: state,
	})
	return b
}

func history(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "ok"})
	cfg := Config(g.url)
	cfg.Interfaces[0].Session = &protocol.Session{}
	runner := start(t, cfg)
	requires(t, runner, "0.3", protocol.History)
	turns := []protocol.Turn{
		{Input: json.RawMessage(`{"prompt":"first-question"}`), Output: json.RawMessage(`{"text":"first-answer"}`)},
		{Input: json.RawMessage(`{"prompt":"second-question"}`), Output: json.RawMessage(`{"text":"second-answer"}`)},
	}
	status, body, err := post(t.Context(), runner+"/v1/execute",
		sessionRequest("token-history", "third-question", turns, nil))
	if err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	sent, _ := json.Marshal(g.modelBody(t)["messages"])
	last := -1
	for _, want := range []string{"first-question", "first-answer", "second-question", "second-answer", "third-question"} {
		i := strings.Index(string(sent), want)
		if i <= last {
			t.Fatalf("the model did not get %s after the earlier turns: %s", want, sent)
		}
		last = i
	}
}

func state(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: `{"output":{"text":"ok"},"state":{"ticket":"T-90211"}}`})
	cfg := Config(g.url)
	cfg.Interfaces[0].Session = &protocol.Session{StateSchema: json.RawMessage(
		`{"type":"object","properties":{"ticket":{"type":"string"}},"required":["ticket"]}`)}
	runner := start(t, cfg)
	requires(t, runner, "0.3", protocol.History)
	status, body, err := post(t.Context(), runner+"/v1/execute",
		sessionRequest("token-state", "next", []protocol.Turn{}, json.RawMessage(`{"ticket":"T-90210"}`)))
	if err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	if sent, _ := json.Marshal(g.modelBody(t)["messages"]); !strings.Contains(string(sent), "T-90210") {
		t.Errorf("the state did not reach the model: %s", sent)
	}
	var res struct {
		Output struct{ Text string }
		State  struct{ Ticket string }
	}
	if json.Unmarshal(body, &res) != nil || res.Output.Text != "ok" || res.State.Ticket != "T-90211" {
		t.Errorf("got %s, want the output and the new state apart", body)
	}
}

func streaming(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "streamed"})
	runner := start(t, Config(g.url))
	requires(t, runner, "0.3", protocol.Streaming)
	status, body, err := post(t.Context(), runner+"/v1/execute/stream", executeBody("token-stream", "hi"))
	if err != nil || status != http.StatusOK {
		t.Fatalf("got %d %s %v", status, body, err)
	}
	var events []string
	var result string
	for block := range strings.SplitSeq(strings.TrimSpace(string(body)), "\n\n") {
		var event, data string
		for line := range strings.SplitSeq(block, "\n") {
			if v, ok := strings.CutPrefix(line, "event: "); ok {
				event = v
			}
			if v, ok := strings.CutPrefix(line, "data: "); ok {
				data = v
			}
		}
		events = append(events, event)
		if event == "result" {
			result = data
		}
	}
	notDelta := func(e string) bool { return e != "delta" }
	if n := len(events); n == 0 || events[n-1] != "result" || slices.ContainsFunc(events[:n-1], notDelta) {
		t.Fatalf("events %v, want deltas and then one result", events)
	}
	var res protocol.ExecuteResponse
	if json.Unmarshal([]byte(result), &res) != nil || !strings.Contains(string(res.Output), "streamed") {
		t.Errorf("result %s, want the output", result)
	}
}
