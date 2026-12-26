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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

func TestParseBudget(t *testing.T) {
	in, err := parseBudget("duration=40s, depth=2, toolCalls=10,tokens=500, cost=0.25, future=7")
	if err != nil || in.duration != 40*time.Second || in.depth != 2 || in.limits[dimToolCalls] != 10 ||
		in.limits[dimTokens] != 500 || in.limits[dimCost] != 250_000 || len(in.limits) != 3 {
		t.Errorf("got %+v %v", in, err)
	}
	if in, _ := parseBudget(""); in.depth != -1 || in.duration != -1 || len(in.limits) != 0 {
		t.Errorf("no header is unlimited: %+v", in)
	}
	for _, bad := range []string{"toolCalls=-1", "depth=x", "duration=soon", "modelCalls", "cost=-1", "cost=1e3"} {
		if _, err := parseBudget(bad); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestBudgetTakesTheSmallerLimit(t *testing.T) {
	in, _ := parseBudget("modelCalls=3, tokens=900, depth=4")
	b := newBudget(map[string]int64{dimModelCalls: 5, dimToolCalls: 2}, 1, in)
	if b.left[dimModelCalls] != 3 || b.left[dimTokens] != 900 || b.left[dimToolCalls] != 2 || b.depth != 1 {
		t.Errorf("got %v depth %d", b.left, b.depth)
	}
	if _, limited := b.left[dimAgentInvocations]; limited {
		t.Error("a dimension nobody limits stays unlimited")
	}
}

func TestBudgetCarveOut(t *testing.T) {
	b := newBudget(map[string]int64{dimModelCalls: 12}, -1, noBudget)
	first := b.reserve(0) // equal share: the caller keeps one
	second := b.reserve(0)
	if first[dimModelCalls] != 6 || second[dimModelCalls] != 2 || b.left[dimModelCalls] != 4 {
		t.Fatalf("parallel reservations: %v %v, left %v", first, second, b.left)
	}
	b.settle(first, map[string]int64{dimModelCalls: 100}, true) // over-reported: clamped to the allotment
	b.settle(second, nil, false)                                // no report: all of it stays charged
	if b.left[dimModelCalls] != 4 || b.used[dimModelCalls] != 8 {
		t.Errorf("after settling: left %v used %v", b.left, b.used)
	}
	if fixed := b.reserve(50); fixed[dimModelCalls] != 2 {
		t.Errorf("a 50%% share of 4: %v", fixed)
	}
}

func TestBudgetParallelNeverExceedsTheRoot(t *testing.T) {
	const root = 1000
	b := newBudget(map[string]int64{dimTokens: root}, -1, noBudget)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			allot := b.reserve(0)
			// Each child spends all it got, and over-reports.
			b.settle(allot, map[string]int64{dimTokens: allot[dimTokens] + 50}, true)
		})
	}
	wg.Wait()
	if b.used[dimTokens] > root || b.left[dimTokens] < 0 || b.used[dimTokens]+b.left[dimTokens] != root {
		t.Errorf("used %d, left %d of %d", b.used[dimTokens], b.left[dimTokens], root)
	}
}

func TestModelCallBudget(t *testing.T) {
	// fakemodel reports 15 tokens per answer; the gate counts them, whatever the runner does.
	e := newEnv(t, options{}, fakemodel.Reply{Text: "a"}, fakemodel.Reply{Text: "b"}, fakemodel.Reply{Text: "c"})
	internal := httptest.NewServer(e.gate.Internal())
	defer internal.Close()
	live := &run{id: "run-1", budget: newBudget(map[string]int64{dimTokens: 20, dimModelCalls: 5}, -1, noBudget)}
	e.gate.mu.Lock()
	e.gate.runs["live"] = live
	e.gate.mu.Unlock()
	models := internal.URL + "/internal/models/local/chat/completions"
	for i, want := range []int{200, 200, 422} { // the second answer overdraws the tokens, the third is refused
		resp, body := call(t, models, "live", `{"model":"small","messages":[]}`)
		if resp.StatusCode != want {
			t.Errorf("call %d: got %d %s", i, resp.StatusCode, body)
		}
	}
	if live.overBudgetDetail() == "" || live.budget.used[dimTokens] != 30 || live.budget.used[dimModelCalls] != 2 {
		t.Errorf("exceeded %v, used %v", (live.overBudgetDetail() != ""), live.budget.used)
	}
}

