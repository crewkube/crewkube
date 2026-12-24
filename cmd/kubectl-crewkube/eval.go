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

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const commandEval = "eval"

// Exit codes of eval run --wait, for CI and Argo CD hooks (proposal 0004 §2.7).
const (
	exitPassed = 0
	exitFailed = 1
	exitError  = 2
)

var evaluations = crewkubev1alpha1.GroupVersion.WithResource("agentevaluations")

// evalRun requests a new run with the annotation crewkube.com/run-requested and, with --wait, follows it.
func evalRun(ctx context.Context, o *options, stdout io.Writer) (int, error) {
	cfg, _, err := connect(o)
	if err != nil {
		return exitError, err
	}
	client, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return exitError, err
	}
	res := client.Resource(evaluations).Namespace(o.namespace)
	requested := time.Now().UTC().Truncate(time.Second)
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{
		"crewkube.com/run-requested": requested.Format(time.RFC3339Nano)}}})
	if _, err := res.Patch(ctx, o.evaluation, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		return exitError, fmt.Errorf("AgentEvaluation %s: %w", o.evaluation, err)
	}
	if !o.wait {
		_, _ = fmt.Fprintf(stdout, "agentevaluation/%s: run requested\n", o.evaluation)
		return exitPassed, nil
	}
	for {
		u, err := res.Get(ctx, o.evaluation, metav1.GetOptions{})
		if err != nil {
			return exitError, err
		}
		var ev crewkubev1alpha1.AgentEvaluation
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &ev); err != nil {
			return exitError, err
		}
		if code, done := evalResult(&ev, requested, stdout); done {
			return code, nil
		}
		select {
		case <-ctx.Done():
			return exitError, fmt.Errorf("AgentEvaluation %s has no result yet: %w", o.evaluation, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

// evalResult prints a run that started at or after requested, or one the evaluation could not start, and
// answers its exit code.
func evalResult(ev *crewkubev1alpha1.AgentEvaluation, requested time.Time, stdout io.Writer) (int, bool) {
	s := ev.Status
	var reason, msg string
	for _, c := range s.Conditions {
		if c.Type == "Passed" {
			reason, msg = c.Reason, c.Message
		}
	}
	fresh := s.StartTime != nil && !s.StartTime.Time.Before(requested)
	// An evaluation that cannot start (missing target, invalid case) ends Error without a new run.
	refused := s.Phase == crewkubev1alpha1.EvaluationError && reason != "EvaluationError" &&
		s.ObservedGeneration == ev.Generation
	ended := fresh && s.Phase != crewkubev1alpha1.EvaluationRunning && s.Phase != ""
	if !ended && !refused {
		return 0, false
	}
	_, _ = fmt.Fprintf(stdout, "agentevaluation/%s revision %d: %s (%s: %s)\n", ev.Name, s.Revision, s.Phase, reason, msg)
	for _, f := range s.Failed {
		_, _ = fmt.Fprintf(stdout, "  case %s: %s\n", f.Case, f.Reason)
	}
	switch s.Phase {
	case crewkubev1alpha1.EvaluationPassed:
		return exitPassed, true
	case crewkubev1alpha1.EvaluationFailed:
		return exitFailed, true
	}
	return exitError, true
}
