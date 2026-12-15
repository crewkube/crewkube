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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

var nsCount int

// newNamespace gives every spec its own namespace, so specs never see each other's objects.
func newNamespace() string {
	nsCount++
	name := fmt.Sprintf("agents-%d", nsCount)
	Expect(k8sClient.Create(ctx, &corev1.Namespace{Name: name})).To(Succeed())
	return name
}

func provider(ns string) *crewkubev1alpha1.ModelProvider {
	p := testProvider()
	p.Namespace = ns
	return p
}

func agent(ns string) *crewkubev1alpha1.Agent {
	a := testAgent()
	a.Namespace = ns
	return a
}

func condition(ns, t string) func() *metav1.Condition {
	return func() *metav1.Condition {
		var a crewkubev1alpha1.Agent
		if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, &a); err != nil {
			return nil
		}
		c := meta.FindStatusCondition(a.Status.Conditions, t)
		if c == nil || c.ObservedGeneration != a.Generation {
			return nil
		}
		return c
	}
}

func hasReason(status metav1.ConditionStatus, reason string) OmegaMatcher {
	return And(Not(BeNil()), WithTransform(func(c *metav1.Condition) string { return string(c.Status) + "/" + c.Reason },
		Equal(string(status)+"/"+reason)))
}

func deploymentOf(ns string) func() *appsv1.Deployment {
	return func() *appsv1.Deployment {
		var d appsv1.Deployment
		if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, &d); err != nil {
			return nil
		}
		return &d
	}
}

func configMapRef(d *appsv1.Deployment) string {
	if d == nil {
		return ""
	}
	return d.Spec.Template.Spec.Volumes[1].ConfigMap.Name
}

// updateAgent changes the Agent's spec, retrying on conflicts with the controller's status writes.
func updateAgent(a *crewkubev1alpha1.Agent, change func(*crewkubev1alpha1.Agent)) {
	Eventually(func() error {
		if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(a), a); err != nil {
			return err
		}
		change(a)
		return k8sClient.Update(ctx, a)
	}).Should(Succeed())
}

// markAvailable plays the Deployment controller, which envtest does not run.
func markAvailable(ns string) {
	d := deploymentOf(ns)()
	d.Status = appsv1.DeploymentStatus{ObservedGeneration: d.Generation, Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1}
	Expect(k8sClient.Status().Update(ctx, d)).To(Succeed())
}

var _ = Describe("Agent reconciler", func() {
	It("generates the workload of an Agent and reports Ready once it is available", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, agent(ns))).To(Succeed())

		Eventually(func() string { // set once every object is applied
			var a crewkubev1alpha1.Agent
			_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, &a)
			return a.Status.ConfigDigest
		}).ShouldNot(BeEmpty())
		d := deploymentOf(ns)()
		Expect(d.OwnerReferences).To(HaveLen(1))
		Expect(d.OwnerReferences[0].Kind).To(Equal("Agent"))
		for _, o := range []client.Object{&corev1.ServiceAccount{}, &corev1.Service{}} {
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, o)).To(Succeed())
		}
		for _, name := range []string{"helper-ingress", "helper-egress"} {
			Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &networkingv1.NetworkPolicy{})).To(Succeed())
		}
		var cm corev1.ConfigMap
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: configMapRef(d)}, &cm)).To(Succeed())
		Expect(cm.Data["gate.json"]).To(ContainSubstring("system:serviceaccount:" + ns + ":frontend"))

		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionFalse, "RollingOut"))
		markAvailable(ns)
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionTrue, "Ready"))

		var a crewkubev1alpha1.Agent
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, &a)).To(Succeed())
		Expect(a.Status.Endpoint).To(Equal("http://helper." + ns + ".svc"))
		Expect(configMapRef(d)).To(Equal("helper-" + a.Status.ConfigDigest))
	})

	It("waits for a ModelProvider created after the Agent", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, agent(ns))).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "ModelProviderNotFound"))
		Consistently(deploymentOf(ns), "300ms").Should(BeNil())

		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionTrue, "Resolved"))
	})

	It("rolls a changed spec out to a new ConfigMap and removes the unused old one", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(func() string { return configMapRef(deploymentOf(ns)()) }).ShouldNot(BeEmpty())
		first := configMapRef(deploymentOf(ns)())

		updateAgent(a, func(a *crewkubev1alpha1.Agent) { a.Spec.Instructions = "Answer in one word." })
		Eventually(func() string { return configMapRef(deploymentOf(ns)()) }).ShouldNot(Equal(first))
		Eventually(func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: first}, &corev1.ConfigMap{})
		}).Should(Satisfy(func(err error) bool { return err != nil && strings.Contains(err.Error(), "not found") }))
	})

	It("keeps the last configuration when the spec becomes invalid", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		markAvailable(ns)
		good := configMapRef(deploymentOf(ns)())

		updateAgent(a, func(a *crewkubev1alpha1.Agent) {
			a.Spec.Callers = nil
			a.Spec.Interfaces = []crewkubev1alpha1.Interface{{Name: "ask", Version: "v1",
				InputSchema:  apiextensionsv1.JSON{Raw: []byte(`{"type":"nope"}`)},
				OutputSchema: &apiextensionsv1.JSON{Raw: []byte(`{}`)}}}
		})

		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "InvalidSchema"))
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionTrue, "LastConfiguration"))
		Expect(configMapRef(deploymentOf(ns)())).To(Equal(good))
	})

	It("refuses an incompatible change to an interface version and accepts a new version", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Spec = decisionAgent().Spec
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		markAvailable(ns)
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionTrue, "Ready"))
		good := configMapRef(deploymentOf(ns)())

		updateAgent(a, func(a *crewkubev1alpha1.Agent) { a.Spec.Interfaces[0].Decision.Options["retry"] = "Try again" })
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "IncompatibleInterfaceChange"))
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionTrue, "LastConfiguration"))
		Expect(configMapRef(deploymentOf(ns)())).To(Equal(good))

		updateAgent(a, func(a *crewkubev1alpha1.Agent) {
			v2 := *a.Spec.Interfaces[0].DeepCopy()
			v2.Version = "v2"
			delete(a.Spec.Interfaces[0].Decision.Options, "retry")
			a.Spec.Interfaces = append(a.Spec.Interfaces, v2)
		})
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionTrue, "Resolved"))
		Eventually(func() string { return configMapRef(deploymentOf(ns)()) }).ShouldNot(Equal(good))
	})

	It("reports an Agent without callers as not callable", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Spec.Callers = nil
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		markAvailable(ns)
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionFalse, "NoAllowedCallers"))
	})

	It("never adopts an object it does not own", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, &corev1.Service{
			Name: "helper", Namespace: ns,
			Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Port: 80}}},
		})).To(Succeed())
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, agent(ns))).To(Succeed())
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionFalse, "OwnershipConflict"))
		var svc corev1.Service
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, &svc)).To(Succeed())
		Expect(svc.OwnerReferences).To(BeEmpty())
	})

	It("refuses callers together with interfaces, and a caller naming two identities", func() {
		ns := newNamespace()
		a := agent(ns)
		a.Spec.Interfaces = []crewkubev1alpha1.Interface{{Name: "ask", Version: "v1",
			InputSchema: apiextensionsv1.JSON{Raw: []byte(`{}`)}, OutputSchema: &apiextensionsv1.JSON{Raw: []byte(`{}`)}}}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("callers is the shorthand")))

		b := agent(ns)
		b.Spec.Callers = []crewkubev1alpha1.Caller{{ServiceAccount: "a", Agent: "b"}}
		Expect(k8sClient.Create(ctx, b)).To(MatchError(ContainSubstring("exactly one of")))
	})
})

