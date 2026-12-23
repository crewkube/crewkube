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
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{
		"3": 3 * time.Second, "0": 0, now.Add(10 * time.Second).Format(http.TimeFormat): 10 * time.Second,
		now.Add(-time.Minute).Format(http.TimeFormat): 0,
	} {
		if got, ok := retryAfter(v, now); !ok || got != want {
			t.Errorf("%q: %v %v, want %v", v, got, ok, want)
		}
	}
	for _, v := range []string{"", "-1", "soon"} {
		if _, ok := retryAfter(v, now); ok {
			t.Errorf("%q is no Retry-After", v)
		}
	}
}

func TestBreakerOpensAndCloses(t *testing.T) {
	now := time.Now()
	b := breaker{now: func() time.Time { return now }}
	for i := range breakerThreshold {
		if ok, _ := b.allow(); !ok {
			t.Fatalf("closed before %d failures", breakerThreshold)
		}
		if opened := b.done(false); opened != (i == breakerThreshold-1) {
			t.Fatalf("failure %d: opened %v", i+1, opened)
		}
	}
	if ok, wait := b.allow(); ok || wait != breakerCooldown {
		t.Fatalf("open: calls fail fast for the cooldown, got %v %v", ok, wait)
	}
	now = now.Add(breakerCooldown)
	if ok, _ := b.allow(); !ok {
		t.Fatal("after the cooldown one probe goes out")
	}
	if ok, _ := b.allow(); ok {
		t.Fatal("only one probe at a time")
	}
	if b.done(false) || !b.open() {
		t.Fatal("a failed probe keeps it open, without reporting again")
	}
	now = now.Add(breakerCooldown)
	b.allow()
	b.done(true)
	if ok, _ := b.allow(); !ok || b.open() {
		t.Fatal("a successful probe closes it")
	}
}

func TestModelBreakerFailsFastAndReports(t *testing.T) {
	r := make(reports, 10)
	e := newEnv(t, options{}, fakemodel.Reply{Status: http.StatusInternalServerError})
	e.gate.cfg.Dependencies = NewDependencies(r)
	for range breakerThreshold {
		if resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`); resp.StatusCode != 503 {
			t.Fatalf("a failing model is ModelUnavailable: %d %s", resp.StatusCode, body)
		}
	}
	if got := next(t, r); !got.failing || got.dependency != "model/local" || !strings.Contains(got.detail, "500") {
		t.Errorf("the open breaker is reported: %+v", got)
	}
	before := len(e.model.Requests())
	resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	if resp.StatusCode != 503 || !strings.Contains(body, protocol.ModelUnavailable) || len(e.model.Requests()) != before {
		t.Errorf("an open breaker fails fast without calling the model: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(scrape(t, e.gate), "crewkube_gate_model_breaker_open 1") {
		t.Error("the breaker state is a metric")
	}
}

func TestModel429RetriedWithinTheDeadline(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Status: http.StatusTooManyRequests, RetryAfter: "0"}, fakemodel.Reply{Text: "hi"})
	resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	if resp.StatusCode != 200 || len(e.model.Requests()) != 2 {
		t.Fatalf("a 429 is retried after its Retry-After: %d %s, %d model requests", resp.StatusCode, body, len(e.model.Requests()))
	}
	if !strings.Contains(scrape(t, e.gate), "crewkube_gate_model_retries_total 1") {
		t.Error("retries are counted")
	}

	e = newEnv(t, options{timeout: 5 * time.Second}, fakemodel.Reply{Status: http.StatusTooManyRequests, RetryAfter: "3600"})
	start := time.Now()
	resp, body = call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	if resp.StatusCode != 503 || !strings.Contains(body, protocol.ModelUnavailable) || time.Since(start) > 3*time.Second {
		t.Errorf("a wait past the deadline is not retried: %d %s after %v", resp.StatusCode, body, time.Since(start))
	}
	if len(e.model.Requests()) != 1 {
		t.Errorf("no retry past the deadline: %d model requests", len(e.model.Requests()))
	}
}

func TestMetricsForScaling(t *testing.T) {
	e := newEnv(t, options{concurrency: 3}, fakemodel.Reply{Text: "hi"})
	out := scrape(t, e.gate)
	for _, want := range []string{"crewkube_gate_calls_in_flight 0", "crewkube_gate_concurrency_limit 3",
		"crewkube_gate_async_runs_queued 0", "crewkube_gate_model_breaker_open 0"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func scrape(t *testing.T, g *Gate) string {
	t.Helper()
	rec := httptest.NewRecorder()
	g.Metrics().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	b, _ := io.ReadAll(rec.Body)
	return string(b)
}

func TestServedModelDiffersFromTheAlias(t *testing.T) {
	var audit lockedBuffer
	e := newEnv(t, options{audit: &audit}, fakemodel.Reply{Text: "hi"})
	e.model.ServedModel = "big-model-2026-12"
	resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, body)
	}
	line := audit.lines(t)[0]
	if line["model"] != agentConfig().Model.Name || line["servedModel"] != "big-model-2026-12" {
		t.Errorf("the audit line records the requested and the served model: %v %v", line["model"], line["servedModel"])
	}
	if !strings.Contains(scrape(t, e.gate), `crewkube_gate_model_answers_total{requested="`+agentConfig().Model.Name+`",served="big-model-2026-12"} 1`) {
		t.Error("a served model that differs shows in the metrics")
	}
	got := e.model.Requests()[0].Header
	if got.Get("Crewkube-Agent") == "" || got.Get("Crewkube-Run-Id") == "" || !strings.HasPrefix(got.Get(budgetHeader), "duration=") {
		t.Errorf("the gateway gets the agent, the run, and the remaining deadline: %v", got)
	}
}

func TestUnsureDecisions(t *testing.T) {
	e := newEnv(t, options{})
	minimum := 0.8
	d := &protocol.Decision{Options: []protocol.DecisionOption{{Name: "escalate"}, {Name: "ignore"}},
		MinConfidence: &minimum, WhenUnsure: "escalate"}
	triage := protocol.Interface{Name: "triage", Version: "v1"}
	for out, want := range map[string]string{
		`{"decision":"ignore","confidence":0.95,"unsure":false}`: `{"decision":"ignore","confidence":0.95,"unsure":false}`,
		`{"decision":"ignore","confidence":0.5,"unsure":false}`:  `{"confidence":0.5,"decision":"escalate","unsure":true}`,
		`{"decision":"ignore","unsure":false}`:                   `{"decision":"escalate","unsure":true}`,
	} {
		if got := string(e.gate.decide(triage, d, json.RawMessage(out))); got != want {
			t.Errorf("%s: got %s, want %s", out, got, want)
		}
	}
	e.gate.decide(triage, &protocol.Decision{}, json.RawMessage(`{"decision":"ignore","unsure":false}`))
	metrics := scrape(t, e.gate)
	for _, want := range []string{
		`crewkube_decisions_total{decision="escalate",interface="triage",unsure="true",version="v1"} 2`,
		`crewkube_decisions_total{decision="ignore",interface="triage",unsure="false",version="v1"} 2`,
	} {
		if !strings.Contains(metrics, want) {
			t.Errorf("missing %s", want)
		}
	}
}
