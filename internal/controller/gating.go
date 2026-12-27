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
	"context"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const (
	reasonEvaluationPending = "EvaluationPending"
	reasonEvaluationFailed  = "EvaluationFailed"
)

// holdRollout applies the policies, then the evaluation gate: true when the current spec is not rolled
// out, and Ready says why.
func (r *AgentReconciler) holdRollout(ctx context.Context, a *crewkubev1alpha1.Agent, e *effective,
	status *crewkubev1alpha1.AgentStatus, set func(t string, ok bool, reason, msg string)) (bool, error) {
	suspend, done := r.applyPolicies(ctx, a, e, status, set)
	if done {
		return true, nil
	}
	e.policy.file.Suspended = suspend
	return r.gateRollout(ctx, a, e, status, set)
}

// gatingPolicies names the policies that require evaluations before a rollout.
func gatingPolicies(policies []crewkubev1alpha1.AgentPolicy) []string {
	var out []string
	for _, p := range policies {
		if p.Spec.Evaluations != nil && p.Spec.Evaluations.Required {
			out = append(out, p.Name)
		}
	}
	return out
}

// gateRollout holds back a new configuration of an Agent an AgentPolicy gates until every evaluation of
// it with rerun OnRevision passed on that configuration (0004 §4, D11). Meanwhile the previous
// configuration keeps serving and status.pendingDigest tells the evaluations what to run on. It answers
// whether the rollout is held; then Ready says why.
func (r *AgentReconciler) gateRollout(ctx context.Context, a *crewkubev1alpha1.Agent, e *effective,
	status *crewkubev1alpha1.AgentStatus, set func(t string, ok bool, reason, msg string)) (bool, error) {
	status.PendingDigest = ""
	// A candidate has its target's labels: gating it would wait for its own evaluation.
	if len(e.policy.gatedBy) == 0 || a.Labels[labelEvaluation] != "" || e.digest == a.Status.ConfigDigest {
		return false, nil
	}
	var list crewkubev1alpha1.AgentEvaluationList
	if err := r.List(ctx, &list, client.InNamespace(a.Namespace)); err != nil {
		return false, err
	}
	reason, why := evaluationGate(list.Items, a.Name, e.digest)
	if reason == "" {
		return false, nil
	}
	status.PendingDigest = e.digest
	why = "the current spec waits for its evaluations (AgentPolicy " + strings.Join(e.policy.gatedBy, ", ") + "): " + why
	ready, readyReason, msg := r.workloadReady(ctx, a)
	set(condWorkloadReady, ready, readyReason, msg)
	if ready && a.Status.ConfigDigest != "" {
		set(condReady, true, reason, "serving the last configuration; "+why)
	} else {
		set(condReady, false, reason, why)
	}
	return true, nil
}

// evaluationGate checks the agent's evaluations on a configuration: no reason when all passed,
// EvaluationFailed when one did not, else EvaluationPending.
func evaluationGate(evaluations []crewkubev1alpha1.AgentEvaluation, agent, digest string) (reason, why string) {
	var pending, failed []string
	for _, ev := range evaluations {
		if ev.Spec.Target.Agent != agent || ev.Spec.Rerun == crewkubev1alpha1.RerunManual {
			continue
		}
		switch {
		case ev.Status.ConfigDigest != digest || ev.Status.Phase == crewkubev1alpha1.EvaluationRunning || ev.Status.Phase == "":
			pending = append(pending, ev.Name)
		case ev.Status.Phase != crewkubev1alpha1.EvaluationPassed:
			failed = append(failed, ev.Name)
		}
	}
	switch {
	case len(failed) > 0:
		return reasonEvaluationFailed, "AgentEvaluation " + strings.Join(failed, ", ") + " did not pass"
	case len(pending) > 0:
		return reasonEvaluationPending, "AgentEvaluation " + strings.Join(pending, ", ") + " has not finished"
	}
	for _, ev := range evaluations {
		if ev.Spec.Target.Agent == agent && ev.Spec.Rerun != crewkubev1alpha1.RerunManual {
			return "", ""
		}
	}
	return reasonEvaluationPending, "no AgentEvaluation with rerun OnRevision targets the Agent"
}
