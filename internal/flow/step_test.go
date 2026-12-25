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
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// fakeCaller answers calls with answer(target, input); a call ends one pass after it started, so the
// tests see Running first, as with async runs.
type fakeCaller struct {
	answer  func(c Call) *Result
	started map[string]bool
	calls   []Call
}

func (f *fakeCaller) Do(_ context.Context, c Call, start bool) (*Result, bool, error) {
	if f.started == nil {
		f.started = map[string]bool{}
	}
	if !f.started[c.Key] {
		if !start {
			return nil, false, nil
		}
		f.started[c.Key] = true
		f.calls = append(f.calls, c)
		return nil, true, nil
	}
	return f.answer(c), true, nil
}

func raw(s string) *apiextensionsv1.JSON { return &apiextensionsv1.JSON{Raw: []byte(s)} }

func agent(name string) *crewkubev1alpha1.StepTarget {
	return &crewkubev1alpha1.StepTarget{Agent: name}
}

func vars(input string, steps map[string]any) map[string]any {
	var in any
	_ = json.Unmarshal([]byte(input), &in)
	return map[string]any{VarFlow: map[string]any{"input": in}, VarSteps: steps}
}

// run passes a step until it ends, at most ten passes.
func run(t *testing.T, c Caller, s *crewkubev1alpha1.FlowStep, v map[string]any) Outcome {
	t.Helper()
	for range 10 {
		o, err := Step(context.Background(), c, s, v)
		if err != nil {
			t.Fatal(err)
		}
		if o.Phase.Ended() {
			return o
		}
	}
	t.Fatal("the step did not end in ten passes")
	return Outcome{}
}

func echo(c Call) *Result {
	return &Result{Output: json.RawMessage(`{"agent":"` + c.Target.Agent + `","input":` + string(c.Input) + `}`), Revision: c.Target.Agent + "-1"}
}

func TestStepCall(t *testing.T) {
	c := &fakeCaller{answer: echo}
	s := &crewkubev1alpha1.FlowStep{Name: "classify", Call: agent("classifier"),
		Input: raw(`{"logs":"${steps.logs.output.text}","id":"${flow.input.id}","n":"${1 + 2}","literal":"a ${b}"}`)}
	o := run(t, c, s, vars(`{"id":"INC-1"}`, map[string]any{"logs": map[string]any{"output": map[string]any{"text": "disk full"}}}))
	if o.Phase != crewkubev1alpha1.StepSucceeded {
		t.Fatalf("phase %s: %s", o.Phase, o.Message)
	}
	in := o.Output.(map[string]any)["input"].(map[string]any)
	if in["logs"] != "disk full" || in["id"] != "INC-1" || in["n"] != float64(3) || in["literal"] != "a ${b}" {
		t.Errorf("input %v", in)
	}
	if len(o.Revisions) != 1 || o.Revisions[0] != "classifier-1" {
		t.Errorf("revisions %v", o.Revisions)
	}
	if c.calls[0].Key != "classify.0.1" || c.calls[0].Timeout != DefaultTimeout {
		t.Errorf("call %+v", c.calls[0])
	}
}

func TestStepWhen(t *testing.T) {
	c := &fakeCaller{answer: echo}
	s := &crewkubev1alpha1.FlowStep{Name: "approve", Call: agent("x"), When: "flow.input.severity == 'critical'"}
	if o := run(t, c, s, vars(`{"severity":"low"}`, map[string]any{})); o.Phase != crewkubev1alpha1.StepSkipped {
		t.Errorf("phase %s, want Skipped", o.Phase)
	}
	if len(c.calls) != 0 {
		t.Error("a skipped step made a call")
	}
	s.When = "flow.input.severity"
	if o := run(t, c, s, vars(`{"severity":"low"}`, map[string]any{})); o.Reason != ReasonInvalidExpression {
		t.Errorf("a when that is no bool: %+v", o)
	}
}

