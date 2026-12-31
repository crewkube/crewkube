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
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

const orderSchema = `{"type":"object","properties":{"orderId":{"type":"string"}},"required":["orderId"],"additionalProperties":false}`

// peer is a fake tool target that records what it received and answers with status and body.
type peer struct {
	mu       sync.Mutex
	requests []*http.Request
	bodies   []string
	status   int
	body     string
	delay    time.Duration
}

func (p *peer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	p.requests, p.bodies = append(p.requests, r), append(p.bodies, string(b))
	status, body, delay := p.status, p.body, p.delay
	p.mu.Unlock()
	time.Sleep(delay)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

func (p *peer) seen() []*http.Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests
}

// tokenFile writes a target token as the kubelet would project it.
func tokenFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "peer-token")
	if err := os.WriteFile(path, []byte("peer-token-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func lookupTool(t *testing.T, target string) Tool {
	return Tool{Name: "lookupOrder", Description: "Look up an order.", InputSchema: json.RawMessage(orderSchema),
		URL: target + "/v1/interfaces/lookup/v1", Method: http.MethodPost, TokenFile: tokenFile(t)}
}

// toolGate is a gate with one live run, token "live", and the given tools.
func toolGate(t *testing.T, limits *protocol.Limits, deps *Dependencies, tools ...Tool) *Gate {
	t.Helper()
	modelURL, _ := url.Parse("http://127.0.0.1:1")
	g, err := New(Config{Agent: agentConfig(), ModelURL: modelURL, Timeout: time.Minute, MaxBody: 1 << 20, Concurrency: 1,
		Limits: limits, Tools: tools, Dependencies: deps}, nil)
	if err != nil {
		t.Fatal(err)
	}
	g.runs["live"] = &run{id: "run1", deadline: time.Now().Add(time.Minute), chain: "shop/front,shop/support",
		budget: g.newRunBudget(noBudget)}
	return g
}

func invokeTool(t *testing.T, g *Gate, name, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/internal/tools/"+name+"/invoke", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer live")
	rec := httptest.NewRecorder()
	g.Internal().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

func TestToolList(t *testing.T) {
	g := toolGate(t, nil, nil, lookupTool(t, "http://peer"))
	req := httptest.NewRequest(http.MethodGet, "/internal/tools", nil)
	req.Header.Set("Authorization", "Bearer live")
	rec := httptest.NewRecorder()
	g.Internal().ServeHTTP(rec, req)
	var list protocol.ToolList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Tools) != 1 ||
		list.Tools[0].Name != "lookupOrder" || string(list.Tools[0].InputSchema) != orderSchema {
		t.Errorf("got %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "http://peer") || strings.Contains(rec.Body.String(), "peer-token") {
		t.Error("the runner must not learn targets or token files")
	}
}

func TestToolCallForwardsAsTheAgent(t *testing.T) {
	p := &peer{status: http.StatusOK, body: `{"status":"shipped"}`}
	srv := httptest.NewServer(p)
	defer srv.Close()
	g := toolGate(t, nil, nil, lookupTool(t, srv.URL))

	status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"4711"}}`)
	if status != http.StatusOK || body != `{"result":{"status":"shipped"}}`+"\n" {
		t.Fatalf("got %d %s", status, body)
	}
	r := p.seen()[0]
	for header, want := range map[string]string{
		"Authorization":       "Bearer peer-token-value",
		"Crewkube-Call-Chain": "shop/front,shop/support",
		"Idempotency-Key":     "run1-1",
		"Content-Type":        "application/json",
	} {
		if got := r.Header.Get(header); got != want {
			t.Errorf("%s: got %q, want %q", header, got, want)
		}
	}
	if r.URL.Path != "/v1/interfaces/lookup/v1" || p.bodies[0] != `{"orderId":"4711"}` {
		t.Errorf("target got %s %s", r.URL.Path, p.bodies[0])
	}
}

func TestToolCallGETSendsTheQuery(t *testing.T) {
	p := &peer{status: http.StatusOK, body: `{"data":[]}`}
	srv := httptest.NewServer(p)
	defer srv.Close()
	query := Tool{Name: "queryLogs", Description: "Query the logs.", URL: srv.URL + "/loki/api/v1/query_range",
		Method: http.MethodGet, TokenFile: tokenFile(t), InputSchema: json.RawMessage(
			`{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer"}},"required":["query"]}`)}
	g := toolGate(t, nil, nil, query)

	status, body := invokeTool(t, g, "queryLogs", `{"arguments":{"query":"{app=\"checkout\"}","limit":50}}`)
	if status != http.StatusOK || body != `{"result":{"data":[]}}`+"\n" {
		t.Fatalf("got %d %s", status, body)
	}
	r := p.seen()[0]
	if r.Method != http.MethodGet || r.URL.Query().Get("query") != `{app="checkout"}` || r.URL.Query().Get("limit") != "50" {
		t.Errorf("got %s %s", r.Method, r.URL)
	}
	if p.bodies[0] != "" || r.Header.Get("Content-Type") != "" || r.Header.Get("Authorization") != "Bearer peer-token-value" {
		t.Errorf("a GET has no body and no Content-Type, and still the agent's token: %q %v", p.bodies[0], r.Header)
	}
}

