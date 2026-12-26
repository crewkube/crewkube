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

package controller

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"k8s.io/apimachinery/pkg/types"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

func TestObserveEvaluation(t *testing.T) {
	ev := &crewkubev1alpha1.AgentEvaluation{Spec: crewkubev1alpha1.AgentEvaluationSpec{
		Target: crewkubev1alpha1.TriggerTarget{Agent: "triage"}}}
	ev.Namespace, ev.Name = "metrics-test", "quality"
	ev.Status.Phase = crewkubev1alpha1.EvaluationPassed
	ev.Status.Metrics = &crewkubev1alpha1.EvaluationMetrics{PassRate: new(1.0)}
	observeEvaluation(ev)

	// A new run keeps the last result; a failed one replaces it, also under a new target.
	ev.Status.Phase, ev.Spec.Target.Agent = crewkubev1alpha1.EvaluationRunning, "triage-v2"
	observeEvaluation(ev)
	if got := testutil.ToFloat64(evaluationPassed.WithLabelValues("metrics-test", "quality", "triage")); got != 1 {
		t.Errorf("running: passed %v", got)
	}
	ev.Status.Phase, ev.Status.Metrics.PassRate = crewkubev1alpha1.EvaluationFailed, new(0.5)
	observeEvaluation(ev)
	if n := testutil.CollectAndCount(evaluationPassed); n != 1 {
		t.Errorf("%d series, want one", n)
	}
	if got := testutil.ToFloat64(evaluationPassRate.WithLabelValues("metrics-test", "quality", "triage-v2")); got != 0.5 {
		t.Errorf("pass rate %v", got)
	}

	forgetEvaluation(types.NamespacedName{Namespace: "metrics-test", Name: "quality"})
	if n := testutil.CollectAndCount(evaluationPassRate); n != 0 {
		t.Errorf("%d series after delete", n)
	}
}

func TestObserveCompliance(t *testing.T) {
	key := types.NamespacedName{Namespace: "metrics-test", Name: "triage"}
	observeCompliance(key, true, false)
	if got := testutil.ToFloat64(policyCompliant.WithLabelValues(key.Namespace, key.Name)); got != 0 {
		t.Errorf("violating: %v", got)
	}
	observeCompliance(key, true, true)
	if got := testutil.ToFloat64(policyCompliant.WithLabelValues(key.Namespace, key.Name)); got != 1 {
		t.Errorf("compliant: %v", got)
	}
	observeCompliance(key, false, false)
	if n := testutil.CollectAndCount(policyCompliant); n != 0 {
		t.Errorf("%d series without a policy", n)
	}
}