func TestStepRoute(t *testing.T) {
	route := &crewkubev1alpha1.StepRoute{On: "flow.input.kind", Cases: map[string]crewkubev1alpha1.StepTarget{
		"billing": {Agent: "billing-agent"}, "technical": {Agent: "tech-agent"}}}
	s := &crewkubev1alpha1.FlowStep{Name: "answer", Route: route}
	o := run(t, &fakeCaller{answer: echo}, s, vars(`{"kind":"technical"}`, nil))
	if o.Case != "technical" || o.Output.(map[string]any)["agent"] != "tech-agent" {
		t.Errorf("route: %+v", o)
	}
	o = run(t, &fakeCaller{answer: echo}, s, vars(`{"kind":"other"}`, nil))
	if o.Reason != ReasonNoRoute {
		t.Errorf("unmatched without default: %+v", o)
	}
	route.Default = agent("general-agent")
	o = run(t, &fakeCaller{answer: echo}, s, vars(`{"kind":"other"}`, nil))
	if o.Case != "default" || o.Output.(map[string]any)["agent"] != "general-agent" {
		t.Errorf("default: %+v", o)
	}
}

func TestStepForEach(t *testing.T) {
	c := &fakeCaller{answer: func(cl Call) *Result {
		if strings.Contains(string(cl.Input), `"bad"`) {
			return &Result{Error: "ToolFailed: no"}
		}
		return echo(cl)
	}}
	s := &crewkubev1alpha1.FlowStep{Name: "work", Call: agent("coder"), ForEach: "flow.input.tasks",
		MaxParallel: new(int32(2)), Input: raw(`{"task":"${item}","i":"${index}"}`)}
	o, err := Step(context.Background(), c, s, vars(`{"tasks":["a","b","c"]}`, nil))
	if err != nil || o.Phase != crewkubev1alpha1.StepRunning || len(c.calls) != 2 {
		t.Fatalf("first pass started %d calls, want maxParallel 2: %+v %v", len(c.calls), o, err)
	}
	o = run(t, c, s, vars(`{"tasks":["a","b","c"]}`, nil))
	if o.Phase != crewkubev1alpha1.StepSucceeded || o.Items != 3 || len(o.Outputs) != 3 {
		t.Fatalf("forEach: %+v", o)
	}
	if in := o.Outputs[2].(map[string]any)["input"].(map[string]any); in["task"] != "c" || in["i"] != float64(2) {
		t.Errorf("item order: %v", in)
	}

	o = run(t, &fakeCaller{answer: c.answer}, s, vars(`{"tasks":["a","bad"]}`, nil))
	if o.Phase != crewkubev1alpha1.StepFailed || o.Reason != ReasonCallFailed {
		t.Errorf("a failed item fails the step: %+v", o)
	}
	s.ContinueOnError = true
	o = run(t, &fakeCaller{answer: c.answer}, s, vars(`{"tasks":["a","bad"]}`, nil))
	if o.Phase != crewkubev1alpha1.StepSucceeded || o.Outputs[1] != nil || o.Errors[1] == nil || o.Errors[0] != nil {
		t.Errorf("continueOnError: %+v", o)
	}

	s.MaxItems = new(int32(2))
	if o := run(t, &fakeCaller{answer: echo}, s, vars(`{"tasks":["a","b","c"]}`, nil)); o.Reason != ReasonTooManyItems {
		t.Errorf("maxItems: %+v", o)
	}
}

