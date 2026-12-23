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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

var _ = Describe("AgentRuns", func() {
	run := func(ns, name, agentName, phase, pod string) *crewkubev1alpha1.AgentRun {
		return &crewkubev1alpha1.AgentRun{Name: name, Namespace: ns,
			Labels:      map[string]string{crewkubev1alpha1.RunLabelAgent: agentName, gate.RunLabelPhase: phase},
			Annotations: map[string]string{gate.RunAnnotationPod: pod},
			Spec: crewkubev1alpha1.AgentRunSpec{Agent: agentName, Interface: "ask", Version: "v1", Caller: "c",
				Input: jsonOf([]byte(`{"prompt":"x"}`))}}
	}
	get := func(ns, name string) func() (*crewkubev1alpha1.AgentRun, error) {
		return func() (*crewkubev1alpha1.AgentRun, error) {
			var r crewkubev1alpha1.AgentRun
			err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &r)
			return &r, err
		}
	}

	It("marks a run of a Pod that is gone Interrupted, keeping its timeline, and deletes runs without their Agent", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, agent(ns))).To(Succeed())
		a := agent(ns)

		r := run(ns, "orphaned", a.Name, "Running", "gone-pod")
		Expect(k8sClient.Create(ctx, r)).To(Succeed())
		base := r.DeepCopy()
		r.Status.Timeline = []crewkubev1alpha1.TimelineEntry{{Time: metav1.Now(), Tool: "lookupOrder", Status: 200}}
		Expect(k8sClient.Status().Patch(ctx, r, client.MergeFrom(base))).To(Succeed())
		Eventually(func() string {
			got, _ := get(ns, "orphaned")()
			return got.Labels[gate.RunLabelPhase]
		}).Should(Equal("Interrupted"))
		got, _ := get(ns, "orphaned")()
		Expect(got.Status.Phase).To(Equal(crewkubev1alpha1.RunInterrupted))
		Expect(got.Status.Error.Detail).To(ContainSubstring("gone-pod"))
		Expect(got.Status.Timeline).To(HaveLen(1))

		Expect(k8sClient.Create(ctx, run(ns, "queued", a.Name, "Accepted", ""))).To(Succeed())
		Consistently(func() string {
			got, _ := get(ns, "queued")()
			return got.Labels[gate.RunLabelPhase]
		}, 2*time.Second).Should(Equal("Accepted"))

		Expect(k8sClient.Create(ctx, run(ns, "stray", "missing", "Accepted", ""))).To(Succeed())
		Eventually(func() bool { _, err := get(ns, "stray")(); return apierrors.IsNotFound(err) }).Should(BeTrue())
	})

	It("keeps a run whose Agent the cache does not have yet", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, agent(ns))).To(Succeed())
		r := run(ns, "early", agent(ns).Name, "Accepted", "")
		r.CreationTimestamp = metav1.Now() // the fake client sets none, which would put the run past its retention
		// A cache that has the run but not yet its Agent; the API server has both.
		cache := fake.NewClientBuilder().WithScheme(k8sClient.Scheme()).WithObjects(r).Build()
		rec := &AgentRunReconciler{Client: cache, APIReader: k8sClient}
		_, err := rec.Reconcile(ctx, ctrl.Request{Namespace: ns, Name: "early"})
		Expect(err).NotTo(HaveOccurred())
		Expect(cache.Get(ctx, types.NamespacedName{Namespace: ns, Name: "early"}, &crewkubev1alpha1.AgentRun{})).To(Succeed())
	})

	It("deletes a run after the retention time", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, agent(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, run(ns, "old", agent(ns).Name, "Succeeded", ""))).To(Succeed())
		later := &AgentRunReconciler{Client: k8sClient, Now: func() time.Time { return time.Now().Add(runRetention) }}
		_, err := later.Reconcile(ctx, ctrl.Request{Namespace: ns, Name: "old"})
		Expect(err).NotTo(HaveOccurred())
		_, err = get(ns, "old")()
		Expect(apierrors.IsNotFound(err)).To(BeTrue())
	})
})
