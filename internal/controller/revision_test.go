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
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

func agentStatus(ns string) func() crewkubev1alpha1.AgentStatus {
	return func() crewkubev1alpha1.AgentStatus {
		var a crewkubev1alpha1.Agent
		_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, &a)
		return a.Status
	}
}

func revisions(ns string) []appsv1.ControllerRevision {
	var list appsv1.ControllerRevisionList
	Expect(k8sClient.List(ctx, &list, client.InNamespace(ns))).To(Succeed())
	return list.Items
}

// setInstructions changes the configuration and waits until the operator has recorded it.
func setInstructions(a *crewkubev1alpha1.Agent, text string) {
	before := agentStatus(a.Namespace)().ConfigDigest
	updateAgent(a, func(a *crewkubev1alpha1.Agent) { a.Spec.Instructions = text })
	if before != "" {
		Eventually(func() string { return agentStatus(a.Namespace)().ConfigDigest }).ShouldNot(Equal(before))
	}
}

// gateEvent creates a dependency report as a gate of the given digest would.
func gateEvent(ns, digest, reason string, at time.Time) {
	ev := &eventsv1.Event{
		GenerateName: "helper-", Namespace: ns,
		Labels:              map[string]string{gate.EventLabelAgent: "helper", gate.EventLabelDigest: digest},
		Annotations:         map[string]string{gate.EventAnnotationDep: "model/local"},
		EventTime:           metav1.NewMicroTime(at),
		ReportingController: "crewkube.com/gate", ReportingInstance: "helper-pod-1",
		Action: "Call", Reason: reason, Type: "Warning", Note: "model/local is failing: HTTP 503",
		Regarding: corev1ObjectReference(ns),
	}
	Expect(k8sClient.Create(ctx, ev)).To(Succeed())
}

var _ = Describe("Revisions", func() {
	It("records a revision per configuration, not per no-op, and keeps the newest ten", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(func() int64 { return agentStatus(ns)().Revision }).Should(Equal(int64(1)))
		first := agentStatus(ns)().ConfigDigest
		var cr appsv1.ControllerRevision
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper-" + first}, &cr)).To(Succeed())
		Expect(metav1.IsControlledBy(&cr, a)).To(BeTrue())
		Expect(string(cr.Data.Raw)).To(ContainSubstring("Answer briefly."))

		By("a change outside the configuration creates no revision")
		updateAgent(a, func(a *crewkubev1alpha1.Agent) { a.Labels = map[string]string{"team": "shop"} })
		Consistently(func() int { return len(revisions(ns)) }, "500ms").Should(Equal(1))

		By("a new configuration is a new revision; one that comes back is the newest again")
		setInstructions(a, "Answer in one word.")
		Eventually(func() int64 { return agentStatus(ns)().Revision }).Should(Equal(int64(2)))
		setInstructions(a, "Answer briefly.")
		Eventually(func() int64 { return agentStatus(ns)().Revision }).Should(Equal(int64(3)))
		Expect(revisions(ns)).To(HaveLen(2))

		By("only the newest ten are kept")
		for i := range 10 {
			setInstructions(a, fmt.Sprintf("Answer in %d words.", i+2))
		}
		Eventually(func() int64 { return agentStatus(ns)().Revision }).Should(Equal(int64(13)))
		Eventually(func() int { return len(revisions(ns)) }).Should(Equal(keptRevisions))
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper-" + first}, &cr)).NotTo(Succeed())
	})

	It("grants the gate create on events and the run store, and adds a disruption budget only for several replicas", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		var role rbacv1.Role
		Eventually(func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper-gate"}, &role)
		}).Should(Succeed())
		Expect(role.Rules).To(Equal([]rbacv1.PolicyRule{
			{APIGroups: []string{"events.k8s.io"}, Resources: []string{"events"}, Verbs: []string{"create"}},
			{APIGroups: []string{"crewkube.com"}, Resources: []string{"agentruns"},
				Verbs: []string{"create", "get", "list", "watch", "update", "patch"}},
			{APIGroups: []string{"crewkube.com"}, Resources: []string{"agentruns/status"}, Verbs: []string{"get", "update", "patch"}},
		}))
		// The cache may hold the Role before the RoleBinding applied right after it.
		Eventually(func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper-gate"}, &rbacv1.RoleBinding{})
		}).Should(Succeed())

		pdb := func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, &policyv1.PodDisruptionBudget{})
		}
		Consistently(pdb, "300ms").ShouldNot(Succeed())
		updateAgent(a, func(a *crewkubev1alpha1.Agent) {
			a.Spec.Workload = &crewkubev1alpha1.Workload{Replicas: new(int32(2))}
		})
		Eventually(pdb).Should(Succeed())
		updateAgent(a, func(a *crewkubev1alpha1.Agent) { a.Spec.Workload = nil })
		Eventually(pdb).ShouldNot(Succeed())
	})
})

var _ = Describe("Degraded", func() {
	It("follows the gates' reports of the current revision within five minutes", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, agent(ns))).To(Succeed())
		Eventually(condition(ns, condDegraded)).Should(hasReason(metav1.ConditionFalse, "Healthy"))
		digest := agentStatus(ns)().ConfigDigest

		By("reports older than five minutes, or of another revision, do not count")
		gateEvent(ns, digest, gate.ReasonDepFailing, time.Now().Add(-6*time.Minute))
		gateEvent(ns, "oldrevision", gate.ReasonDepFailing, time.Now())
		Consistently(condition(ns, condDegraded), "500ms").Should(hasReason(metav1.ConditionFalse, "Healthy"))

		By("a recent failure makes the agent Degraded, without changing readiness")
		gateEvent(ns, digest, gate.ReasonDepFailing, time.Now())
		Eventually(condition(ns, condDegraded)).Should(hasReason(metav1.ConditionTrue, "DependencyFailing"))
		Expect(condition(ns, condDegraded)().Message).To(Equal("model/local (helper-pod-1): is failing: HTTP 503"))

		By("a later recovery clears it")
		gateEvent(ns, digest, gate.ReasonDepRecovered, time.Now().Add(time.Second))
		Eventually(condition(ns, condDegraded)).Should(hasReason(metav1.ConditionFalse, "Healthy"))
	})
})

func corev1ObjectReference(ns string) corev1.ObjectReference {
	return corev1.ObjectReference{APIVersion: "crewkube.com/v1alpha1", Kind: "Agent", Namespace: ns, Name: "helper"}
}