func TestModelCallCostBudget(t *testing.T) {
	// fakemodel reports 10 prompt and 5 completion tokens: 15 millionths at a price of 1 per million each.
	e := newEnv(t, options{}, fakemodel.Reply{Text: "a"}, fakemodel.Reply{Text: "b"}, fakemodel.Reply{Text: "c"})
	e.gate.cfg.Pricing = &Pricing{Input: 1, Output: 1}
	internal := httptest.NewServer(e.gate.Internal())
	defer internal.Close()
	live := &run{id: "run-1", budget: newBudget(map[string]int64{dimCost: 20}, -1, noBudget)}
	e.gate.mu.Lock()
	e.gate.runs["live"] = live
	e.gate.mu.Unlock()
	models := internal.URL + "/internal/models/local/chat/completions"
	for i, want := range []int{200, 200, 422} { // the second answer overdraws the cost, the third is refused
		resp, body := call(t, models, "live", `{"model":"small","messages":[]}`)
		if resp.StatusCode != want {
			t.Errorf("call %d: got %d %s", i, resp.StatusCode, body)
		}
	}
	if !strings.Contains(live.overBudgetDetail(), dimCost) || live.budget.used[dimCost] != 30 || live.cost.Load() != 30 {
		t.Errorf("exceeded %q, used %v", live.overBudgetDetail(), live.budget.used)
	}
}

func TestReportedCostWinsOverTheEstimate(t *testing.T) {
	g := &Gate{cfg: Config{Pricing: &Pricing{Input: 3, Output: 15}}, metrics: newMetrics()}
	u := usage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}
	for reported, want := range map[string]int64{"0.002": 2000, "": 105, "a lot": 105} {
		current := &run{budget: newBudget(nil, -1, noBudget)}
		g.chargeAnswer(current, u, reported)
		if current.budget.used[dimCost] != want || current.budget.used[dimTokens] != 15 {
			t.Errorf("reported %q: used %v, want cost %d", reported, current.budget.used, want)
		}
	}
	unpriced := &Gate{metrics: newMetrics()}
	current := &run{budget: newBudget(nil, -1, noBudget)}
	if unpriced.chargeAnswer(current, u, ""); current.budget.used[dimCost] != 0 {
		t.Errorf("a model without a price costs nothing: %v", current.budget.used)
	}
}

func peerTool(t *testing.T, target string) Tool {
	tl := lookupTool(t, target)
	tl.Peer = true
	return tl
}

