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
	"fmt"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
)

var nsCount int

// newNamespace gives every spec its own namespace, so specs never see each other's objects.
func newNamespace() string {
	nsCount++
	name := fmt.Sprintf("agents-%d", nsCount)
	Expect(k8sClient.Create(ctx, &corev1.Namespace{Name: name})).To(Succeed())
	return name
}

func provider(ns string) *crewkubev1beta1.ModelProvider {
	p := testProvider()
	p.Namespace = ns
	return p
}

func agent(ns string) *crewkubev1beta1.Agent {
	a := testAgent()
	a.Namespace = ns
	return a
}

func condition(ns, t string) func() *metav1.Condition {
	return func() *metav1.Condition {
		var a crewkubev1beta1.Agent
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
func updateAgent(a *crewkubev1beta1.Agent, change func(*crewkubev1beta1.Agent)) {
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
			var a crewkubev1beta1.Agent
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

		// A rolling update: the new replica is available, the old one still terminates.
		d = deploymentOf(ns)()
		d.Status.Replicas = 2
		Expect(k8sClient.Status().Update(ctx, d)).To(Succeed())
		Eventually(condition(ns, condWorkloadReady)).Should(hasReason(metav1.ConditionFalse, "RollingOut"))
		Consistently(condition(ns, condReady), "2s").Should(hasReason(metav1.ConditionTrue, "Ready"))
		markAvailable(ns)
		Eventually(condition(ns, condWorkloadReady)).Should(hasReason(metav1.ConditionTrue, "Available"))

		var a crewkubev1beta1.Agent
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

		updateAgent(a, func(a *crewkubev1beta1.Agent) { a.Spec.Instructions = "Answer in one word." })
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

		updateAgent(a, func(a *crewkubev1beta1.Agent) {
			a.Spec.Callers = nil
			a.Spec.Interfaces = []crewkubev1beta1.Interface{{Name: "ask", Version: "v1",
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

		updateAgent(a, func(a *crewkubev1beta1.Agent) { a.Spec.Interfaces[0].Decision.Options["retry"] = "Try again" })
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "IncompatibleInterfaceChange"))
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionTrue, "LastConfiguration"))
		Expect(configMapRef(deploymentOf(ns)())).To(Equal(good))

		updateAgent(a, func(a *crewkubev1beta1.Agent) {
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
		a.Spec.Interfaces = []crewkubev1beta1.Interface{{Name: "ask", Version: "v1",
			InputSchema: apiextensionsv1.JSON{Raw: []byte(`{}`)}, OutputSchema: &apiextensionsv1.JSON{Raw: []byte(`{}`)}}}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("callers is the shorthand")))

		b := agent(ns)
		b.Spec.Callers = []crewkubev1beta1.Caller{{ServiceAccount: "a", Agent: "b"}}
		Expect(k8sClient.Create(ctx, b)).To(MatchError(ContainSubstring("exactly one of")))
	})

	It("grants the TokenReview fallback to the ServiceAccounts of Agents only", func() {
		ns := newNamespace()
		hasSubject := func() bool {
			var crb rbacv1.ClusterRoleBinding
			if k8sClient.Get(ctx, types.NamespacedName{Name: tokenReviewBinding}, &crb) != nil {
				return false
			}
			return slices.Contains(crb.Subjects, rbacv1.Subject{Kind: "ServiceAccount", Namespace: ns, Name: "helper"})
		}
		a := agent(ns)
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(hasSubject).Should(BeTrue())
		Expect(k8sClient.Delete(ctx, a)).To(Succeed())
		Eventually(hasSubject).Should(BeFalse())
	})
})

