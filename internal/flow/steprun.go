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
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

// StepConfig is one step of a Flow run on another engine (0005 §2.4): the gate image in step mode runs
// it as the built-in engine would, with the same expressions, keys, and checks.
type StepConfig struct {
	Step crewkubev1beta1.FlowStep `json:"step"`
	// Run is the run's UID, the prefix of every idempotency key.
	Run   string          `json:"run"`
	Input json.RawMessage `json:"input"`
	// Needs are the earlier steps whose outcomes the step reads, as files or values given to it.
	Needs   []string         `json:"needs,omitempty"`
	Targets []TargetEndpoint `json:"targets"`
	// MaxCalls bounds the step's calls (the run's limit less nothing: each step container counts its own).
	MaxCalls int `json:"maxCalls"`
}

// TargetEndpoint is a target and how to call it; the token is read from TokenFile for each call.
type TargetEndpoint struct {
	Target    crewkubev1beta1.StepTarget `json:"target"`
	Endpoint  Endpoint                   `json:"endpoint"`
	TokenFile string                     `json:"tokenFile"`
}

// Targets lists every target a step may call.
func Targets(s *crewkubev1beta1.FlowStep) []crewkubev1beta1.StepTarget {
	var ts []crewkubev1beta1.StepTarget
	if s.Call != nil {
		ts = append(ts, *s.Call)
	}
	if s.Route != nil {
		for _, k := range slices.Sorted(maps.Keys(s.Route.Cases)) {
			ts = append(ts, s.Route.Cases[k])
		}
		if s.Route.Default != nil {
			ts = append(ts, *s.Route.Default)
		}
	}
	if s.Evaluate != nil && s.Evaluate.Call != nil {
		ts = append(ts, *s.Evaluate.Call)
	}
	return ts
}

// Vars builds the variables of a step from the run's input and the earlier steps' outcomes.
func Vars(input json.RawMessage, outcomes map[string]Outcome) map[string]any {
	var in any = map[string]any{}
	if len(input) > 0 {
		_ = json.Unmarshal(input, &in)
	}
	steps := map[string]any{}
	for name, o := range outcomes {
		steps[name] = o.Vars()
	}
	return map[string]any{VarFlow: map[string]any{"input": in}, VarSteps: steps}
}

// RunStep runs one step to its end: it replays flow.Step every poll while its calls run in the
// background, as many at a time as the step allows.
func RunStep(ctx context.Context, hc *http.Client, cfg *StepConfig, vars map[string]any, poll time.Duration) (Outcome, error) {
	c := &stepCaller{cfg: cfg, hc: hc, calls: map[string]*stepCall{}}
	for {
		o, err := Step(ctx, c, &cfg.Step, vars)
		if err != nil || o.Phase != crewkubev1beta1.StepRunning {
			c.mu.Lock()
			o.Runs = slices.Clone(c.runs)
			c.mu.Unlock()
			return o, err
		}
		if c.tooMany() {
			return failed("TooManyCalls", "a step makes at most %d calls", cfg.MaxCalls), nil
		}
		select {
		case <-ctx.Done():
			return Outcome{}, ctx.Err()
		case <-time.After(poll):
		}
	}
}

type stepCall struct {
	done chan struct{}
	res  *Result
}

// stepCaller starts each call once, in the background, and answers its result once it has one.
type stepCaller struct {
	cfg   *StepConfig
	hc    *http.Client
	mu    sync.Mutex
	calls map[string]*stepCall
	over  bool
	runs  []crewkubev1beta1.FlowStepRun // the agent runs started, in order
}

func (c *stepCaller) tooMany() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.over
}

func (c *stepCaller) Do(ctx context.Context, call Call, start bool) (*Result, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if sc, ok := c.calls[call.Key]; ok {
		select {
		case <-sc.done:
			return sc.res, true, nil
		default:
			return nil, true, nil
		}
	}
	if !start {
		return nil, false, nil
	}
	if len(c.calls) >= c.cfg.MaxCalls {
		c.over = true
		return nil, false, nil
	}
	te, err := c.endpoint(call.Target)
	if err != nil {
		return nil, false, err
	}
	sc := &stepCall{done: make(chan struct{})}
	c.calls[call.Key] = sc
	go func() {
		defer close(sc.done)
		sc.res = c.run(ctx, te, call)
	}()
	return nil, true, nil
}

func (c *stepCaller) endpoint(t crewkubev1beta1.StepTarget) (TargetEndpoint, error) {
	for _, te := range c.cfg.Targets {
		if reflect.DeepEqual(te.Target, t) {
			return te, nil
		}
	}
	return TargetEndpoint{}, fmt.Errorf("no endpoint for target %+v", t)
}

// run makes one call to its end: a service synchronously, an agent as an async run it follows. Calls
// that find nobody answering are tried again until the call's timeout, with the same key.
func (c *stepCaller) run(ctx context.Context, te TargetEndpoint, call Call) *Result {
	key := c.cfg.Run + "/" + call.Key
	deadline := time.Now().Add(call.Timeout)
	ep := func() Endpoint {
		ep := te.Endpoint
		if b, err := os.ReadFile(te.TokenFile); err == nil {
			ep.Token = strings.TrimSpace(string(b))
		}
		return ep
	}
	if call.Target.Service != "" {
		return CallService(ctx, c.hc, ep(), call, key)
	}
	id := ""
	for time.Now().Before(deadline) {
		if id == "" {
			var res *Result
			var err error
			if id, res, err = StartAgent(ctx, c.hc, ep(), call, key); err == nil && res != nil {
				return res
			}
			if id != "" {
				c.mu.Lock()
				c.runs = append(c.runs, RunOf(call.Target, id))
				c.mu.Unlock()
			}
		} else if res, err := ReadAgentRun(ctx, c.hc, ep(), id); err == nil && res != nil {
			return res
		}
		select {
		case <-ctx.Done():
			return &Result{Error: "Canceled: " + ctx.Err().Error()}
		case <-time.After(time.Second):
		}
	}
	if id != "" {
		CancelAgentRun(ctx, c.hc, ep(), id)
	}
	return TimedOut(call)
}
