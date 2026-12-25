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
	"fmt"
	"slices"

	"github.com/google/cel-go/cel"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// Variables of Flow expressions (0001 §3, Expressions). All are dynamic: their shapes are the steps'
// outputs.
const (
	VarFlow       = "flow"
	VarSteps      = "steps"
	VarItem       = "item"
	VarIndex      = "index"
	VarAttempt    = "attempt"
	VarEvaluation = "evaluation"
)

// Env is the CEL environment of every Flow expression.
var Env, _ = cel.NewEnv(
	cel.Variable(VarFlow, cel.DynType), cel.Variable(VarSteps, cel.DynType), cel.Variable(VarItem, cel.DynType),
	cel.Variable(VarIndex, cel.IntType), cel.Variable(VarAttempt, cel.DynType), cel.Variable(VarEvaluation, cel.DynType),
)

// Check finds what makes a Flow invalid before any run: duplicate or unknown step names, a cycle, and
// expressions that do not compile. Targets are the operator's to check.
func Check(spec *crewkubev1alpha1.FlowSpec) error {
	names := map[string]bool{}
	for _, s := range spec.Steps {
		if names[s.Name] {
			return fmt.Errorf("step %s: the name is used twice", s.Name)
		}
		names[s.Name] = true
	}
	for i := range spec.Steps {
		s := &spec.Steps[i]
		for _, d := range s.DependsOn {
			if !names[d] || d == s.Name {
				return fmt.Errorf("step %s: dependsOn names no other step: %s", s.Name, d)
			}
		}
		if err := checkStep(s); err != nil {
			return fmt.Errorf("step %s: %w", s.Name, err)
		}
	}
	if _, err := Order(spec.Steps); err != nil {
		return err
	}
	if spec.Output != nil {
		if err := compileInput(spec.Output.Raw); err != nil {
			return fmt.Errorf("output: %w", err)
		}
	}
	return nil
}

func checkStep(s *crewkubev1alpha1.FlowStep) error {
	exprs := []string{s.When, s.ForEach}
	if s.Route != nil {
		exprs = append(exprs, s.Route.On)
	}
	if s.Evaluate != nil {
		exprs = append(exprs, s.Evaluate.Accept, s.Evaluate.Feedback)
		if s.Evaluate.Input != nil {
			if err := compileInput(s.Evaluate.Input.Raw); err != nil {
				return fmt.Errorf("evaluate input: %w", err)
			}
		}
	}
	for _, e := range exprs {
		if e == "" {
			continue
		}
		if _, iss := Env.Compile(e); iss.Err() != nil {
			return fmt.Errorf("%s: %w", e, iss.Err())
		}
	}
	if s.Input != nil {
		if err := compileInput(s.Input.Raw); err != nil {
			return fmt.Errorf("input: %w", err)
		}
	}
	return nil
}

func compileInput(raw []byte) error {
	_, err := Expand(raw, func(e string) (any, error) {
		_, iss := Env.Compile(e)
		return nil, iss.Err()
	})
	return err
}

// Order lists the step indexes so that every step comes after the steps it depends on, keeping the
// written order where it can. A cycle is an error.
func Order(steps []crewkubev1alpha1.FlowStep) ([]int, error) {
	done := map[string]bool{}
	order := make([]int, 0, len(steps))
	for len(order) < len(steps) {
		progress := false
		for i, s := range steps {
			if done[s.Name] || slices.ContainsFunc(s.DependsOn, func(d string) bool { return !done[d] }) {
				continue
			}
			done[s.Name], progress = true, true
			order = append(order, i)
		}
		if !progress {
			return nil, fmt.Errorf("the steps' dependsOn form a cycle")
		}
	}
	return order, nil
}
