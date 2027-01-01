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
	"encoding/json"
	"slices"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
)

func TestThresholds(t *testing.T) {
	m := &crewkubev1beta1.EvaluationMetrics{PassRate: new(0.5), SchemaCompliance: new(1.0),
		P95Latency: &metav1.Duration{Duration: 3 * time.Second}, Tokens: 900, Cost: "0.25"}
	if got := thresholdsMissed(nil, m); len(got) != 1 || got[0] != "passRate 0.5 < 1" {
		t.Errorf("no thresholds: every case must pass: %v", got)
	}
	th := &crewkubev1beta1.EvaluationThresholds{PassRate: new(0.5), Accuracy: new(0.9), SchemaCompliance: new(0.99),
		P95Latency: &metav1.Duration{Duration: 2 * time.Second}, MaxTokens: new(int64(800)), MaxCost: "0.2"}
	got := thresholdsMissed(th, m)
	// Accuracy is not measured without decisions, so it holds.
	if want := []string{"p95Latency 3s > 2s", "tokens 900 > 800", "cost 0.25 > 0.2"}; !slices.Equal(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestRecord(t *testing.T) {
	ev := &crewkubev1beta1.AgentEvaluation{Spec: crewkubev1beta1.AgentEvaluationSpec{
		Thresholds: &crewkubev1beta1.EvaluationThresholds{PassRate: new(0.9)}}}
	var s crewkubev1beta1.AgentEvaluationStatus
	record(&s, ev, gate.EvaluationResult{Total: 3, Passed: 2, Answered: 3, SchemaValid: 3, Decisions: 2, Correct: 1,
		Confusion: map[string]map[string]int{"incident": {"incident": 1}, "billing": {"incident": 1}}, P95Millis: 4200, Tokens: 2310, Cost: 1_500_000,
		Failed: []gate.EvaluationFailure{{Case: "refund", Reason: "decision: expected billing, got incident"}}})
	c := meta.FindStatusCondition(s.Conditions, condPassed)
	if s.Phase != crewkubev1beta1.EvaluationFailed || c.Reason != reasonThresholdNotMet || c.Message != "passRate 0.667 < 0.9" {
		t.Errorf("%s %+v", s.Phase, c)
	}
	if *s.Metrics.Accuracy != 0.5 || s.Metrics.P95Latency.Duration != 4200*time.Millisecond || s.Confusion["billing"]["incident"] != 1 ||
		s.Cases.Failed != 1 || s.Failed[0].Case != "refund" || s.Metrics.Cost != "1.5" {
		t.Errorf("%+v %+v", s.Metrics, s)
	}
	record(&s, ev, gate.EvaluationResult{Error: "the candidate was not ready within 5m0s"})
	if c := meta.FindStatusCondition(s.Conditions, condPassed); s.Phase != crewkubev1beta1.EvaluationError || c.Reason != reasonEvaluationError {
		t.Errorf("%s %+v", s.Phase, c)
	}
}

func TestRunKey(t *testing.T) {
	ev := &crewkubev1beta1.AgentEvaluation{}
	ev.Generation = 2
	a := &crewkubev1beta1.Agent{Status: crewkubev1beta1.AgentStatus{Revision: 7, ConfigDigest: "abc"}}
	if got := runKey(ev, a); got != "2/abc/" {
		t.Error(got)
	}
	a.Status.PendingDigest = "def"
	if got := runKey(ev, a); got != "2/def/" {
		t.Error("a configuration waiting for its evaluations:", got)
	}
	ev.Spec.Rerun, ev.Annotations = crewkubev1beta1.RerunManual, map[string]string{annotationRunRequested: "now"}
	if got := runKey(ev, a); got != "2//now" {
		t.Error(got)
	}
}

var _ = Describe("AgentEvaluations", func() {
	statusOf := func(ns string) func() crewkubev1beta1.AgentEvaluationStatus {
		return func() crewkubev1beta1.AgentEvaluationStatus {
			var ev crewkubev1beta1.AgentEvaluation
			_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "quality"}, &ev)
			return ev.Status
		}
	}
	passed := func(ns string) func() string {
		return func() string {
			c := meta.FindStatusCondition(statusOf(ns)().Conditions, condPassed)
			if c == nil {
				return ""
			}
			return string(c.Status) + "/" + c.Reason
		}
	}
	jobsOf := func(ns string) func() []batchv1.Job {
		return func() []batchv1.Job {
			var jobs batchv1.JobList
			Expect(k8sClient.List(ctx, &jobs, client.InNamespace(ns), client.MatchingLabels{labelEvaluationJob: "quality"})).To(Succeed())
			return jobs.Items
		}
	}

	It("runs a candidate with mocked tools in a Job, records the result, and reruns on a new revision", func() {
		ns := newNamespace()
		ev := &crewkubev1beta1.AgentEvaluation{Namespace: ns, Name: "quality", Spec: crewkubev1beta1.AgentEvaluationSpec{
			Target: crewkubev1beta1.TriggerTarget{Agent: "helper"},
			Tools:  []crewkubev1beta1.ToolMock{{Name: "lookup", Output: apiextensionsv1.JSON{Raw: []byte(`{"plan": "gold"}`)}}},
			Cases: []crewkubev1beta1.EvaluationCase{{Name: "one", Input: apiextensionsv1.JSON{Raw: []byte(`{"prompt":"hi"}`)},
				Expect: crewkubev1beta1.EvaluationExpect{CEL: "run.toolCalls.size() == 1"}}}}}
		Expect(k8sClient.Create(ctx, ev)).To(Succeed())
		Eventually(passed(ns)).Should(Equal("False/" + reasonNoTarget))

		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Labels = map[string]string{"team": "support"}
		a.Spec.Tools = []crewkubev1beta1.Tool{{Name: "lookup", Description: "Look up a customer", Target: crewkubev1beta1.ToolTarget{
			Service: &crewkubev1beta1.ServiceTarget{ServiceRef: crewkubev1beta1.ServiceRef{Name: "crm", Port: intstr.FromInt32(80)}, Path: "/lookup",
				InputSchema: apiextensionsv1.JSON{Raw: []byte(`{"type":"object","properties":{"id":{"type":"string"}}}`)}}}}}
		Expect(k8sClient.Create(ctx, &corev1.Service{Namespace: ns, Name: "crm", Spec: corev1.ServiceSpec{
			Selector: map[string]string{"app": "crm"}, Ports: []corev1.ServicePort{{Port: 80}}}})).To(Succeed())
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(passed(ns), "10s").Should(Equal("Unknown/Running"))

		var candidate crewkubev1beta1.Agent
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "quality-candidate"}, &candidate)).To(Succeed())
		Expect(candidate.Labels).To(HaveKeyWithValue("team", "support"))
		Expect(candidate.Labels).To(HaveKeyWithValue(labelEvaluation, "quality"))
		Expect(candidate.Spec.Callers).To(Equal([]crewkubev1beta1.Caller{{ServiceAccount: "quality-eval", AssertsUser: true}}))
		tool := candidate.Spec.Tools[0].Target.Service
		Expect(tool.ServiceRef).To(Equal(crewkubev1beta1.ServiceRef{Name: "quality-eval", Port: intstr.FromInt32(80)}))
		Expect(tool.Path).To(Equal("/tools/lookup"))
		Expect(string(tool.InputSchema.Raw)).To(ContainSubstring(`"id"`), "the model sees the tool's own schema")
		Expect(*candidate.Spec.Workload.Replicas).To(Equal(int32(1)))

		var svc corev1.Service
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "quality-eval"}, &svc)).To(Succeed())
		Expect(svc.Spec.Selector).To(Equal(map[string]string{labelEvaluationJob: "quality"}))
		var cm corev1.ConfigMap
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "quality-eval"}, &cm)).To(Succeed())
		var file gate.EvaluationFile
		Expect(json.Unmarshal([]byte(cm.Data[evaluationFile]), &file)).To(Succeed())
		Expect(file.URL).To(Equal("http://quality-candidate." + ns + ".svc/v1/interfaces/ask/v1"))
		Expect(string(file.Mocks["lookup"])).To(Equal(`{"plan":"gold"}`))
		Expect(file.Cases[0].Expect.CEL).To(Equal("run.toolCalls.size() == 1"))

		Eventually(jobsOf(ns)).Should(HaveLen(1))
		job := jobsOf(ns)()[0]
		Expect(job.Spec.Template.Spec.ServiceAccountName).To(Equal("quality-eval"))
		Expect(*job.Spec.BackoffLimit).To(BeZero())
		first := statusOf(ns)()
		Expect(first.Phase).To(Equal(crewkubev1beta1.EvaluationRunning))
		Expect(first.Job).To(Equal(job.Name))
		Expect(first.Revision).NotTo(BeZero())

		// Play the Job controller and the kubelet: the Pod ends with the counts as its termination message.
		pod := &corev1.Pod{Namespace: ns, Name: job.Name + "-x", Labels: map[string]string{labelCronJobName: job.Name},
			Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: containerEvaluate, Image: "gate:test"}}}}
		Expect(k8sClient.Create(ctx, pod)).To(Succeed())
		pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: containerEvaluate, State: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{Message: `{"total":1,"passed":0,"answered":1,"valid":1,"p95Ms":20,` +
				`"failed":[{"case":"one","reason":"ToolNotMocked: tool search"}]}`}}}}
		Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		now := metav1.Now()
		job.Status = batchv1.JobStatus{StartTime: &now, CompletionTime: &now, Succeeded: 1, Conditions: []batchv1.JobCondition{
			{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue}, {Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}}
		Expect(k8sClient.Status().Update(ctx, &job)).To(Succeed())

		Eventually(passed(ns)).Should(Equal("False/" + reasonThresholdNotMet))
		s := statusOf(ns)()
		Expect(s.Phase).To(Equal(crewkubev1beta1.EvaluationFailed))
		Expect(s.Failed).To(Equal([]crewkubev1beta1.EvaluationFailure{{Case: "one", Reason: "ToolNotMocked: tool search"}}))
		Expect(*s.Metrics.PassRate).To(BeZero())
		Eventually(func() bool {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "quality-candidate"}, &crewkubev1beta1.Agent{}) != nil
		}).Should(BeTrue(), "the candidate goes with the run")
		Eventually(func() []crewkubev1beta1.AgentEvaluationResult {
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(a), a)
			return a.Status.Evaluations
		}).Should(Equal([]crewkubev1beta1.AgentEvaluationResult{{Name: "quality", Revision: s.Revision, Phase: crewkubev1beta1.EvaluationFailed}}))
		var events corev1.EventList
		Eventually(func() int {
			Expect(k8sClient.List(ctx, &events, client.InNamespace(ns))).To(Succeed())
			return len(events.Items)
		}).ShouldNot(BeZero(), "a Warning Event on the Agent")

		// A new revision of the Agent starts a new run.
		updateAgent(a, func(a *crewkubev1beta1.Agent) { a.Spec.Instructions += " Be brief." })
		Eventually(jobsOf(ns)).Should(HaveLen(2))
		Eventually(func() int64 { return statusOf(ns)().Revision }).Should(BeNumerically(">", s.Revision))
		Expect(statusOf(ns)().Phase).To(Equal(crewkubev1beta1.EvaluationRunning))

		// A change while that run goes cancels it. Its candidate is replaced, not updated: its ready Pod on
		// the earlier configuration would answer the new run's Job. (envtest renders no candidate Deployment;
		// the Evaluation gating e2e covers the Pods.)
		key := types.NamespacedName{Namespace: ns, Name: "quality-candidate"}
		uid := func() types.UID {
			var c crewkubev1beta1.Agent
			_ = k8sClient.Get(ctx, key, &c)
			return c.UID
		}
		Eventually(uid).ShouldNot(BeEmpty())
		before, running := uid(), statusOf(ns)().Job
		updateAgent(a, func(a *crewkubev1beta1.Agent) { a.Spec.Instructions += " Be kind." })
		Eventually(func() string { return statusOf(ns)().Job }, "20s").ShouldNot(Equal(running))
		Eventually(uid, "20s").ShouldNot(Or(BeEmpty(), Equal(before)), "a new candidate")
	})

	It("gives the candidate its knowledge and memory as mocked tools, empty unless a case mocks them", func() {
		ns := newNamespace()
		support := metav1.LabelSelector{MatchLabels: map[string]string{"app": "support"}}
		Expect(k8sClient.Create(ctx, &crewkubev1beta1.AgentKnowledge{Namespace: ns, Name: "runbooks", Spec: crewkubev1beta1.AgentKnowledgeSpec{
			Description: "Runbooks for the shop.", Editors: []crewkubev1beta1.KnowledgeEditor{{ServiceAccount: "sync"}},
			Access: []crewkubev1beta1.KnowledgeAccess{{AgentSelector: support}}}})).To(Succeed())
		memory := testMemory(crewkubev1beta1.MemoryReadWrite)
		memory.Namespace = ns
		Expect(k8sClient.Create(ctx, memory)).To(Succeed())
		target := agent(ns)
		target.Labels = map[string]string{"app": "support"}
		target.Spec.Knowledge = []crewkubev1beta1.KnowledgeRef{{Name: "runbooks"}}
		target.Spec.Memory = []crewkubev1beta1.MemoryRef{{Name: "customer", Mode: crewkubev1beta1.MemoryReadWrite}}
		ev := &crewkubev1beta1.AgentEvaluation{Namespace: ns, Name: "quality", Spec: crewkubev1beta1.AgentEvaluationSpec{
			Target: crewkubev1beta1.TriggerTarget{Agent: target.Name},
			Tools:  []crewkubev1beta1.ToolMock{{Name: "runbooks_search", Output: apiextensionsv1.JSON{Raw: []byte(`{"records": [{"key": "disk"}]}`)}}},
			Cases: []crewkubev1beta1.EvaluationCase{{Name: "one", Input: apiextensionsv1.JSON{Raw: []byte(`{"prompt":"hi"}`)},
				Expect: crewkubev1beta1.EvaluationExpect{CEL: "run.toolCalls.exists(c, c.name == 'runbooks_search')"}}}}}

		r := &AgentEvaluationReconciler{Client: k8sClient}
		file, candidate, invalid, err := r.prepare(ctx, ev, target)
		Expect(err).NotTo(HaveOccurred())
		Expect(invalid).NotTo(HaveOccurred(), "a knowledge tool takes a mock like any tool")
		Expect(file.Mocks).To(HaveKeyWithValue("runbooks_search", json.RawMessage(`{"records":[{"key":"disk"}]}`)))
		Expect(file.Mocks).To(HaveKeyWithValue("customer_search", gate.EmptyMemoryAnswer("customer_search")), "an empty memory")
		Expect(string(file.Mocks["customer_save"])).To(Equal(`{"id":"evaluation"}`), "saves are dropped")
		Expect(file.Mocks).To(HaveKey("customer_forget"))

		Expect(candidate.Spec.Knowledge).To(BeEmpty(), "never the live records")
		Expect(candidate.Spec.Memory).To(BeEmpty())
		names := map[string]*crewkubev1beta1.Tool{}
		for i, t := range candidate.Spec.Tools {
			names[t.Name] = &candidate.Spec.Tools[i]
		}
		Expect(names).To(HaveLen(4))
		search := names["runbooks_search"]
		Expect(search.Description).To(Equal(gate.KnowledgeToolDefinition("runbooks", "Runbooks for the shop.").Description), "what the model sees")
		Expect(search.Target.Service.Path).To(Equal("/tools/runbooks_search"))
		Expect(search.Target.Service.ServiceRef.Name).To(Equal("quality-eval"))
		Expect(string(search.Target.Service.InputSchema.Raw)).To(ContainSubstring(`"query"`))
		Expect(k8sClient.Create(ctx, candidate)).To(Succeed(), "the API server accepts the candidate")

		// A read-only memory has only its search tool; a mock for a tool the agent does not have is refused.
		target.Spec.Memory[0].Mode = crewkubev1beta1.MemoryRead
		ev.Spec.Tools = append(ev.Spec.Tools, crewkubev1beta1.ToolMock{Name: "customer_save", Output: apiextensionsv1.JSON{Raw: []byte(`{}`)}})
		_, _, invalid, err = r.prepare(ctx, ev, target)
		Expect(err).NotTo(HaveOccurred())
		Expect(invalid).To(HaveOccurred())
		Expect(invalid.message).To(ContainSubstring("has no tool customer_save"))
	})

	It("refuses invalid cases", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, agent(ns))).To(Succeed())
		ev := &crewkubev1beta1.AgentEvaluation{Namespace: ns, Name: "quality", Spec: crewkubev1beta1.AgentEvaluationSpec{
			Target: crewkubev1beta1.TriggerTarget{Agent: "helper"},
			Cases: []crewkubev1beta1.EvaluationCase{{Name: "one", Input: apiextensionsv1.JSON{Raw: []byte(`{}`)},
				Expect: crewkubev1beta1.EvaluationExpect{CEL: "run."}}}}}
		Expect(k8sClient.Create(ctx, ev)).To(Succeed())
		Eventually(passed(ns)).Should(Equal("False/InvalidCase"))
		Expect(statusOf(ns)().Phase).To(Equal(crewkubev1beta1.EvaluationError))
		Expect(jobsOf(ns)()).To(BeEmpty())
	})
})