var _ = Describe("Skills", func() {
	skillState := func(ns, name string) func() string {
		return func() string {
			var s crewkubev1alpha1.Skill
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &s); err != nil {
				return ""
			}
			c := meta.FindStatusCondition(s.Status.Conditions, condReady)
			if c == nil || c.ObservedGeneration != s.Generation {
				return ""
			}
			return fmt.Sprintf("%s/%s/used:%d", c.Status, c.Reason, s.Status.UsedBy)
		}
	}

	It("reports an invalid skill, and the Agent that uses it says why", func() {
		ns := newNamespace()
		s := testSkill()
		s.Namespace, s.Spec.Files = ns, map[string]string{"../escape.md": "x"}
		Expect(k8sClient.Create(ctx, s)).To(Succeed())
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Spec.Skills = []crewkubev1alpha1.SkillRef{{Name: s.Name}}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())

		Eventually(skillState(ns, s.Name)).Should(Equal("False/InvalidSkill/used:1"))
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "SkillNotReady"))
		Consistently(deploymentOf(ns), "300ms").Should(BeNil())

		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
				return err
			}
			s.Spec.Files = map[string]string{"severity-scale.md": "critical: outage"}
			return k8sClient.Update(ctx, s)
		}).Should(Succeed())
		Eventually(skillState(ns, s.Name)).Should(Equal("True/Ready/used:1"))
		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
	})

	It("rolls out only the agents that use a changed skill", func() {
		ns := newNamespace()
		s := testSkill()
		s.Namespace = ns
		Expect(k8sClient.Create(ctx, s)).To(Succeed())
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		user := agent(ns)
		user.Spec.Skills = []crewkubev1alpha1.SkillRef{{Name: s.Name}}
		Expect(k8sClient.Create(ctx, user)).To(Succeed())
		other := agent(ns)
		other.Name = "other"
		Expect(k8sClient.Create(ctx, other)).To(Succeed())

		digest := func(name string) func() string {
			return func() string {
				var a crewkubev1alpha1.Agent
				_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &a)
				return a.Status.ConfigDigest
			}
		}
		Eventually(digest("helper")).ShouldNot(BeEmpty())
		Eventually(digest("other")).ShouldNot(BeEmpty())
		userBefore, otherBefore := digest("helper")(), digest("other")()

		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(s), s); err != nil {
				return err
			}
			s.Spec.Instructions = "New steps."
			return k8sClient.Update(ctx, s)
		}).Should(Succeed())
		Eventually(digest("helper")).ShouldNot(Equal(userBefore))
		Consistently(digest("other"), "500ms").Should(Equal(otherBefore))
	})
})

var _ = Describe("ModelProvider reconciler", func() {
	It("is Ready for openai-compatible and not for types that need the model gateway", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		p := provider(ns)
		p.Name = "hosted"
		p.Spec = crewkubev1alpha1.ModelProviderSpec{Type: crewkubev1alpha1.ProviderAnthropic}
		Expect(k8sClient.Create(ctx, p)).To(Succeed())

		ready := func(name string) func() string {
			return func() string {
				var got crewkubev1alpha1.ModelProvider
				if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &got); err != nil {
					return ""
				}
				if c := meta.FindStatusCondition(got.Status.Conditions, condReady); c != nil {
					return string(c.Status) + "/" + c.Reason
				}
				return ""
			}
		}
		Eventually(ready("local")).Should(Equal("True/Ready"))
		Eventually(ready("hosted")).Should(Equal("False/NotSupported"))

		q := provider(ns)
		q.Name = "nourl"
		q.Spec.URL = ""
		Expect(k8sClient.Create(ctx, q)).To(MatchError(ContainSubstring("needs a url")))
	})
})
