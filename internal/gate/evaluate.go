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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/cel-go/cel"

	"github.com/crewkube/crewkube/internal/protocol"
)

// The gate image in evaluate mode is one run of an AgentEvaluation (proposal 0004): it serves the mocked
// tools, calls the candidate once per case and repetition, checks every assertion, logs one JSON line per
// case (payloads only there), and returns counts for the status.

// ToolNotMocked is the problem code of a tool call that has no mock.
const ToolNotMocked = "ToolNotMocked"

// EvaluationFile is the run's configuration, written by the operator.
type EvaluationFile struct {
	URL         string                     `json:"url"`    // the candidate's interface route
	Health      string                     `json:"health"` // the candidate's readiness route
	Judge       string                     `json:"judge,omitempty"`
	Decision    bool                       `json:"decision,omitempty"`
	Repeat      int                        `json:"repeat"`
	Parallelism int                        `json:"parallelism"`
	Mocks       map[string]json.RawMessage `json:"mocks,omitempty"`
	Cases       []EvaluationCase           `json:"cases"`
}

// EvaluationCase is one case, as the API has it.
type EvaluationCase struct {
	Name   string          `json:"name"`
	Input  json.RawMessage `json:"input"`
	User   string          `json:"user,omitempty"`
	Expect struct {
		Output   json.RawMessage `json:"output,omitempty"`
		Decision string          `json:"decision,omitempty"`
		CEL      string          `json:"cel,omitempty"`
		Error    string          `json:"error,omitempty"`
		Judge    string          `json:"judge,omitempty"`
	} `json:"expect"`
}

// EvaluationResult is what a run writes as the Job's termination message (at most 4 KiB).
type EvaluationResult struct {
	Error        string                    `json:"error,omitempty"`
	Total        int                       `json:"total"`
	Passed       int                       `json:"passed"`
	Answered     int                       `json:"answered"`  // calls that got an output or InvalidOutput
	SchemaValid  int                       `json:"valid"`     // of those, outputs the gate accepted
	Decisions    int                       `json:"decisions"` // cases with a decision assertion
	Correct      int                       `json:"correct"`
	Confusion    map[string]map[string]int `json:"confusion,omitempty"`
	P95Millis    int64                     `json:"p95Ms"`
	Tokens       int64                     `json:"tokens"`
	Failed       []EvaluationFailure       `json:"failed,omitempty"`
	FailedOmited int                       `json:"failedOmitted,omitempty"`
}

// EvaluationFailure is one failed case.
type EvaluationFailure struct {
	Case   string `json:"case"`
	Reason string `json:"reason"`
}

// Names of the CEL variables, which are also the keys of the case log line and the judge's input.
const (
	keyInput  = "input"
	keyOutput = "output"
	keyName   = "name"
)

var evalEnv, _ = cel.NewEnv(cel.Variable(keyInput, cel.DynType), cel.Variable(keyOutput, cel.DynType),
	cel.Variable("run", cel.MapType(cel.StringType, cel.DynType)))

// CheckEvaluationCEL compiles a case's cel assertion; the operator refuses one that does not compile.
func CheckEvaluationCEL(expr string) error {
	_, iss := evalEnv.Compile(expr)
	return iss.Err()
}

// Mocks serves the mocked tools at POST /tools/{name} and records each call by run.
type Mocks struct {
	answers map[string]json.RawMessage
	mu      sync.Mutex
	calls   map[string][]toolCall // by run ID
}

type toolCall struct {
	Name   string          `json:"name"`
	Input  json.RawMessage `json:"input"`
	Mocked bool            `json:"-"`
}

// NewMocks returns the mock server for these answers.
func NewMocks(answers map[string]json.RawMessage) *Mocks {
	return &Mocks{answers: answers, calls: map[string][]toolCall{}}
}

