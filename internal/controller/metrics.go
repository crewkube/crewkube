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
	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/metrics"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const labelNamespace = "namespace"

// The result of each evaluation's last finished run, on the operator's metrics endpoint, for the dashboards.
var (
	evaluationMetricLabels = []string{labelNamespace, "evaluation", "agent"}

	evaluationPassed = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "crewkube_evaluation_passed",
		Help: "1 if the evaluation's last finished run passed, 0 if it failed or ended in an error.",
	}, evaluationMetricLabels)
	evaluationPassRate = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "crewkube_evaluation_pass_rate",
		Help: "Share of cases that passed in the evaluation's last finished run.",
	}, evaluationMetricLabels)
)

// Whether each Agent covered by an AgentPolicy complies with it; Agents without a policy have no series.
var policyCompliant = prometheus.NewGaugeVec(prometheus.GaugeOpts{
	Name: "crewkube_agent_policy_compliant",
	Help: "1 if the Agent complies with the AgentPolicies covering it, 0 if it violates one.",
}, []string{labelNamespace, "agent"})

func init() {
	metrics.Registry.MustRegister(evaluationPassed, evaluationPassRate, policyCompliant)
}

// observeCompliance records an Agent's policy compliance; covered false removes its series.
func observeCompliance(key types.NamespacedName, covered, compliant bool) {
	if !covered {
		policyCompliant.DeleteLabelValues(key.Namespace, key.Name)
		return
	}
	v := 0.0
	if compliant {
		v = 1
	}
	policyCompliant.WithLabelValues(key.Namespace, key.Name).Set(v)
}

// observeEvaluation records a finished run's result; a running evaluation keeps its last one.
func observeEvaluation(ev *crewkubev1alpha1.AgentEvaluation) {
	passed := 0.0
	switch ev.Status.Phase {
	case crewkubev1alpha1.EvaluationPassed:
		passed = 1
	case crewkubev1alpha1.EvaluationFailed, crewkubev1alpha1.EvaluationError:
	default:
		return
	}
	forgetEvaluation(types.NamespacedName{Namespace: ev.Namespace, Name: ev.Name}) // the target may have changed
	evaluationPassed.WithLabelValues(ev.Namespace, ev.Name, ev.Spec.Target.Agent).Set(passed)
	if m := ev.Status.Metrics; m != nil && m.PassRate != nil {
		evaluationPassRate.WithLabelValues(ev.Namespace, ev.Name, ev.Spec.Target.Agent).Set(*m.PassRate)
	}
}

func forgetEvaluation(key types.NamespacedName) {
	labels := prometheus.Labels{labelNamespace: key.Namespace, "evaluation": key.Name}
	evaluationPassed.DeletePartialMatch(labels)
	evaluationPassRate.DeletePartialMatch(labels)
}