func TestStepEvaluate(t *testing.T) {
	// The writer echoes its feedback; the reviewer accepts the third draft.
	answer := func(c Call) *Result {
		var in map[string]any
		_ = json.Unmarshal(c.Input, &in)
		if c.Target.Agent == "reviewer" {
			draft := in["draft"].(map[string]any)
			ok := draft["attempt"] == float64(3)
			return &Result{Output: json.RawMessage(`{"approved":` + map[bool]string{true: "true", false: "false"}[ok] + `,"comments":"shorter"}`)}
		}
		b, _ := json.Marshal(map[string]any{"attempt": in["attempt"], "feedback": in["feedback"]})
		return &Result{Output: b}
	}
	s := &crewkubev1alpha1.FlowStep{Name: "draft", Call: agent("writer"),
		Input: raw(`{"attempt":"${attempt.number}","feedback":"${attempt.feedback}"}`),
		Evaluate: &crewkubev1alpha1.StepEvaluate{Call: agent("reviewer"), Input: raw(`{"draft":"${attempt.output}"}`),
			Accept: "evaluation.approved", Feedback: "evaluation.comments"}}
	c := &fakeCaller{answer: answer}
	o := run(t, c, s, vars(`{}`, nil))
	if o.Phase != crewkubev1alpha1.StepSucceeded || o.Attempts != 3 || o.Accepted == nil || !*o.Accepted {
		t.Fatalf("evaluate: %+v", o)
	}
	if o.Output.(map[string]any)["feedback"] != "shorter" {
		t.Errorf("the next attempt gets the feedback: %v", o.Output)
	}
	if len(c.calls) != 6 || c.calls[1].Key != "draft.0.1.eval" {
		t.Errorf("calls: %d, second %s", len(c.calls), c.calls[1].Key)
	}

	s.Evaluate.MaxAttempts = new(int32(2))
	if o := run(t, &fakeCaller{answer: answer}, s, vars(`{}`, nil)); o.Reason != ReasonNotAccepted {
		t.Errorf("exhausted: %+v", o)
	}
	s.Evaluate.OnExhausted = crewkubev1alpha1.ExhaustedUseLast
	o = run(t, &fakeCaller{answer: answer}, s, vars(`{}`, nil))
	if o.Phase != crewkubev1alpha1.StepSucceeded || *o.Accepted || o.Output.(map[string]any)["attempt"] != float64(2) {
		t.Errorf("useLast: %+v", o)
	}

	// A rule-based judge: accept over the step's own output, no evaluator call.
	s.Evaluate = &crewkubev1alpha1.StepEvaluate{Accept: "evaluation.attempt >= 2"}
	c = &fakeCaller{answer: answer}
	if o := run(t, c, s, vars(`{}`, nil)); o.Attempts != 2 || len(c.calls) != 2 {
		t.Errorf("CEL judge: %+v, %d calls", o, len(c.calls))
	}
}

func TestStepRetries(t *testing.T) {
	c := &fakeCaller{answer: func(cl Call) *Result {
		if !strings.HasSuffix(cl.Key, ".r2") {
			return &Result{Error: "Overloaded: busy"}
		}
		return echo(cl)
	}}
	s := &crewkubev1alpha1.FlowStep{Name: "publish", Call: agent("x"), Retries: new(int32(2))}
	if o := run(t, c, s, vars(`{}`, nil)); o.Phase != crewkubev1alpha1.StepSucceeded || len(c.calls) != 3 {
		t.Errorf("retries: %+v, %d calls", o, len(c.calls))
	}
	s.Retries = new(int32(1))
	if o := run(t, &fakeCaller{answer: c.answer}, s, vars(`{}`, nil)); o.Reason != ReasonCallFailed ||
		!strings.Contains(o.Message, "Overloaded") {
		t.Errorf("retries used up: %+v", o)
	}
}

func TestCheck(t *testing.T) {
	ok := crewkubev1alpha1.FlowSpec{Steps: []crewkubev1alpha1.FlowStep{
		{Name: "logs", Call: agent("a")}, {Name: "metrics", Call: agent("b")},
		{Name: "classify", DependsOn: []string{"logs", "metrics"}, Call: agent("c"),
			Input: raw(`{"logs":"${steps.logs.output}"}`)},
	}, Output: raw(`{"severity":"${steps.classify.output.severity}"}`)}
	if err := Check(&ok); err != nil {
		t.Fatal(err)
	}
	if order, _ := Order(ok.Steps); order[2] != 2 {
		t.Errorf("order %v", order)
	}
	for name, mutate := range map[string]func(*crewkubev1alpha1.FlowSpec){
		"duplicate":   func(s *crewkubev1alpha1.FlowSpec) { s.Steps[1].Name = "logs" },
		"unknown dep": func(s *crewkubev1alpha1.FlowSpec) { s.Steps[2].DependsOn = []string{"nope"} },
		"cycle":       func(s *crewkubev1alpha1.FlowSpec) { s.Steps[0].DependsOn = []string{"classify"} },
		"bad when":    func(s *crewkubev1alpha1.FlowSpec) { s.Steps[0].When = "steps.(" },
		"bad input":   func(s *crewkubev1alpha1.FlowSpec) { s.Steps[0].Input = raw(`{"a":"${1 +}"}`) },
		"bad output":  func(s *crewkubev1alpha1.FlowSpec) { s.Output = raw(`{"a":"${)}"}`) },
		"bad accept": func(s *crewkubev1alpha1.FlowSpec) {
			s.Steps[0].Evaluate = &crewkubev1alpha1.StepEvaluate{Accept: "=="}
		},
	} {
		spec := ok.DeepCopy()
		mutate(spec)
		if err := Check(spec); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
