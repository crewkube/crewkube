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
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

var _ = Describe("AgentTriggers", func() {
	readyOf := func(ns string) func() string {
		return func() string {
			var t crewkubev1alpha1.AgentTrigger
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "nightly"}, &t); err != nil {
				return err.Error()
			}
			c := meta.FindStatusCondition(t.Status.Conditions, condReady)
			if c == nil || c.ObservedGeneration != t.Generation {
				return ""
			}
			return string(c.Status) + "/" + c.Reason
		}
	}
	cronJobOf := func(ns string) func() *batchv1.CronJob {
		return func() *batchv1.CronJob {
			var cj batchv1.CronJob
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "nightly"}, &cj); err != nil {
				return nil
			}
			return &cj
		}
	}
	suspended := func(ns string) func() bool {
		return func() bool { cj := cronJobOf(ns)(); return cj != nil && *cj.Spec.Suspend }
	}
	trigger := func(ns string) *crewkubev1alpha1.AgentTrigger {
		return &crewkubev1alpha1.AgentTrigger{Namespace: ns, Name: "nightly", Spec: crewkubev1alpha1.AgentTriggerSpec{
			Schedule: "0 6 * * *", Target: crewkubev1alpha1.TriggerTarget{Agent: "helper"},
			Input: &apiextensionsv1.JSON{Raw: []byte(`{"prompt":"Report on ${trigger.scheduledTime}"}`)}}}
	}

	It("calls only a target that admits it, through a CronJob with its own ServiceAccount", func() {
		ns := newNamespace()
		t := trigger(ns)
		Expect(k8sClient.Create(ctx, t)).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("False/TargetNotFound"))
		Eventually(suspended(ns)).Should(BeTrue(), "no Job fails for a reason the status gives")

		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns) // admits the ServiceAccount frontend and the Agent planner, not the trigger
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("False/CallerNotAllowed"))

		updateAgent(a, func(a *crewkubev1alpha1.Agent) {
			a.Spec.Callers = append(a.Spec.Callers, crewkubev1alpha1.Caller{Trigger: "nightly"})
		})
		Eventually(readyOf(ns)).Should(Equal("True/Ready"))
		Eventually(suspended(ns)).Should(BeFalse())
		cj := cronJobOf(ns)()
		Expect(cj.Spec.Schedule).To(Equal("0 6 * * *"))
		Expect(cj.Spec.ConcurrencyPolicy).To(Equal(batchv1.ForbidConcurrent))
		Expect(metav1.IsControlledBy(cj, t)).To(BeTrue())
		pod := cj.Spec.JobTemplate.Spec.Template.Spec
		Expect(pod.ServiceAccountName).To(Equal("trigger-nightly"))
		Expect(pod.Volumes[0].Projected.Sources[0].ServiceAccountToken.Audience).To(Equal("crewkube.com/" + ns))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t)).To(Succeed())
		Expect(pod.Containers[0].Args).To(ContainElements(
			"-call=http://helper."+ns+".svc/v1/interfaces/ask/v1", "-call-key="+string(t.UID)))
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "trigger-nightly"}, &corev1.ServiceAccount{})).To(Succeed())

		// The Agent's gate admits the trigger's ServiceAccount.
		Eventually(func() string {
			var cm corev1.ConfigMapList
			Expect(k8sClient.List(ctx, &cm, client.InNamespace(ns), client.MatchingLabels{labelAgent: "helper"})).To(Succeed())
			out := ""
			for _, c := range cm.Items {
				out += c.Data["gate.json"]
			}
			return out
		}).Should(ContainSubstring("system:serviceaccount:" + ns + ":trigger-nightly"))
	})

	It("checks literal input against the interface and reports the last run", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Spec.Callers = []crewkubev1alpha1.Caller{{Trigger: "nightly"}}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		t := trigger(ns)
		t.Spec.Input = &apiextensionsv1.JSON{Raw: []byte(`{"text":"wrong field"}`)}
		Expect(k8sClient.Create(ctx, t)).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("False/InputSchemaMismatch"))

		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t); err != nil {
				return err
			}
			t.Spec.Input = &apiextensionsv1.JSON{Raw: []byte(`{"prompt":"${trigger.}"}`)}
			return k8sClient.Update(ctx, t)
		}).Should(Succeed())
		Eventually(readyOf(ns)).Should(Equal("False/InvalidInput"))

		// A finished call's Pod: the operator reads its termination message.
		p := &corev1.Pod{Namespace: ns, Name: "nightly-29961000-x",
			Labels: map[string]string{labelTrigger: "nightly", labelCronJobName: "nightly-29961000"},
			Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: containerCall, Image: "gate:test"}}}}
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: containerCall, State: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{FinishedAt: metav1.Now(),
				Message: `{"runId":"r1","status":"Failed","error":{"code":"ModelUnavailable","detail":"down"}}`}}}}
		Expect(k8sClient.Status().Update(ctx, p)).To(Succeed())
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(t), t); err != nil {
				return err
			}
			t.Annotations = map[string]string{"touch": "1"}
			return k8sClient.Update(ctx, t)
		}).Should(Succeed())
		Eventually(func() string {
			var got crewkubev1alpha1.AgentTrigger
			Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(t), &got)).To(Succeed())
			if r := got.Status.LastRun; r != nil && r.ScheduledTime != nil {
				return strings.Join([]string{r.ID, string(r.Status), r.Error, r.ScheduledTime.UTC().Format(time.RFC3339)}, " ")
			}
			return ""
		}).Should(Equal("r1 Failed ModelUnavailable: down " + time.Unix(29961000*60, 0).UTC().Format(time.RFC3339)))
	})

	It("refuses a caller entry that names a trigger and asserts users", func() {
		a := agent(newNamespace())
		a.Spec.Callers = []crewkubev1alpha1.Caller{{Trigger: "nightly", AssertsUser: true}}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("a trigger sends no user context")))
	})

	It("refuses an issuer caller that asserts users or names a second identity", func() {
		a := agent(newNamespace())
		a.Spec.Callers = []crewkubev1alpha1.Caller{{Issuer: &crewkubev1alpha1.IssuerCaller{Name: "login"}, AssertsUser: true}}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("it asserts no other")))
		a.Spec.Callers = []crewkubev1alpha1.Caller{{Issuer: &crewkubev1alpha1.IssuerCaller{Name: "login"}, ServiceAccount: "web"}}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("exactly one of")))
	})
})
