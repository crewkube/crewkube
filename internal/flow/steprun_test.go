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

package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

// fakeAgent answers async runs: a start returns a run ID per idempotency key, the run has ended on its
// second read. It records the starts and the headers it saw.
type fakeAgent struct {
	mu      sync.Mutex
	starts  map[string]int
	reads   map[string]int
	inputs  map[string]string
	headers http.Header
}

func (f *fakeAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headers = r.Header.Clone()
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/interfaces/") {
		key := r.Header.Get("Idempotency-Key")
		f.starts[key]++
		b, _ := io.ReadAll(r.Body)
		f.inputs[key] = string(b)
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, `{"runId":%q,"status":"Queued"}`, key)
		return
	}
	if r.URL.Path == "/v1/services/answer" {
		_, _ = w.Write([]byte(`{"ok":true}`))
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/v1/runs/")
	f.reads[id]++
	if f.reads[id] < 2 {
		_, _ = w.Write([]byte(`{"status":"Running"}`))
		return
	}
	_, _ = fmt.Fprintf(w, `{"status":"Succeeded","revision":"r1","output":{"text":%q}}`, f.inputs[id])
}

func TestRunStep(t *testing.T) {
	agentSrv := &fakeAgent{starts: map[string]int{}, reads: map[string]int{}, inputs: map[string]string{}}
	srv := httptest.NewServer(agentSrv)
	defer srv.Close()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("flow-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	user := &crewkubev1beta1.FlowRunUser{Username: "alice", Issuer: "kubernetes"}
	cfg := &StepConfig{
		Step: crewkubev1beta1.FlowStep{Name: "work", ForEach: "steps.plan.output.items", MaxParallel: new(int32(2)),
			Call: agent("worker"), Input: raw(`{"item":"${item}"}`)},
		Run: "uid", MaxCalls: 10, Needs: []string{"plan"},
		Targets: []TargetEndpoint{{Target: *agent("worker"), Endpoint: Endpoint{URL: srv.URL, User: user}, TokenFile: token}},
	}
	v := Vars(json.RawMessage(`{"id":"x"}`), map[string]Outcome{
		"plan": {Phase: crewkubev1beta1.StepSucceeded, Output: map[string]any{"items": []any{"a", "b", "c"}}}})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	o, err := RunStep(ctx, srv.Client(), cfg, v, 10*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if o.Phase != crewkubev1beta1.StepSucceeded || len(o.Outputs) != 3 {
		t.Fatalf("outcome %+v", o)
	}
	if got := o.Outputs[2].(map[string]any)["text"]; got != `{"item":"c"}` {
		t.Errorf("outputs keep the items' order: %v", o.Outputs)
	}
	for _, k := range []string{"uid/work.0.1", "uid/work.1.1", "uid/work.2.1"} {
		if agentSrv.starts[k] != 1 {
			t.Errorf("call %s started %d times", k, agentSrv.starts[k])
		}
	}
	if agentSrv.headers.Get("Authorization") != "Bearer flow-token" || agentSrv.headers.Get("Crewkube-User") != "alice" {
		t.Errorf("headers %v", agentSrv.headers)
	}
	if len(o.Revisions) != 1 || o.Revisions[0] != "r1" {
		t.Errorf("revisions %v", o.Revisions)
	}
	if len(o.Runs) != 3 || o.Runs[0].Agent != "worker" || o.Runs[0].Interface != "ask" || o.Runs[0].ID == "" {
		t.Errorf("the step's agent runs: %+v", o.Runs)
	}

	// A service, called once, synchronously; a target without an endpoint is an error, not a call.
	svc := crewkubev1beta1.StepTarget{Service: "answers", Path: "/v1/services/answer"}
	cfg = &StepConfig{Step: crewkubev1beta1.FlowStep{Name: "ask", Call: &svc}, Run: "uid", MaxCalls: 1,
		Targets: []TargetEndpoint{{Target: svc, Endpoint: Endpoint{URL: srv.URL}, TokenFile: token}}}
	if o, err = RunStep(ctx, srv.Client(), cfg, Vars(nil, nil), 10*time.Millisecond); err != nil ||
		o.Output.(map[string]any)["ok"] != true {
		t.Fatalf("service step: %+v %v", o, err)
	}
	cfg.Targets = nil
	if _, err = RunStep(ctx, srv.Client(), cfg, Vars(nil, nil), 10*time.Millisecond); err == nil {
		t.Error("a target without an endpoint must fail the step container")
	}

	// A refused call ends the step with the agent's problem.
	refuse := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"code":"Forbidden","detail":"not an allowed caller"}`))
	}))
	defer refuse.Close()
	cfg = &StepConfig{Step: crewkubev1beta1.FlowStep{Name: "x", Call: agent("worker")}, Run: "uid", MaxCalls: 1,
		Targets: []TargetEndpoint{{Target: *agent("worker"), Endpoint: Endpoint{URL: refuse.URL}, TokenFile: token}}}
	if o, _ = RunStep(ctx, refuse.Client(), cfg, Vars(nil, nil), 10*time.Millisecond); o.Phase != crewkubev1beta1.StepFailed ||
		!strings.Contains(o.Message, "Forbidden") {
		t.Errorf("refused call: %+v", o)
	}
}

func TestCallServiceGET(t *testing.T) {
	type seen struct {
		r    *http.Request
		body []byte
	}
	requests := make(chan seen, 2)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		requests <- seen{r, b}
		_, _ = io.WriteString(w, `{"status":"success"}`)
	}))
	defer srv.Close()
	target := crewkubev1beta1.StepTarget{Service: "prometheus", Method: http.MethodGet, Path: "/api/v1/query"}
	res := CallService(t.Context(), srv.Client(), Endpoint{URL: srv.URL, Token: "flow-token"},
		Call{Target: target, Input: json.RawMessage(`{"query":"up","time":1798740000}`), Timeout: time.Minute}, "run/key")
	if res.Error != "" || string(res.Output) != `{"status":"success"}` {
		t.Fatalf("got %+v", res)
	}
	first := <-requests
	got, body := first.r, first.body
	if got.Method != http.MethodGet || got.URL.RawQuery != "query=up&time=1798740000" || len(body) != 0 ||
		got.Header.Get("Idempotency-Key") != "" || got.Header.Get("Authorization") != "Bearer flow-token" {
		t.Errorf("got %s %s, body %q, headers %v", got.Method, got.URL, body, got.Header)
	}
	res = CallService(t.Context(), srv.Client(), Endpoint{URL: srv.URL},
		Call{Target: target, Input: json.RawMessage(`{"filter":{"job":"api"}}`), Timeout: time.Minute}, "run/key")
	if !strings.HasPrefix(res.Error, "InvalidInput: ") {
		t.Errorf("an object argument: %+v", res)
	}
}