var _ = Describe("Skills", func() {
	skillState := func(ns, name string) func() string {
		return func() string {
			var s crewkubev1beta1.Skill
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
		a.Spec.Skills = []crewkubev1beta1.SkillRef{{Name: s.Name}}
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
		user.Spec.Skills = []crewkubev1beta1.SkillRef{{Name: s.Name}}
		Expect(k8sClient.Create(ctx, user)).To(Succeed())
		other := agent(ns)
		other.Name = "other"
		Expect(k8sClient.Create(ctx, other)).To(Succeed())

		digest := func(name string) func() string {
			return func() string {
				var a crewkubev1beta1.Agent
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

	It("takes the model from its profile, rolls out on a profile change, and waits for a missing profile", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		m := testAgent().Spec.Model
		p := &crewkubev1beta1.AgentProfile{Name: "small", Namespace: ns,
			Spec: crewkubev1beta1.AgentProfileSpec{Model: &m}}
		a := agent(ns)
		a.Spec.Model, a.Spec.Profile = crewkubev1beta1.ModelRef{}, "small"
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "ProfileNotFound"))

		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionTrue, "Resolved"))
		Eventually(func() string { return configMapRef(deploymentOf(ns)()) }).ShouldNot(BeEmpty())
		first := configMapRef(deploymentOf(ns)())
		Eventually(func() int32 {
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(p), p)
			return p.Status.UsedBy
		}).Should(Equal(int32(1)))

		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
				return err
			}
			p.Spec.Model.Name = "other-model"
			return k8sClient.Update(ctx, p)
		}).Should(Succeed())
		Eventually(func() string { return configMapRef(deploymentOf(ns)()) }).ShouldNot(Equal(first))
	})

	It("waits for a memory that grants it access, then for a store serving memory, and counts its users", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Labels = map[string]string{"app": "support"}
		a.Spec.Memory = []crewkubev1beta1.MemoryRef{{Name: "customer", Mode: crewkubev1beta1.MemoryReadWrite}}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "MemoryAccessDenied"))

		m := testMemory(crewkubev1beta1.MemoryRead)
		m.Namespace = ns
		Expect(k8sClient.Create(ctx, m)).To(Succeed())
		// Granted now, but no StateStore serves memory: still not rolled out.
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "MemoryStoreUnavailable"))
		Eventually(func() int32 {
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(m), m)
			return m.Status.UsedBy
		}).Should(Equal(int32(1)))
	})
})

