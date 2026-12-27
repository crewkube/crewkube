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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

func TestEvaluationGate(t *testing.T) {
	ev := func(name string, rerun crewkubev1alpha1.EvaluationRerun, digest string, phase crewkubev1alpha1.EvaluationPhase) crewkubev1alpha1.AgentEvaluation {
		return crewkubev1alpha1.AgentEvaluation{Name: name, Spec: crewkubev1alpha1.AgentEvaluationSpec{
			Target: crewkubev1alpha1.TriggerTarget{Agent: "a"}, Rerun: rerun},
			Status: crewkubev1alpha1.AgentEvaluationStatus{ConfigDigest: digest, Phase: phase}}
	}
	other := ev("other", "", "d", crewkubev1alpha1.EvaluationFailed)
	other.Spec.Target.Agent = "b"
	for _, c := range []struct {
		name   string
		list   []crewkubev1alpha1.AgentEvaluation
		reason string
	}{
		{"none", []crewkubev1alpha1.AgentEvaluation{other}, reasonEvaluationPending},
		{"only manual", []crewkubev1alpha1.AgentEvaluation{ev("m", crewkubev1alpha1.RerunManual, "d", crewkubev1alpha1.EvaluationPassed)}, reasonEvaluationPending},
		{"passed", []crewkubev1alpha1.AgentEvaluation{ev("q", "", "d", crewkubev1alpha1.EvaluationPassed),
			ev("m", crewkubev1alpha1.RerunManual, "d", crewkubev1alpha1.EvaluationFailed), other}, ""},
		{"passed on another configuration", []crewkubev1alpha1.AgentEvaluation{ev("q", "", "old", crewkubev1alpha1.EvaluationPassed)}, reasonEvaluationPending},
		{"running", []crewkubev1alpha1.AgentEvaluation{ev("q", "", "d", crewkubev1alpha1.EvaluationRunning)}, reasonEvaluationPending},
		{"failed", []crewkubev1alpha1.AgentEvaluation{ev("q", "", "d", crewkubev1alpha1.EvaluationPassed),
			ev("r", "", "d", crewkubev1alpha1.EvaluationError)}, reasonEvaluationFailed},
	} {
		if reason, why := evaluationGate(c.list, "a", "d"); reason != c.reason {
			t.Errorf("%s: %q (%s), want %q", c.name, reason, why, c.reason)
		}
	}
}

var _ = Describe("Evaluation gating", func() {
	It("holds each new configuration until its evaluation passed on it; the previous one keeps serving", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, &crewkubev1alpha1.AgentPolicy{Namespace: ns, Name: "gate", Spec: crewkubev1alpha1.AgentPolicySpec{
			AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"team": "support"}},
			Evaluations:   &crewkubev1alpha1.EvaluationsRule{Required: true}}})).To(Succeed())
		Expect(k8sClient.Create(ctx, &crewkubev1alpha1.AgentEvaluation{Namespace: ns, Name: "quality", Spec: crewkubev1alpha1.AgentEvaluationSpec{
			Target: crewkubev1alpha1.TriggerTarget{Agent: "helper"},
			Cases:  []crewkubev1alpha1.EvaluationCase{{Name: "one", Input: apiextensionsv1.JSON{Raw: []byte(`{"prompt":"hi"}`)}}}}})).To(Succeed())
		a := agent(ns)
		a.Labels = map[string]string{"team": "support"}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())

		agentStatus := func() crewkubev1alpha1.AgentStatus {
			var got crewkubev1alpha1.Agent
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(a), &got)
			return got.Status
		}
		evaluation := func() crewkubev1alpha1.AgentEvaluationStatus {
			var ev crewkubev1alpha1.AgentEvaluation
			_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "quality"}, &ev)
			return ev.Status
		}
		pass := func() {
			var jobs batchv1.JobList
			Expect(k8sClient.List(ctx, &jobs, client.InNamespace(ns), client.MatchingLabels{labelEvaluationJob: "quality"})).To(Succeed())
			var job *batchv1.Job
			for i := range jobs.Items {
				if jobs.Items[i].Name == evaluation().Job {
					job = &jobs.Items[i]
				}
			}
			Expect(job).NotTo(BeNil())
			pod := &corev1.Pod{Namespace: ns, Name: job.Name + "-x", Labels: map[string]string{labelCronJobName: job.Name},
				Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: containerEvaluate, Image: "gate:test"}}}}
			Expect(k8sClient.Create(ctx, pod)).To(Succeed())
			pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: containerEvaluate, State: corev1.ContainerState{
				Terminated: &corev1.ContainerStateTerminated{Message: `{"total":1,"passed":1,"answered":1,"valid":1,"p95Ms":20}`}}}}
			Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
			now := metav1.Now()
			job.Status = batchv1.JobStatus{StartTime: &now, CompletionTime: &now, Succeeded: 1, Conditions: []batchv1.JobCondition{
				{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue}, {Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}}
			Expect(k8sClient.Status().Update(ctx, job)).To(Succeed())
		}

		By("holding the first configuration: nothing serves yet")
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionFalse, reasonEvaluationPending))
		first := agentStatus().PendingDigest
		Expect(first).NotTo(BeEmpty())
		Expect(deploymentOf(ns)()).To(BeNil())
		Eventually(func() string { return evaluation().ConfigDigest }).Should(Equal(first), "the evaluation runs on the waiting configuration")
		Expect(evaluation().Revision).To(BeZero())
		Eventually(func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "quality-candidate"}, &corev1.ServiceAccount{})
		}).Should(Succeed(), "the candidate has the target's labels but is not held")

		By("rolling it out once the evaluation passed")
		pass()
		Eventually(func() string { return agentStatus().ConfigDigest }).Should(Equal(first))
		Expect(agentStatus().PendingDigest).To(BeEmpty())
		Expect(deploymentOf(ns)()).NotTo(BeNil())
		Consistently(func() int { return len(evaluationJobs(ns)) }, "2s").Should(Equal(1), "no second run on the same configuration")

		By("holding a change while the previous configuration serves")
		updateAgent(a, func(a *crewkubev1alpha1.Agent) { a.Spec.Instructions += " Be brief." })
		Eventually(func() string { return agentStatus().PendingDigest }).ShouldNot(BeEmpty())
		Expect(agentStatus().ConfigDigest).To(Equal(first))
		Expect(configMapRef(deploymentOf(ns)())).To(HaveSuffix(first))
		Eventually(func() string { return evaluation().ConfigDigest }).Should(Equal(agentStatus().PendingDigest))
	})
})

func evaluationJobs(ns string) []batchv1.Job {
	var jobs batchv1.JobList
	Expect(k8sClient.List(ctx, &jobs, client.InNamespace(ns), client.MatchingLabels{labelEvaluationJob: "quality"})).To(Succeed())
	return jobs.Items
}

// A configuration evaluated before comes back: its run key repeats, its Job must not.
func TestEvaluationJobName(t *testing.T) {
	ev := &crewkubev1alpha1.AgentEvaluation{Name: "q"}
	first := evaluationJob(ev, "1/a/", "", "gate").Name
	again := evaluationJob(ev, "1/a/", "q-b", "gate").Name
	if first == again {
		t.Error("a returning run key reuses Job", first)
	}
	if evaluationJob(ev, "1/a/", "q-b", "gate").Name != again {
		t.Error("a repeated reconcile names another Job")
	}
}