func TestToolCallAnswers(t *testing.T) {
	withOutput := func(tl Tool) Tool {
		tl.OutputSchema = json.RawMessage(`{"type":"object","required":["status"]}`)
		return tl
	}
	for _, tc := range []struct {
		name         string
		status       int
		body         string
		args         string
		output       bool
		wantStatus   int
		want         string // the error code in the 200 answer, or the problem code
		wantFailing  bool   // reported as a failing dependency
		targetCalled bool
	}{
		{name: "invalid arguments", args: `{"arguments":{"order":1}}`, wantStatus: 200, want: protocol.InvalidInput},
		{name: "no arguments", args: `{}`, wantStatus: 200, want: protocol.InvalidInput},
		{name: "forbidden", status: 403, body: `{"code":"Forbidden"}`, wantStatus: 200, want: protocol.Forbidden, targetCalled: true},
		{name: "refused input", status: 400, body: `{"code":"InvalidInput","detail":"bad"}`, wantStatus: 200,
			want: protocol.InvalidInput, targetCalled: true},
		{name: "target fails", status: 502, body: `{"code":"InvalidOutput"}`, wantStatus: 200, want: protocol.ToolFailed,
			wantFailing: true, targetCalled: true},
		{name: "not JSON", status: 200, body: `shipped`, wantStatus: 200, want: protocol.ToolFailed, targetCalled: true},
		{name: "output schema", status: 200, body: `{"state":"x"}`, output: true, wantStatus: 200, want: protocol.ToolFailed,
			targetCalled: true},
		{name: "call cycle", status: 422, body: `{"code":"CallCycle"}`, wantStatus: 422, want: protocol.CallCycle,
			targetCalled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &peer{status: tc.status, body: tc.body}
			srv := httptest.NewServer(p)
			defer srv.Close()
			r := make(reports, 10)
			tl := lookupTool(t, srv.URL)
			if tc.output {
				tl = withOutput(tl)
			}
			g := toolGate(t, nil, NewDependencies(r), tl)
			args := tc.args
			if args == "" {
				args = `{"arguments":{"orderId":"1"}}`
			}
			status, body := invokeTool(t, g, "lookupOrder", args)
			got := ""
			if status == http.StatusOK {
				var a protocol.ToolAnswer
				if json.Unmarshal([]byte(body), &a) == nil && a.Error != nil {
					got = a.Error.Code
				}
			} else {
				got = code(t, body)
			}
			if status != tc.wantStatus || got != tc.want {
				t.Errorf("got %d %s", status, body)
			}
			if called := len(p.seen()) > 0; called != tc.targetCalled {
				t.Errorf("target called: %v", called)
			}
			if tc.wantFailing {
				if rep := next(t, r); !rep.failing || rep.dependency != "tool/lookupOrder" {
					t.Errorf("report: %+v", rep)
				}
			}
			if tc.want == protocol.CallCycle && !g.runs["live"].cycle.Load() {
				t.Error("the run does not know about the cycle")
			}
		})
	}
}