var _ = Describe("ModelProvider reconciler", func() {
	ready := func(ns, name string) func() string {
		return func() string {
			var got crewkubev1beta1.ModelProvider
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &got); err != nil {
				return ""
			}
			if c := meta.FindStatusCondition(got.Status.Conditions, condReady); c != nil && c.ObservedGeneration == got.Generation {
				return fmt.Sprintf("%s/%s/gateway:%t/used:%d", c.Status, c.Reason, got.Status.Gateway, got.Status.UsedBy)
			}
			return ""
		}
	}
	gatewayOf := func(ns string) func() *appsv1.Deployment {
		return func() *appsv1.Deployment {
			var d appsv1.Deployment
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: gatewayName}, &d); err != nil {
				return nil
			}
			return &d
		}
	}

	It("calls an in-cluster provider without a key directly", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Eventually(ready(ns, "local")).Should(Equal("True/Ready/gateway:false/used:0"))
		Consistently(gatewayOf(ns), "300ms").Should(BeNil())

		q := provider(ns)
		q.Name, q.Spec.URL = "nourl", ""
		Expect(k8sClient.Create(ctx, q)).To(MatchError(ContainSubstring("needs a url")))
		q.Spec.Type = crewkubev1beta1.ProviderAzureOpenAI
		Expect(k8sClient.Create(ctx, q)).To(MatchError(ContainSubstring("resource's url")))
	})

	It("uses a Secret only if it allows the provider, and generates the model gateway", func() {
		ns := newNamespace()
		p := provider(ns)
		p.Name = "hosted"
		p.Spec = crewkubev1beta1.ModelProviderSpec{Type: crewkubev1beta1.ProviderOpenAI,
			CredentialRef: &crewkubev1beta1.SecretKeyRef{Name: "openai-key", Key: "api-key"}}
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		a := agent(ns)
		a.Spec.Model.Provider = "hosted"
		Expect(k8sClient.Create(ctx, a)).To(Succeed())

		By("a missing Secret")
		Eventually(ready(ns, "hosted")).Should(Equal("False/SecretNotFound/gateway:true/used:1"))
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "ModelProviderNotReady"))

		By("a Secret that does not allow the provider")
		secret := &corev1.Secret{Name: "openai-key", Namespace: ns,
			Data: map[string][]byte{"api-key": []byte("sk-test")}}
		Expect(k8sClient.Create(ctx, secret)).To(Succeed())
		Eventually(ready(ns, "hosted")).Should(Equal("False/SecretNotUsable/gateway:true/used:1"))
		Consistently(deploymentOf(ns), "300ms").Should(BeNil())
		Expect(gatewayOf(ns)()).To(BeNil())

		By("allowing it: the gateway is generated, then the provider and the agent become ready")
		secret.Annotations = map[string]string{annotationUsableBy: "modelprovider/other, modelprovider/hosted"}
		Expect(k8sClient.Update(ctx, secret)).To(Succeed())
		Eventually(gatewayOf(ns)).ShouldNot(BeNil())
		Eventually(ready(ns, "hosted")).Should(Equal("False/GatewayUnavailable/gateway:true/used:1"))
		gw := gatewayOf(ns)()
		Expect(*gw.Spec.Replicas).To(Equal(int32(2)))
		Expect(gw.Spec.Template.Spec.Containers[0].Resources.Requests.Cpu().String()).To(Equal("100m"))
		Expect(gw.Spec.Template.Spec.Containers[0].Resources.Limits.Memory().String()).To(Equal("96Mi"))
		Expect(*gw.Spec.Template.Spec.TerminationGracePeriodSeconds).To(Equal(int64(75)))
		Expect(gw.Spec.Template.Spec.Volumes[1].Projected.Sources[0].Secret.Name).To(Equal("openai-key"))
		By("a Pod of an older gateway configuration is still running: not ready yet, it may lack the key")
		gw.Status = appsv1.DeploymentStatus{ObservedGeneration: gw.Generation, Replicas: 3, UpdatedReplicas: 2,
			ReadyReplicas: 2, AvailableReplicas: 2}
		Expect(k8sClient.Status().Update(ctx, gw)).To(Succeed())
		Consistently(ready(ns, "hosted"), "300ms").Should(Equal("False/GatewayUnavailable/gateway:true/used:1"))

		By("only Pods of the current configuration, one of them available: ready")
		gw = gatewayOf(ns)()
		gw.Status = appsv1.DeploymentStatus{ObservedGeneration: gw.Generation, Replicas: 2, UpdatedReplicas: 2,
			ReadyReplicas: 1, AvailableReplicas: 1}
		Expect(k8sClient.Status().Update(ctx, gw)).To(Succeed())
		Eventually(ready(ns, "hosted")).Should(Equal("True/Ready/gateway:true/used:1"))

		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		var cfg corev1.ConfigMap
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: configMapRef(deploymentOf(ns)())}, &cfg)).To(Succeed())
		var gateFile gate.File
		Expect(json.Unmarshal([]byte(cfg.Data["gate.json"]), &gateFile)).To(Succeed())
		Expect(gateFile.ModelURL).To(Equal("http://crewkube-model-gateway." + ns + ".svc/providers/hosted"))
		sources := deploymentOf(ns)().Spec.Template.Spec.Volumes[0].Projected.Sources
		Expect(sources).To(HaveLen(4))
		Expect(sources[2].ServiceAccountToken.Audience).To(Equal("crewkube.com/" + ns + "/model-gateway"))
		var roles rbacv1.RoleList
		Expect(k8sClient.List(ctx, &roles, client.InNamespace(ns))).To(Succeed())
		Expect(roles.Items).To(HaveLen(1))
		Expect(roles.Items[0].Rules[0].Resources).To(Equal([]string{"agents", "agentprofiles", "agentmemories", "agentknowledges", "modelproviders"}))

		By("removing the last provider that needs it")
		Expect(k8sClient.Delete(ctx, p)).To(Succeed())
		Eventually(gatewayOf(ns)).Should(BeNil())
	})
})

var _ = Describe("Tools", func() {
	It("waits for a tool's peer Agent and Service, and resolves once they exist", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := toolAgent()
		a.Namespace, a.ResourceVersion = ns, ""
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "ToolTargetNotFound"))
		Expect(condition(ns, condResolvedRefs)().Message).To(ContainSubstring("Agent log-summary does not exist"))

		peer := agent(ns)
		peer.Name = "log-summary"
		Expect(k8sClient.Create(ctx, peer)).To(Succeed())
		Eventually(func() string { return condition(ns, condResolvedRefs)().Message }).
			Should(ContainSubstring("Service orders does not exist"))

		Expect(k8sClient.Create(ctx, &corev1.Service{Name: "orders", Namespace: ns, Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Name: "http", Port: 8080}}}})).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionTrue, "Resolved"))
		var cm corev1.ConfigMap
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: configMapRef(deploymentOf(ns)())}, &cm)).To(Succeed())
		Expect(cm.Data["gate.json"]).To(ContainSubstring("http://log-summary." + ns + ".svc/v1/interfaces/ask/v1"))
	})
})