func TestPeerCallCarriesAndSettlesTheBudget(t *testing.T) {
	p := &peer{status: http.StatusOK, body: `{"status":"shipped"}`}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(budgetUsedHeader, "modelCalls=100, tokens=40, toolCalls=0, agentInvocations=0, cost=0.3")
		p.ServeHTTP(w, r)
	}))
	defer srv.Close()
	g := toolGate(t, nil, nil, peerTool(t, srv.URL))
	live := g.runs["live"]
	live.budget = newBudget(map[string]int64{dimModelCalls: 12, dimAgentInvocations: 3, dimCost: 1_000_000}, 2, noBudget)

	if status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"4711"}}`); status != 200 {
		t.Fatalf("got %d %s", status, body)
	}
	sent := p.seen()[0].Header.Get(budgetHeader)
	for _, want := range []string{"depth=1", "modelCalls=6", "agentInvocations=1", "cost=0.5", "duration="} {
		if !strings.Contains(sent, want) {
			t.Errorf("Crewkube-Budget %q lacks %s", sent, want)
		}
	}
	if strings.Contains(sent, "tokens=") {
		t.Errorf("an unlimited dimension is not sent: %q", sent)
	}
	// modelCalls clamped to 6; the invocation unused below is refunded; unlimited tokens are still counted.
	if got := live.budget.usedHeader(); got != "modelCalls=6, tokens=40, toolCalls=1, agentInvocations=1, cost=0.3" {
		t.Errorf("used: %s", got)
	}
	if live.budget.left[dimModelCalls] != 6 || live.budget.left[dimAgentInvocations] != 2 || live.budget.left[dimCost] != 700_000 {
		t.Errorf("left: %v", live.budget.left)
	}
}

func TestPeerCallRefusedOrOverBudget(t *testing.T) {
	p := &peer{status: http.StatusUnprocessableEntity, body: `{"code":"BudgetExceeded"}`}
	srv := httptest.NewServer(p)
	defer srv.Close()

	g := toolGate(t, nil, nil, peerTool(t, srv.URL))
	g.runs["live"].budget = newBudget(nil, 0, noBudget)
	if status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"1"}}`); status != 422 || len(p.seen()) != 0 {
		t.Errorf("no depth left: %d %s, %d calls", status, body, len(p.seen()))
	}

	g = toolGate(t, nil, nil, peerTool(t, srv.URL))
	if status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"1"}}`); status != 422 ||
		code(t, body) != protocol.BudgetExceeded || g.runs["live"].overBudgetDetail() == "" {
		t.Errorf("a peer over its share ends the call tree: %d %s", status, body)
	}
}

func TestIncomingBudgetLowersTheLimits(t *testing.T) {
	var got protocol.ExecuteRequest
	r := fakeRunner(t, goodDescriptor, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		output(`{"text":"ok"}`)(w, r)
	})
	e := newEnv(t, options{runnerURL: r, limits: &protocol.Limits{ModelCalls: 2, Tokens: 900}})
	send := func(budget string) (*http.Response, string) {
		req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", strings.NewReader(`{"prompt":"x"}`))
		req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
		req.Header.Set(budgetHeader, budget)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, string(b)
	}
	resp, body := send("modelCalls=1, toolCalls=4, duration=5s")
	if resp.StatusCode != 200 {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
	if l := got.Limits; l == nil || l.ModelCalls != 1 || l.Tokens != 900 || l.ToolCalls != 4 || time.Until(got.Deadline) > 5*time.Second {
		t.Errorf("runner got limits %+v, deadline in %s", got.Limits, time.Until(got.Deadline))
	}
	if resp.Header.Get(budgetUsedHeader) != "modelCalls=0, tokens=0, toolCalls=0, agentInvocations=0, cost=0" {
		t.Errorf("used: %q", resp.Header.Get(budgetUsedHeader))
	}
	for budget, want := range map[string]int{"toolCalls=x": 400, "duration=0s": 422} {
		if resp, body := send(budget); resp.StatusCode != want || resp.Header.Get(budgetUsedHeader) == "" && want == 422 {
			t.Errorf("%s: got %d %s", budget, resp.StatusCode, body)
		}
	}
}

func TestParallelPeerCallsShareTheBudget(t *testing.T) {
	var mu sync.Mutex
	var sent []string
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		sent = append(sent, r.Header.Get(budgetHeader))
		mu.Unlock()
		<-release // all calls are in flight at once
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	g := toolGate(t, nil, nil, peerTool(t, srv.URL))
	g.runs["live"].budget = newBudget(map[string]int64{dimTokens: 900}, -1, noBudget)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"1"}}`) })
	}
	for {
		mu.Lock()
		n := len(sent)
		mu.Unlock()
		if n == 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	var total int64
	for _, h := range sent {
		in, err := parseBudget(h)
		if err != nil {
			t.Fatal(err)
		}
		total += in.limits[dimTokens]
	}
	// 900/2 + 450/3 + 300/4: each reservation leaves the caller a share, and together they stay within the root.
	if total != 450+150+75 {
		t.Errorf("allotments %v sum to %d", sent, total)
	}
	if left := g.runs["live"].budget.left[dimTokens]; left != 900-675 {
		t.Errorf("unreported use stays charged: left %d", left)
	}
}
