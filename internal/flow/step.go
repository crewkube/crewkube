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
	"maps"
	"slices"
	"time"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

// Step failure reasons (0001 §3): reasons in the FlowRun, not HTTP error codes.
const (
	ReasonNoRoute           = "NoRoute"
	ReasonTooManyItems      = "TooManyItems"
	ReasonNotAccepted       = "NotAccepted"
	ReasonCallFailed        = "CallFailed"
	ReasonInvalidExpression = "InvalidExpression"
)

// Defaults of the step fields.
const (
	DefaultMaxItems    = 20
	DefaultMaxParallel = 5
	DefaultMaxAttempts = 3
	DefaultTimeout     = 5 * time.Minute
)

// Call is one call of a step. Its key is stable across restarts: the same key is the same call.
type Call struct {
	Key     string
	Target  crewkubev1beta1.StepTarget
	Input   json.RawMessage
	Timeout time.Duration
}

// Result is how a call ended: its output, or its error as "Code: detail".
type Result struct {
	Output   json.RawMessage `json:"output,omitempty"`
	Error    string          `json:"error,omitempty"`
	Revision string          `json:"revision,omitempty"`
}

// Caller makes the calls. Do answers the call's result once it has ended; while it runs, nil and
// started true. With start false it starts no new call and answers nil and false for one not started.
type Caller interface {
	Do(ctx context.Context, c Call, start bool) (res *Result, started bool, err error)
}

// Outcome is where a step stands after one pass. Output, Outputs, and Errors are plain JSON values.
type Outcome struct {
	Phase     crewkubev1beta1.StepPhase     `json:"phase"`
	Output    any                           `json:"output,omitempty"`
	Outputs   []any                         `json:"outputs,omitempty"`
	Errors    []any                         `json:"errors,omitempty"`
	Case      string                        `json:"case,omitempty"`
	Items     int32                         `json:"items,omitempty"`
	Attempts  int32                         `json:"attempts,omitempty"`
	Accepted  *bool                         `json:"accepted,omitempty"`
	Revisions []string                      `json:"revisions,omitempty"`
	Runs      []crewkubev1beta1.FlowStepRun `json:"runs,omitempty"`
	Reason    string                        `json:"reason,omitempty"`
	Message   string                        `json:"message,omitempty"`
}

// Vars returns the step's variables as CEL reads them: steps.<name>.output, .outputs, .errors.
func (o *Outcome) Vars() map[string]any {
	return map[string]any{"output": o.Output, "outputs": o.Outputs, "errors": o.Errors}
}

func failed(reason, format string, args ...any) Outcome {
	return Outcome{Phase: crewkubev1beta1.StepFailed, Reason: reason, Message: fmt.Sprintf(format, args...)}
}

// When evaluates the step's condition; a step without one runs.
func When(s *crewkubev1beta1.FlowStep, vars map[string]any) (bool, error) {
	if s.When == "" {
		return true, nil
	}
	return Bool(s.When, vars)
}

// Bool evaluates a condition.
func Bool(expr string, vars map[string]any) (bool, error) {
	v, err := Eval(Env, expr, vars)
	if err != nil {
		return false, err
	}
	b, ok := v.Value().(bool)
	if !ok {
		return false, fmt.Errorf("%s: not a bool", expr)
	}
	return b, nil
}

// Value evaluates an expression into a plain JSON value.
func Value(expr string, vars map[string]any) (any, error) {
	v, err := Eval(Env, expr, vars)
	if err != nil {
		return nil, err
	}
	return Native(v)
}