var _ = Describe("ToolProviders", func() {
	toolProvider := func(ns string) *crewkubev1beta1.ToolProvider {
		return &crewkubev1beta1.ToolProvider{Name: "github", Namespace: ns,
			Spec: crewkubev1beta1.ToolProviderSpec{Protocol: crewkubev1beta1.ProtocolMCP,
				ServiceRef: &crewkubev1beta1.ToolProviderServiceRef{Name: "github-mcp", Port: intstr.FromString("http")}}}
	}
	status := func(ns string) func() *crewkubev1beta1.ToolProviderStatus {
		return func() *crewkubev1beta1.ToolProviderStatus {
			var p crewkubev1beta1.ToolProvider
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "github"}, &p); err != nil {
				return nil
			}
			return &p.Status
		}
	}
	readyReason := func(s *crewkubev1beta1.ToolProviderStatus) string {
		if s == nil {
			return ""
		}
		if c := meta.FindStatusCondition(s.Conditions, condReady); c != nil {
			return string(c.Status) + "/" + c.Reason
		}
		return ""
	}
	digest := func(ns, name string) func() string {
		return func() string {
			var a crewkubev1beta1.Agent
			_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &a)
			return a.Status.ConfigDigest
		}
	}

	It("resolves its Service, admits Agents by access, and rolls out exactly its users on change", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, toolProvider(ns))).To(Succeed())
		Eventually(func() string { return readyReason(status(ns)()) }).Should(Equal("False/ServiceNotFound"))

		Expect(k8sClient.Create(ctx, &corev1.Service{Name: "github-mcp", Namespace: ns, Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Name: "http", Port: 8080}}}})).To(Succeed())
		Eventually(func() string { return readyReason(status(ns)()) }).Should(Equal("True/Ready"))
		Expect(status(ns)().Address).To(Equal("http://github-mcp." + ns + ".svc:8080/mcp"))

		user, other, plain := mcpAgent(false), mcpAgent(false), agent(ns)
		user.Namespace, user.Labels = ns, map[string]string{"team": "support"}
		other.Namespace, other.Name, other.Labels = ns, "other", map[string]string{"team": "sales"}
		plain.Name = "plain"
		for _, a := range []*crewkubev1beta1.Agent{user, other, plain} {
			Expect(k8sClient.Create(ctx, a)).To(Succeed())
		}
		Eventually(digest(ns, "helper")).ShouldNot(BeEmpty())
		Eventually(digest(ns, "other")).ShouldNot(BeEmpty())
		Eventually(digest(ns, "plain")).ShouldNot(BeEmpty())
		Eventually(func() int32 { return status(ns)().UsedBy }).Should(Equal(int32(2)))
		var cm corev1.ConfigMap
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: configMapRef(deploymentOf(ns)())}, &cm)).To(Succeed())
		Expect(cm.Data["gate.json"]).To(ContainSubstring(`"tool": "search_issues"`))
		var d appsv1.Deployment
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper"}, &d)).To(Succeed())
		Expect(d.Spec.Template.Spec.Volumes[0].Projected.Sources).To(ContainElement(HaveField("ServiceAccountToken",
			HaveField("Audience", "crewkube.com/"+ns+"/github"))))

		helperBefore, otherBefore, plainBefore := digest(ns, "helper")(), digest(ns, "other")(), digest(ns, "plain")()
		update := func(change func(*crewkubev1beta1.ToolProvider)) {
			Eventually(func() error {
				p := toolProvider(ns)
				if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
					return err
				}
				change(p)
				return k8sClient.Update(ctx, p)
			}).Should(Succeed())
		}
		update(func(p *crewkubev1beta1.ToolProvider) { p.Spec.Path = "/v2/mcp" })
		Eventually(digest(ns, "helper")).ShouldNot(Equal(helperBefore))
		Eventually(digest(ns, "other")).ShouldNot(Equal(otherBefore))
		Consistently(digest(ns, "plain"), "500ms").Should(Equal(plainBefore))

		// An Agent outside access is not rolled out and says why; the admitted one keeps going.
		otherNow := digest(ns, "other")()
		update(func(p *crewkubev1beta1.ToolProvider) {
			p.Spec.Access = []crewkubev1beta1.ProviderAccess{{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"team": "support"}}}}
		})
		Eventually(func() string {
			var a crewkubev1beta1.Agent
			_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "other"}, &a)
			if c := meta.FindStatusCondition(a.Status.Conditions, condResolvedRefs); c != nil {
				return c.Reason
			}
			return ""
		}).Should(Equal("ToolProviderAccessDenied"))
		Consistently(digest(ns, "other"), "500ms").Should(Equal(otherNow))
		Eventually(func() int32 { return status(ns)().UsedBy }).Should(Equal(int32(1)))
		Expect(condition(ns, condResolvedRefs)()).To(hasReason(metav1.ConditionTrue, "Resolved"))
	})

	It("uses a credential only if its Secret allows the ToolProvider", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, &corev1.Secret{Name: "gh", Namespace: ns, Data: map[string][]byte{"token": []byte("x")}})).To(Succeed())
		p := toolProvider(ns)
		p.Spec.ServiceRef, p.Spec.URL = nil, "http://github.tools.svc/mcp"
		p.Spec.CredentialRef = &crewkubev1beta1.ToolCredentialRef{Name: "gh", Key: "token"}
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Eventually(func() string { return readyReason(status(ns)()) }).Should(Equal("False/SecretNotUsable"))
		Eventually(func() error {
			var s corev1.Secret
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "gh"}, &s); err != nil {
				return err
			}
			s.Annotations = map[string]string{annotationUsableBy: "toolprovider/github"}
			return k8sClient.Update(ctx, &s)
		}).Should(Succeed())
		Eventually(func() string { return readyReason(status(ns)()) }).Should(Equal("True/Ready"))

	})

	It("refuses agentToken with credentialRef, with both header and omit, and for a server outside the cluster", func() {
		ns := newNamespace()
		p := toolProvider(ns)
		p.Spec.AgentToken = &crewkubev1beta1.ToolAgentToken{Header: "Crewkube-Agent-Token", Omit: true}
		Expect(k8sClient.Create(ctx, p.DeepCopy())).NotTo(Succeed())
		p.Spec.AgentToken = &crewkubev1beta1.ToolAgentToken{}
		Expect(k8sClient.Create(ctx, p.DeepCopy())).NotTo(Succeed())
		p.Spec.AgentToken = &crewkubev1beta1.ToolAgentToken{Omit: true}
		p.Spec.CredentialRef = &crewkubev1beta1.ToolCredentialRef{Name: "gh", Key: "token"}
		Expect(k8sClient.Create(ctx, p.DeepCopy())).NotTo(Succeed())
		p.Spec.CredentialRef = nil
		p.Spec.ServiceRef, p.Spec.URL = nil, "https://mcp.example.com/mcp"
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Eventually(func() string { return readyReason(status(ns)()) }).Should(Equal("False/InvalidURL"))
	})

	It("reaches a server outside the cluster through the generated egress gateway, which alone holds its credential", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		p := toolProvider(ns)
		p.Spec.ServiceRef, p.Spec.URL = nil, "http://mcp.example.com/mcp"
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Eventually(func() string { return readyReason(status(ns)()) }).Should(Equal("False/InvalidURL"))
		egress := func() *appsv1.Deployment {
			var d appsv1.Deployment
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: egressName}, &d); err != nil {
				return nil
			}
			return &d
		}
		Consistently(egress, "300ms").Should(BeNil())

		Expect(k8sClient.Create(ctx, &corev1.Secret{Name: "gh", Namespace: ns,
			Annotations: map[string]string{annotationUsableBy: "toolprovider/github"}, Data: map[string][]byte{"token": []byte("x")}})).To(Succeed())
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
				return err
			}
			p.Spec.URL = "https://mcp.example.com:8443/mcp"
			p.Spec.CredentialRef = &crewkubev1beta1.ToolCredentialRef{Name: "gh", Key: "token", Header: "X-Api-Key"}
			return k8sClient.Update(ctx, p)
		}).Should(Succeed())
		Eventually(egress).ShouldNot(BeNil())
		Eventually(func() string { return readyReason(status(ns)()) }).Should(Equal("False/EgressGatewayUnavailable"))
		gw := egress()
		Expect(gw.Spec.Template.Spec.Containers[0].Args).To(Equal([]string{"--egress-config=" + gate.EgressFilePath}))
		Expect(gw.Spec.Template.Spec.Volumes[1].Projected.Sources[0].Secret.Name).To(Equal("gh"))
		var cm corev1.ConfigMap
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: egressName}, &cm)).To(Succeed())
		var file gate.EgressFile
		Expect(json.Unmarshal([]byte(cm.Data["config.json"]), &file)).To(Succeed())
		Expect(file.Namespace).To(Equal(ns))
		Expect(file.PrivateNetworks).To(Equal([]string{"10.20.0.0/16"}))
		Expect(file.ToolProviders).To(HaveKeyWithValue("github", gate.EgressTarget{URL: "https://mcp.example.com:8443/mcp",
			CredentialFile: egressKeysPath + "/github", CredentialHeader: "X-Api-Key"}))
		var np networkingv1.NetworkPolicy
		Eventually(func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: egressName + "-egress"}, &np)
		}).Should(Succeed())
		internet := np.Spec.Egress[len(np.Spec.Egress)-1]
		Expect(internet.Ports).To(HaveLen(1))
		Expect(internet.Ports[0].Port.IntVal).To(Equal(int32(8443)))
		Expect(internet.To).To(ContainElement(HaveField("IPBlock.CIDR", "10.20.0.0/16")))

		gw.Status = appsv1.DeploymentStatus{ObservedGeneration: gw.Generation, Replicas: 2, UpdatedReplicas: 2,
			ReadyReplicas: 1, AvailableReplicas: 1}
		Expect(k8sClient.Status().Update(ctx, gw)).To(Succeed())
		Eventually(func() string { return readyReason(status(ns)()) }).Should(Equal("True/Ready"))
		Expect(status(ns)().Address).To(Equal("http://" + egressName + "." + ns + ".svc/toolproviders/github"))

		// The agent's gate calls the gateway with a token for it; the credential never reaches the agent Pod.
		user := mcpAgent(false)
		user.Namespace = ns
		Expect(k8sClient.Create(ctx, user)).To(Succeed())
		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		sources := deploymentOf(ns)().Spec.Template.Spec.Volumes[0].Projected.Sources
		Expect(sources).To(ContainElement(HaveField("ServiceAccountToken", HaveField("Audience", gate.EgressAudience(ns)))))
		Expect(sources).NotTo(ContainElement(HaveField("Secret", Not(BeNil()))))
		var cfg corev1.ConfigMap
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: configMapRef(deploymentOf(ns)())}, &cfg)).To(Succeed())
		Expect(cfg.Data["gate.json"]).To(ContainSubstring(`"url": "http://` + egressName + "." + ns + `.svc/toolproviders/github"`))
		var role rbacv1.Role
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: egressName}, &role)).To(Succeed())
		Expect(role.Rules).To(ContainElement(HaveField("Resources", []string{"agentpolicies"})), "the gateway enforces egress rules")

		// An egress rule that does not allow the host: Soft reports it, Hard suspends the Agent.
		suspended := func() string {
			var cm corev1.ConfigMap
			var f gate.PolicyFile
			if k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: user.Name + "-policy"}, &cm) == nil {
				_ = json.Unmarshal([]byte(cm.Data["policy.json"]), &f)
			}
			return f.Suspended
		}
		pol := &crewkubev1beta1.AgentPolicy{Name: "hosts", Namespace: ns, Spec: crewkubev1beta1.AgentPolicySpec{
			Egress: &crewkubev1beta1.EgressRule{Enforcement: crewkubev1beta1.EnforcementSoft, AllowedHosts: []string{"*.example.org"}}}}
		Expect(k8sClient.Create(ctx, pol)).To(Succeed())
		Eventually(condition(ns, condPolicyCompliant)).Should(hasReason(metav1.ConditionFalse, reasonPolicyViolation))
		Consistently(suspended, "300ms").Should(BeEmpty())
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pol), pol); err != nil {
				return err
			}
			pol.Spec.Egress.Enforcement = crewkubev1beta1.EnforcementHard
			return k8sClient.Update(ctx, pol)
		}).Should(Succeed())
		Eventually(suspended).Should(ContainSubstring("egress rule, spec.tools[0]"))
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(pol), pol); err != nil {
				return err
			}
			pol.Spec.Egress.AllowedHosts = []string{"*.example.com"}
			return k8sClient.Update(ctx, pol)
		}).Should(Succeed())
		Eventually(suspended).Should(BeEmpty())
		Eventually(condition(ns, condPolicyCompliant)).Should(hasReason(metav1.ConditionTrue, "Compliant"))

		Expect(k8sClient.Delete(ctx, p)).To(Succeed())
		Eventually(egress).Should(BeNil())
	})
})