func (m *Mocks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name, ok := strings.CutPrefix(r.URL.Path, "/tools/")
	if r.Method != http.MethodPost || !ok {
		http.NotFound(w, r)
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if !json.Valid(body) {
		body = json.RawMessage("null")
	}
	// The gate's Idempotency-Key for a tool call is <run ID>-<call number>.
	run := r.Header.Get("Idempotency-Key")
	if i := strings.LastIndex(run, "-"); i >= 0 {
		run = run[:i]
	}
	answer, mocked := m.answers[name]
	m.mu.Lock()
	m.calls[run] = append(m.calls[run], toolCall{Name: name, Input: body, Mocked: mocked})
	m.mu.Unlock()
	if !mocked {
		protocol.WriteProblem(w, http.StatusNotFound, ToolNotMocked, "the evaluation has no mock for tool "+name)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(answer)
}

func (m *Mocks) take(run string) []toolCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.calls[run]
	delete(m.calls, run)
	return c
}

// Evaluator runs one evaluation.
type Evaluator struct {
	File      EvaluationFile
	Mocks     *Mocks
	TokenFile string // re-read for every request: the kubelet refreshes it
	HTTP      *http.Client
	Log       *slog.Logger
	Ready     time.Duration // how long the candidate may take to become ready
}

// answer is one call's outcome.
type evalAnswer struct {
	status   int
	code     string // the problem code of a failed call
	output   json.RawMessage
	latency  time.Duration
	tokens   int64
	runID    string
	tools    []toolCall
	callFail error // the call could not be made at all
}

// Run waits for the candidate, then calls every case and returns the counts.
func (e *Evaluator) Run(ctx context.Context) EvaluationResult {
	if err := e.waitReady(ctx); err != nil {
		return EvaluationResult{Error: err.Error()}
	}
	f := e.File
	type verdict struct {
		reason   string
		decision string
		answers  []evalAnswer
	}
	verdicts := make([]verdict, len(f.Cases))
	sem := make(chan struct{}, max(f.Parallelism, 1))
	var wg sync.WaitGroup
	var fatal error
	var fatalOnce sync.Once
	for i, c := range f.Cases {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			v := &verdicts[i]
			for range max(f.Repeat, 1) {
				a := e.call(ctx, c)
				if a.callFail != nil {
					fatalOnce.Do(func() { fatal = fmt.Errorf("case %s: %w", c.Name, a.callFail) })
					return
				}
				v.answers = append(v.answers, a)
				reason, decision, err := e.check(ctx, c, a)
				if err != nil {
					fatalOnce.Do(func() { fatal = fmt.Errorf("case %s: %w", c.Name, err) })
					return
				}
				if v.decision == "" {
					v.decision = decision
				}
				if reason != "" && v.reason == "" {
					v.reason, v.decision = reason, decision
				}
			}
			line, _ := json.Marshal(map[string]any{"case": c.Name, keyInput: c.Input, keyOutput: v.answers[len(v.answers)-1].output,
				"passed": v.reason == "", "reason": v.reason})
			e.Log.Info("case", "result", json.RawMessage(line))
		})
	}
	wg.Wait()
	if fatal != nil {
		return EvaluationResult{Error: fatal.Error()}
	}
	res := EvaluationResult{Total: len(f.Cases)}
	var latencies []time.Duration
	for i, c := range f.Cases {
		v := verdicts[i]
		if v.reason == "" {
			res.Passed++
		} else {
			res.Failed = append(res.Failed, EvaluationFailure{Case: c.Name, Reason: truncate(v.reason, 200)})
		}
		for _, a := range v.answers {
			latencies = append(latencies, a.latency)
			res.Tokens += a.tokens
			if a.status == http.StatusOK || a.code == protocol.InvalidOutput {
				res.Answered++
				if a.status == http.StatusOK {
					res.SchemaValid++
				}
			}
		}
		if c.Expect.Decision != "" {
			res.Decisions++
			if v.decision == c.Expect.Decision {
				res.Correct++
			}
			if res.Confusion == nil {
				res.Confusion = map[string]map[string]int{}
			}
			if res.Confusion[c.Expect.Decision] == nil {
				res.Confusion[c.Expect.Decision] = map[string]int{}
			}
			res.Confusion[c.Expect.Decision][cmp(v.decision, "none")]++
		}
	}
	slices.Sort(latencies)
	if n := len(latencies); n > 0 {
		res.P95Millis = latencies[(n*95+99)/100-1].Milliseconds()
	}
	return res.fit(4000)
}

func cmp(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// fit drops failed cases until the result fits a termination message.
func (r EvaluationResult) fit(limit int) EvaluationResult {
	if len(r.Failed) > 20 {
		r.FailedOmited += len(r.Failed) - 20
		r.Failed = r.Failed[:20]
	}
	for {
		b, _ := json.Marshal(r)
		if len(b) <= limit || len(r.Failed) == 0 {
			return r
		}
		r.Failed = r.Failed[:len(r.Failed)-1]
		r.FailedOmited++
	}
}

func (e *Evaluator) waitReady(ctx context.Context) error {
	deadline := time.Now().Add(e.Ready)
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.File.Health, nil)
		if err != nil {
			return err
		}
		resp, err := e.HTTP.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the candidate was not ready within %s", e.Ready)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func (e *Evaluator) call(ctx context.Context, c EvaluationCase) evalAnswer {
	input := c.Input
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	start := time.Now()
	resp, body, err := e.post(ctx, e.File.URL, input, func(h http.Header) {
		if c.User != "" {
			h.Set(userHeader, url.PathEscape(c.User))
		}
	})
	if err != nil {
		return evalAnswer{callFail: err}
	}
	a := evalAnswer{status: resp.StatusCode, latency: time.Since(start), runID: resp.Header.Get("Crewkube-Run-Id")}
	a.tokens = usedTokens(resp.Header.Get(budgetUsedHeader))
	if resp.StatusCode == http.StatusOK {
		a.output = body
	} else {
		var p protocol.Problem
		if json.Unmarshal(body, &p) != nil || p.Code == "" {
			return evalAnswer{callFail: fmt.Errorf("the candidate answered %d: %s", resp.StatusCode, truncate(string(body), 200))}
		}
		a.code = p.Code
	}
	a.tools = e.Mocks.take(a.runID)
	return a
}