// Input expands an input or output template.
func Input(raw []byte, vars map[string]any) (json.RawMessage, error) {
	v, err := Expand(raw, func(e string) (any, error) { return Value(e, vars) })
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// Step runs one pass of a call or route step, with forEach and evaluate (not approval: the engine
// decides that). It starts what may start and answers Running until every call has ended. vars holds
// flow and steps. Call keys are <step>.<item>.<attempt>, with .eval for the judge and .r<n> for retries.
func Step(ctx context.Context, c Caller, s *crewkubev1beta1.FlowStep, vars map[string]any) (Outcome, error) {
	ok, err := When(s, vars)
	if err != nil {
		return failed(ReasonInvalidExpression, "when: %v", err), nil
	}
	if !ok {
		return Outcome{Phase: crewkubev1beta1.StepSkipped}, nil
	}
	items := []any{nil}
	if s.ForEach != "" {
		v, err := Value(s.ForEach, vars)
		if err != nil {
			return failed(ReasonInvalidExpression, "forEach: %v", err), nil
		}
		list, ok := v.([]any)
		if !ok {
			return failed(ReasonInvalidExpression, "forEach: %s is not a list", s.ForEach), nil
		}
		if limit := deref(s.MaxItems, DefaultMaxItems); len(list) > limit {
			return failed(ReasonTooManyItems, "forEach yields %d items, maxItems is %d", len(list), limit), nil
		}
		items = list
	}
	parallel := deref(s.MaxParallel, DefaultMaxParallel)
	out := Outcome{Phase: crewkubev1beta1.StepSucceeded, Items: int32(len(items)), Outputs: make([]any, len(items)),
		Errors: make([]any, len(items))}
	if s.ForEach == "" {
		out.Items, out.Outputs, out.Errors = 0, nil, nil
	}
	running, waiting := 0, false
	for i, item := range items {
		uv := maps.Clone(vars)
		if s.ForEach != "" {
			uv[VarItem], uv[VarIndex] = item, i
		}
		u, err := unit(ctx, c, s, uv, fmt.Sprintf("%s.%d", s.Name, i), running < parallel)
		if err != nil {
			return Outcome{}, err
		}
		out.Revisions = append(out.Revisions, u.Revisions...)
		out.Case, out.Attempts, out.Accepted = u.Case, u.Attempts, u.Accepted
		switch u.Phase {
		case crewkubev1beta1.StepRunning:
			running++
			waiting = true
			continue
		case crewkubev1beta1.StepPending:
			waiting = true
			continue
		case crewkubev1beta1.StepFailed:
			if s.ForEach == "" || !s.ContinueOnError {
				u.Revisions = out.Revisions
				return u, nil
			}
			out.Errors[i] = u.Reason + ": " + u.Message
		default:
			if s.ForEach == "" {
				out.Output = u.Output
			} else {
				out.Outputs[i] = u.Output
			}
		}
	}
	out.Revisions = slices.DeleteFunc(out.Revisions, func(r string) bool { return r == "" })
	slices.Sort(out.Revisions)
	out.Revisions = slices.Compact(out.Revisions)
	if waiting {
		out.Phase = crewkubev1beta1.StepRunning
	}
	return out, nil
}

// unit runs one item: a call (or the routed case), then, with evaluate, the judge, again with feedback
// until accepted. Its phase is Pending when its next call may not start yet.
func unit(ctx context.Context, c Caller, s *crewkubev1beta1.FlowStep, vars map[string]any, key string,
	start bool) (Outcome, error) {
	var out Outcome
	attempts := 1
	if s.Evaluate != nil {
		attempts = deref(s.Evaluate.MaxAttempts, DefaultMaxAttempts)
	}
	timeout := DefaultTimeout
	if s.Timeout != nil {
		timeout = s.Timeout.Duration
	}
	retries := deref(s.Retries, 0)
	attempt := map[string]any{"number": 1, "output": nil, "feedback": nil}
	for n := 1; n <= attempts; n++ {
		attempt["number"] = n
		vars[VarAttempt] = maps.Clone(attempt)
		out.Attempts = int32(n)
		target := s.Call
		if s.Route != nil {
			v, err := Value(s.Route.On, vars)
			if err != nil {
				return failed(ReasonInvalidExpression, "route on: %v", err), nil
			}
			name, _ := v.(string)
			out.Case = name
			if t, ok := s.Route.Cases[name]; ok {
				target = &t
			} else if s.Route.Default != nil {
				target, out.Case = s.Route.Default, "default"
			} else {
				return failed(ReasonNoRoute, "no case for %q and no default", name), nil
			}
		}
		var raw []byte
		if s.Input != nil {
			raw = s.Input.Raw
		}
		input, err := Input(raw, vars)
		if err != nil {
			return failed(ReasonInvalidExpression, "input: %v", err), nil
		}
		res, phase, err := call(ctx, c, Call{Key: fmt.Sprintf("%s.%d", key, n), Target: *target, Input: input,
			Timeout: timeout}, retries, start)
		if err != nil || res == nil {
			out.Phase = phase
			return out, err
		}
		out.Revisions = append(out.Revisions, res.Revision)
		if res.Error != "" {
			f := failed(ReasonCallFailed, "%s", res.Error)
			f.Revisions, f.Case = out.Revisions, out.Case
			return f, nil
		}
		var output any
		if err := json.Unmarshal(res.Output, &output); err != nil && len(res.Output) > 0 {
			return failed(ReasonCallFailed, "the output is not JSON: %v", err), nil
		}
		out.Output = output
		if s.Evaluate == nil {
			out.Phase = crewkubev1beta1.StepSucceeded
			return out, nil
		}
		attempt["output"] = output
		vars[VarAttempt] = maps.Clone(attempt)
		evaluation := output
		if ev := s.Evaluate.Call; ev != nil {
			var raw []byte
			if s.Evaluate.Input != nil {
				raw = s.Evaluate.Input.Raw
			}
			input, err := Input(raw, vars)
			if err != nil {
				return failed(ReasonInvalidExpression, "evaluate input: %v", err), nil
			}
			res, phase, err := call(ctx, c, Call{Key: fmt.Sprintf("%s.%d.eval", key, n), Target: *ev, Input: input,
				Timeout: timeout}, retries, true)
			if err != nil || res == nil {
				out.Phase = phase
				return out, err
			}
			out.Revisions = append(out.Revisions, res.Revision)
			if res.Error != "" {
				return failed(ReasonCallFailed, "evaluator: %s", res.Error), nil
			}
			evaluation = nil
			_ = json.Unmarshal(res.Output, &evaluation)
		}
		vars[VarEvaluation] = evaluation
		accepted, err := Bool(s.Evaluate.Accept, vars)
		if err != nil {
			return failed(ReasonInvalidExpression, "accept: %v", err), nil
		}
		if accepted {
			out.Phase, out.Accepted = crewkubev1beta1.StepSucceeded, new(true)
			return out, nil
		}
		if s.Evaluate.Feedback != "" {
			fb, err := Value(s.Evaluate.Feedback, vars)
			if err != nil {
				return failed(ReasonInvalidExpression, "feedback: %v", err), nil
			}
			attempt["feedback"] = fb
		}
	}
	if s.Evaluate.OnExhausted == crewkubev1beta1.ExhaustedUseLast {
		out.Phase, out.Accepted = crewkubev1beta1.StepSucceeded, new(false)
		return out, nil
	}
	f := failed(ReasonNotAccepted, "not accepted after %d attempts", attempts)
	f.Attempts, f.Revisions = out.Attempts, out.Revisions
	return f, nil
}

// call makes one call with its retries, each under its own key. A nil result comes with Running, or
// Pending when it was not allowed to start.
func call(ctx context.Context, c Caller, cl Call, retries int, start bool) (*Result, crewkubev1beta1.StepPhase, error) {
	key := cl.Key
	var res *Result
	for r := 0; r <= retries; r++ {
		cl.Key = key
		if r > 0 {
			cl.Key = fmt.Sprintf("%s.r%d", key, r)
		}
		var started bool
		var err error
		res, started, err = c.Do(ctx, cl, start)
		switch {
		case err != nil:
			return nil, "", err
		case res == nil && started:
			return nil, crewkubev1beta1.StepRunning, nil
		case res == nil:
			return nil, crewkubev1beta1.StepPending, nil
		case res.Error == "":
			return res, "", nil
		}
	}
	return res, "", nil
}

func deref(p *int32, def int) int {
	if p == nil {
		return def
	}
	return int(*p)
}