func TestToolCallUnreachableAndDeadline(t *testing.T) {
	g := toolGate(t, nil, nil, lookupTool(t, "http://127.0.0.1:1"))
	status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"1"}}`)
	if status != http.StatusOK || !strings.Contains(body, protocol.ToolFailed) {
		t.Errorf("unreachable target: got %d %s, want a ToolFailed answer", status, body)
	}

	p := &peer{status: 200, body: `{}`, delay: 2 * time.Second}
	srv := httptest.NewServer(p)
	defer srv.Close()
	g = toolGate(t, nil, nil, lookupTool(t, srv.URL))
	g.runs["live"].deadline = time.Now().Add(100 * time.Millisecond)
	start := time.Now()
	status, body = invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"1"}}`)
	if status != http.StatusGatewayTimeout || code(t, body) != protocol.DeadlineExceeded || time.Since(start) > time.Second {
		t.Errorf("slow target: got %d %s after %s", status, body, time.Since(start))
	}
}

func TestToolCallBudgetAndUnknownTool(t *testing.T) {
	p := &peer{status: 200, body: `{}`}
	srv := httptest.NewServer(p)
	defer srv.Close()
	g := toolGate(t, &protocol.Limits{ToolCalls: 1}, nil, lookupTool(t, srv.URL))
	if status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"1"}}`); status != http.StatusOK {
		t.Fatalf("first call: %d %s", status, body)
	}
	status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"2"}}`)
	if status != http.StatusUnprocessableEntity || code(t, body) != protocol.BudgetExceeded || len(p.seen()) != 1 {
		t.Errorf("second call: got %d %s", status, body)
	}
	if status, body := invokeTool(t, g, "deleteEverything", `{"arguments":{}}`); status != http.StatusNotFound {
		t.Errorf("undeclared tool: got %d %s", status, body)
	}
}

// TestToolCallThroughNano runs a call whose model calls a tool, through nano and the gate to a peer.
func TestToolCallThroughNano(t *testing.T) {
	p := &peer{status: http.StatusOK, body: `{"status":"shipped"}`}
	srv := httptest.NewServer(p)
	defer srv.Close()
	audit := &lockedBuffer{}
	e := newEnv(t, options{tools: []Tool{lookupTool(t, srv.URL)}, audit: audit},
		fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "lookupOrder", Arguments: `{"orderId":"4711"}`}}},
		fakemodel.Reply{Text: "It shipped."})
	resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"4711?"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
	if len(p.seen()) != 1 || p.seen()[0].Header.Get("Crewkube-Call-Chain") != "shop/support" {
		t.Errorf("peer calls: %d", len(p.seen()))
	}
	if second, _ := json.Marshal(e.model.Requests()[1].Body); !strings.Contains(string(second), "shipped") {
		t.Error("the tool result did not reach the model")
	}
	if lines := audit.lines(t); len(lines) != 1 || lines[0]["toolCalls"] != float64(1) {
		t.Errorf("audit: %v", lines)
	}
}

func TestIncomingCallCycle(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Text: "hi"})
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", strings.NewReader(`{"prompt":"x"}`))
	req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
	req.Header.Set("Crewkube-Call-Chain", "shop/front, shop/support ,shop/triage")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnprocessableEntity || code(t, string(b)) != protocol.CallCycle {
		t.Errorf("got %d %s", resp.StatusCode, b)
	}
	if len(e.model.Requests()) != 0 {
		t.Error("a cycle must be refused before any work")
	}
}