func usedTokens(header string) int64 {
	for part := range strings.SplitSeq(header, ",") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(part), dimTokens+"="); ok {
			n, _ := strconv.ParseInt(v, 10, 64)
			return n
		}
	}
	return 0
}

func (e *Evaluator) post(ctx context.Context, target string, body []byte, headers func(http.Header)) (*http.Response, []byte, error) {
	token, err := os.ReadFile(e.TokenFile)
	if err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(authorization, "Bearer "+strings.TrimSpace(string(token)))
	if headers != nil {
		headers(req.Header)
	}
	resp, err := e.HTTP.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return resp, b, err
}

// check answers why the answer fails the case, or "", and the decision it holds; an error means the judge
// could not be asked.
func (e *Evaluator) check(ctx context.Context, c EvaluationCase, a evalAnswer) (reason, decision string, err error) {
	x := c.Expect
	for _, t := range a.tools {
		if !t.Mocked {
			return ToolNotMocked + ": tool " + t.Name, "", nil
		}
	}
	if x.Error != "" {
		if a.code != x.Error {
			return fmt.Sprintf("error: expected %s, got %s", x.Error, cmp(a.code, "an answer")), "", nil
		}
		return "", "", nil
	}
	if a.code != "" {
		return "the call failed with " + a.code, "", nil
	}
	var out any
	_ = json.Unmarshal(a.output, &out)
	if e.File.Decision {
		if m, ok := out.(map[string]any); ok {
			decision, _ = m["decision"].(string)
		}
	}
	if x.Decision != "" && decision != x.Decision {
		return fmt.Sprintf("decision: expected %s, got %s", x.Decision, cmp(decision, "none")), decision, nil
	}
	if len(x.Output) > 0 {
		var want any
		if err := json.Unmarshal(x.Output, &want); err != nil || !containsJSON(want, out) {
			return "output: the answer does not contain the expected output", decision, nil
		}
	}
	if x.CEL != "" {
		if why := evalCEL(x.CEL, c.Input, out, a); why != "" {
			return why, decision, nil
		}
	}
	if x.Judge != "" {
		why, err := e.judge(ctx, x.Judge, c.Input, a.output)
		if err != nil || why != "" {
			return why, decision, err
		}
	}
	return "", decision, nil
}

// containsJSON matches objects by key, recursively; arrays and scalars must be equal.
func containsJSON(want, got any) bool {
	if w, ok := want.(map[string]any); ok {
		g, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range w {
			if gv, found := g[k]; !found || !containsJSON(v, gv) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(want, got)
}

func evalCEL(expr string, input json.RawMessage, output any, a evalAnswer) string {
	var in any
	_ = json.Unmarshal(input, &in)
	calls := make([]any, 0, len(a.tools))
	for _, t := range a.tools {
		var args any
		_ = json.Unmarshal(t.Input, &args)
		calls = append(calls, map[string]any{keyName: t.Name, keyInput: args})
	}
	ast, iss := evalEnv.Compile(expr)
	if iss.Err() != nil {
		return "cel: " + iss.Err().Error()
	}
	prg, err := evalEnv.Program(ast)
	if err != nil {
		return "cel: " + err.Error()
	}
	v, _, err := prg.Eval(map[string]any{keyInput: in, keyOutput: output,
		"run": map[string]any{"toolCalls": calls, "latency": a.latency, "tokens": a.tokens}})
	if err != nil {
		return "cel: " + err.Error()
	}
	if ok, isBool := v.Value().(bool); !isBool || !ok {
		return "cel: " + expr + " is not true"
	}
	return ""
}

// judge asks the judge interface whether the output meets the criterion: "" if it does, else why not.
func (e *Evaluator) judge(ctx context.Context, criterion string, input, output json.RawMessage) (string, error) {
	if e.File.Judge == "" {
		return "", errors.New("a case has a judge assertion, but the evaluation has no judge")
	}
	body, _ := json.Marshal(map[string]any{"criterion": criterion, keyInput: input, keyOutput: output})
	resp, b, err := e.post(ctx, e.File.Judge, body, nil)
	if err != nil {
		return "", fmt.Errorf("judge: %w", err)
	}
	var v struct {
		Pass   *bool  `json:"pass"`
		Reason string `json:"reason"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &v) != nil || v.Pass == nil {
		return "", fmt.Errorf("the judge answered %d without {pass, reason}: %s", resp.StatusCode, truncate(string(b), 200))
	}
	if !*v.Pass {
		return "judge: " + cmp(v.Reason, "the criterion is not met"), nil
	}
	return "", nil
}

// ReadEvaluationFile reads the run's configuration.
func ReadEvaluationFile(path string) (EvaluationFile, error) {
	var f EvaluationFile
	b, err := os.ReadFile(path)
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, err
	}
	if f.URL == "" || f.Health == "" || len(f.Cases) == 0 {
		return f, errors.New("the evaluation file needs url, health, and cases")
	}
	return f, nil
}
