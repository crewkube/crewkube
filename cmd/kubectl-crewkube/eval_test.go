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
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

func TestParseEval(t *testing.T) {
	o, err := parse(strings.Fields("eval run quality --wait -n shop"), io.Discard)
	if err != nil || o.command != commandEval || o.evaluation != "quality" || !o.wait || o.timeout != 35*time.Minute {
		t.Errorf("%+v %v", o, err)
	}
	if o, _ := parse(strings.Fields("eval run quality --timeout 5m"), io.Discard); o.timeout != 5*time.Minute || o.wait {
		t.Errorf("%+v", o)
	}
	if o, _ := parse(strings.Fields("catalog"), io.Discard); o.timeout != 2*time.Minute {
		t.Errorf("%+v", o)
	}
	for _, bad := range []string{"eval quality", "eval run", "eval start quality"} {
		if _, err := parse(strings.Fields(bad), io.Discard); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestEvalResult(t *testing.T) {
	requested := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	ev := func(phase crewkubev1alpha1.EvaluationPhase, start time.Time, reason string) *crewkubev1alpha1.AgentEvaluation {
		e := &crewkubev1alpha1.AgentEvaluation{Name: "quality"}
		e.Status = crewkubev1alpha1.AgentEvaluationStatus{Phase: phase, Revision: 3, StartTime: &metav1.Time{Time: start},
			Conditions: []metav1.Condition{{Type: "Passed", Reason: reason, Message: "m"}},
			Failed: []crewkubev1alpha1.EvaluationFailure{
				{Case: "refund", Reason: "decision: expected billing, got incident"}}}
		return e
	}
	before, after := requested.Add(-time.Minute), requested.Add(time.Second)
	for _, tt := range []struct {
		ev   *crewkubev1alpha1.AgentEvaluation
		code int
		done bool
	}{
		{ev(crewkubev1alpha1.EvaluationPassed, before, "ThresholdsMet"), 0, false}, // an earlier run
		{ev(crewkubev1alpha1.EvaluationRunning, after, "Running"), 0, false},
		{ev(crewkubev1alpha1.EvaluationPassed, after, "ThresholdsMet"), exitPassed, true},
		{ev(crewkubev1alpha1.EvaluationFailed, after, "ThresholdNotMet"), exitFailed, true},
		{ev(crewkubev1alpha1.EvaluationError, after, "EvaluationError"), exitError, true},
		{ev(crewkubev1alpha1.EvaluationError, before, "InvalidCase"), exitError, true}, // cannot start at all
	} {
		var out bytes.Buffer
		code, done := evalResult(tt.ev, requested, &out)
		if code != tt.code || done != tt.done {
			t.Errorf("%s %s: %d %v", tt.ev.Status.Phase, tt.ev.Status.StartTime, code, done)
		}
		if done && !strings.Contains(out.String(), "case refund: decision") {
			t.Errorf("prints the failed cases: %s", out.String())
		}
	}
}
