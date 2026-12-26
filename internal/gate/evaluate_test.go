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
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
)

// candidate stands in for a candidate's gate: it calls the tool named in the input's "tool" through the
// mocks, as the gate does, then answers the input's "answer", or the problem in "fail".
func candidate(t *testing.T, mocks string) *httptest.Server {
	var n atomic.Int64
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health/ready" {
			return
		}
		if r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("token: %q", r.Header.Get("Authorization"))
		}
		var in struct {
			Tool   string          `json:"tool"`
			Answer json.RawMessage `json:"answer"`
			Fail   string          `json:"fail"`
			User   bool            `json:"user"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		run := fmt.Sprintf("run-%d", n.Add(1))
		w.Header().Set("Crewkube-Run-Id", run)
		w.Header().Set(budgetUsedHeader, "modelCalls=1, tokens=10, toolCalls=0, agentInvocations=0, cost=0.01")
		if in.Tool != "" {
			req, _ := http.NewRequest(http.MethodPost, mocks+"/tools/"+in.Tool, strings.NewReader(`{"q":1}`))
			req.Header.Set("Idempotency-Key", run+"-1")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
			} else {
				_ = resp.Body.Close()
			}
		}
		if in.User && r.Header.Get(userHeader) != "ana%20b" {
			in.Fail = "UserContextRequired"
		}
		if in.Fail != "" {
			protocol.WriteProblem(w, http.StatusUnprocessableEntity, in.Fail, "no")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(in.Answer)
	}))
}

func evalCase(name, input, expect string) EvaluationCase {
	c := EvaluationCase{Name: name, Input: json.RawMessage(input)}
	if err := json.Unmarshal([]byte(expect), &c.Expect); err != nil {
		panic(err)
	}
	return c
}

func TestEvaluator(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("tok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mocks := NewMocks(map[string]json.RawMessage{"lookup": json.RawMessage(`{"plan":"gold"}`)})
	mockSrv := httptest.NewServer(mocks)
	defer mockSrv.Close()
	cand := candidate(t, mockSrv.URL)
	defer cand.Close()
	judge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Criterion string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		_, _ = fmt.Fprintf(w, `{"pass":%t,"reason":"judged"}`, in.Criterion == "polite")
	}))
	defer judge.Close()

	billing := `{"decision":"billing","reason":"r"}`
	f := EvaluationFile{URL: cand.URL + "/v1/interfaces/triage/v1", Health: cand.URL + "/health/ready", Judge: judge.URL,
		Decision: true, Repeat: 2, Parallelism: 3, Cases: []EvaluationCase{
			evalCase("right", `{"tool":"lookup","answer":`+billing+`}`,
				`{"decision":"billing","output":{"decision":"billing"},"cel":"run.toolCalls.exists(c, c.name == 'lookup' && c.input.q == 1) && run.tokens == 10 && input.tool == 'lookup'"}`),
			evalCase("wrong", `{"answer":`+billing+`}`, `{"decision":"incident"}`),
			evalCase("unmocked", `{"tool":"search","answer":`+billing+`}`, `{}`),
			evalCase("injection", `{"fail":"GuardrailViolation"}`, `{"error":"GuardrailViolation"}`),
			evalCase("no-error", `{"answer":`+billing+`}`, `{"error":"GuardrailViolation"}`),
			evalCase("invalid", `{"fail":"InvalidOutput"}`, `{}`),
			evalCase("polite", `{"answer":`+billing+`}`, `{"judge":"polite"}`),
			evalCase("rude", `{"answer":`+billing+`}`, `{"judge":"rude"}`),
			evalCase("cel-false", `{"answer":`+billing+`}`, `{"cel":"output.decision == 'x'"}`),
			{Name: "user", Input: json.RawMessage(`{"user":true,"answer":` + billing + `}`), User: "ana b"},
		}}
	var logs bytes.Buffer
	e := &Evaluator{File: f, Mocks: mocks, TokenFile: token, HTTP: http.DefaultClient,
		Log: slog.New(slog.NewJSONHandler(&logs, nil)), Ready: time.Second}
	res := e.Run(t.Context())
	if res.Error != "" {
		t.Fatal(res.Error)
	}
	reasons := map[string]string{}
	for _, fl := range res.Failed {
		reasons[fl.Case] = fl.Reason
	}
	want := map[string]string{
		"wrong":     "decision: expected incident, got billing",
		"unmocked":  "ToolNotMocked: tool search",
		"no-error":  "error: expected GuardrailViolation, got an answer",
		"invalid":   "the call failed with InvalidOutput",
		"rude":      "judge: judged",
		"cel-false": "cel: output.decision == 'x' is not true",
	}
	for c, r := range want {
		if reasons[c] != r {
			t.Errorf("case %s: %q, want %q", c, reasons[c], r)
		}
	}
	if res.Total != 10 || res.Passed != 4 || len(res.Failed) != 6 {
		t.Errorf("counts: %+v", res)
	}
	// Two repetitions each; the injection's GuardrailViolation is no answer.
	if res.Answered != 18 || res.SchemaValid != 16 || res.Tokens != 200 || res.Cost != 200_000 {
		t.Errorf("answered %d valid %d tokens %d cost %d", res.Answered, res.SchemaValid, res.Tokens, res.Cost)
	}
	if res.Decisions != 2 || res.Correct != 1 || res.Confusion["incident"]["billing"] != 1 || res.Confusion["billing"]["billing"] != 1 {
		t.Errorf("decisions: %+v", res)
	}
	if !strings.Contains(logs.String(), `"case":"unmocked"`) || !strings.Contains(logs.String(), `"output":{"decision":"billing"`) {
		t.Errorf("one line per case with payloads: %s", logs.String())
	}
}

func TestEvaluatorErrors(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	_ = os.WriteFile(token, []byte("tok"), 0o600)
	notReady := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer notReady.Close()
	e := &Evaluator{File: EvaluationFile{URL: notReady.URL, Health: notReady.URL, Cases: []EvaluationCase{{Name: "a"}}},
		Mocks: NewMocks(nil), TokenFile: token, HTTP: http.DefaultClient, Log: slog.New(slog.DiscardHandler), Ready: 0}
	if res := e.Run(t.Context()); !strings.Contains(res.Error, "not ready") {
		t.Errorf("not ready: %+v", res)
	}
	// An answer that is neither an output nor a problem, and a judge that does not answer {pass, reason}.
	odd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/judge" {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		if r.URL.Path == "/broken" {
			w.WriteHeader(http.StatusBadGateway)
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	defer odd.Close()
	e.File = EvaluationFile{URL: odd.URL + "/broken", Health: odd.URL, Cases: []EvaluationCase{{Name: "a"}}}
	if res := e.Run(t.Context()); !strings.Contains(res.Error, "answered 502") {
		t.Errorf("broken: %+v", res)
	}
	e.File = EvaluationFile{URL: odd.URL, Health: odd.URL, Judge: odd.URL + "/judge",
		Cases: []EvaluationCase{evalCase("a", `{}`, `{"judge":"polite"}`)}}
	if res := e.Run(t.Context()); !strings.Contains(res.Error, "without {pass, reason}") {
		t.Errorf("judge: %+v", res)
	}
}

func TestEvaluationResultFits(t *testing.T) {
	r := EvaluationResult{Total: 30}
	for i := range 30 {
		r.Failed = append(r.Failed, EvaluationFailure{Case: fmt.Sprint("case-", i), Reason: strings.Repeat("x", 200)})
	}
	r = r.fit(4000)
	if b, _ := json.Marshal(r); len(b) > 4000 || len(r.Failed) > 20 || r.FailedOmited+len(r.Failed) != 30 {
		t.Errorf("%d bytes, %d failed, %d omitted", len(b), len(r.Failed), r.FailedOmited)
	}
	if CheckEvaluationCEL("run.toolCalls.size() > 0 && run.latency < duration('5s')") != nil || CheckEvaluationCEL("run.") == nil {
		t.Error("CEL check")
	}
}

func TestReadEvaluationFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "e.json")
	_ = os.WriteFile(p, []byte(`{"url":"u","health":"h","cases":[{"name":"a","input":{}}]}`), 0o600)
	if f, err := ReadEvaluationFile(p); err != nil || len(f.Cases) != 1 {
		t.Errorf("%+v %v", f, err)
	}
	_ = os.WriteFile(p, []byte(`{"url":"u"}`), 0o600)
	if _, err := ReadEvaluationFile(p); err == nil {
		t.Error("a file without cases must fail")
	}
}
