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
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// Start starts the runner under test. Its model calls must go to modelsURL, the fake gate's
// passthrough for the agent's provider (the configuration's model.baseURL). It returns the
// runner's base URL and stops the runner when the test ends.
type Start func(t *testing.T, modelsURL string) (runnerURL string)

// Run checks the runner that start starts against the runtime contract.
func Run(t *testing.T, start Start) {
	t.Run("mandatory routes", func(t *testing.T) { mandatoryRoutes(t, start) })
	t.Run("descriptor", func(t *testing.T) { descriptor(t, start) })
	t.Run("sync execution", func(t *testing.T) { syncExecution(t, start) })
	t.Run("cancellation", func(t *testing.T) { cancellation(t, start) })
	t.Run("isolation", func(t *testing.T) { isolation(t, start) })
	t.Run("model failure", func(t *testing.T) { modelFailure(t, start) })
}

// gate is a fake gate: the internal model passthrough backed by the fake model.
// It records each model call's execution token and when a call was cancelled.
type gate struct {
	model *fakemodel.Server
	url   string

	mu        sync.Mutex
	calls     []call
	cancelled []time.Time
}

// call is one model call as the gate saw it.
type call struct {
	token, body string
}

func newGate(t *testing.T, replies ...fakemodel.Reply) *gate {
	t.Helper()
	g := &gate{model: fakemodel.New(replies...)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token == "" {
			token = r.Header.Get("X-Api-Key")
		}
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		g.mu.Lock()
		g.calls = append(g.calls, call{token: token, body: string(body)})
		g.mu.Unlock()
		g.model.ServeHTTP(w, r)
		if r.Context().Err() != nil {
			g.mu.Lock()
			g.cancelled = append(g.cancelled, time.Now())
			g.mu.Unlock()
		}
	}))
	t.Cleanup(srv.Close)
	g.url = srv.URL + "/internal/models/default"
	return g
}

func (g *gate) seen() (calls []call, cancelled []time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.calls), slices.Clone(g.cancelled)
}

func executeBody(token, prompt string) []byte {
	b, _ := json.Marshal(protocol.ExecuteRequest{
		RunID: "run-" + token, ExecutionToken: token,
		Interface: protocol.Interface{Name: "ask", Version: "v1"},
		Input:     json.RawMessage(fmt.Sprintf(`{"prompt":%q}`, prompt)),
		Deadline:  time.Now().Add(time.Minute),
	})
	return b
}

func execute(ctx context.Context, runnerURL, token, prompt string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, runnerURL+"/v1/execute",
		bytes.NewReader(executeBody(token, prompt)))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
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
	runner := start(t, newGate(t, fakemodel.Reply{Text: "ok"}).url)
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
	runner := start(t, newGate(t).url)
	_, body := get(t, runner+"/v1/capabilities")
	var d protocol.Capabilities
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatalf("not a descriptor: %s", body)
	}
	if d.Contract != protocol.ContractVersion {
		t.Errorf("contract %q, want %q", d.Contract, protocol.ContractVersion)
	}
	if d.Harness == "" || d.Version == "" {
		t.Errorf("harness and version are required: %+v", d)
	}
	if len(d.Protocols) == 0 {
		t.Errorf("no model protocols")
	}
	for _, p := range d.Protocols {
		if p != protocol.OpenAIChat && p != protocol.AnthropicMessages {
			t.Errorf("unknown protocol %q", p)
		}
	}
	if d.MaxConcurrency < 1 {
		t.Errorf("maxConcurrency %d, want at least 1", d.MaxConcurrency)
	}
}

func syncExecution(t *testing.T, start Start) {
	g := newGate(t, fakemodel.Reply{Text: "Paris"})
	runner := start(t, g.url)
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
	runner := start(t, g.url)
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
	runner := start(t, g.url)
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
	runner := start(t, newGate(t, fakemodel.Reply{Status: http.StatusServiceUnavailable}).url)
	status, body, err := execute(t.Context(), runner, "token-fail", "hi")
	var p protocol.Problem
	if err != nil || status != http.StatusServiceUnavailable ||
		json.Unmarshal(body, &p) != nil || p.Code != protocol.ModelUnavailable {
		t.Errorf("got %d %s %v, want 503 ModelUnavailable", status, body, err)
	}
}
