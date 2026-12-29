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
	"slices"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

const ticketInput = `{"type":"object","required":["ticket"],"properties":{"ticket":{"type":"string"}}}`

// contractVersion is a v1 with the given input schema.
func contractVersion(input string) crewkubev1beta1.ContractVersion {
	return crewkubev1beta1.ContractVersion{Version: "v1", InputSchema: apiextensionsv1.JSON{Raw: []byte(input)},
		OutputSchema: &apiextensionsv1.JSON{Raw: []byte(`{"type":"object","properties":{"answer":{"type":"string"}}}`)}}
}

var _ = Describe("InterfaceContracts", func() {
	contractOf := func(ns string) func() *crewkubev1beta1.InterfaceContract {
		return func() *crewkubev1beta1.InterfaceContract {
			var c crewkubev1beta1.InterfaceContract
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "answer-ticket"}, &c); err != nil ||
				c.Status.ObservedGeneration != c.Generation {
				return nil
			}
			return &c
		}
	}
	implementations := func(ns string) func() []crewkubev1beta1.ContractImplementation {
		return func() []crewkubev1beta1.ContractImplementation {
			if c := contractOf(ns)(); c != nil {
				return c.Status.Implementations
			}
			return nil
		}
	}

	It("gives an interface the contract's schemas and refuses an incompatible edit of a contract version", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Spec.Callers = nil
		a.Spec.Interfaces = []crewkubev1beta1.Interface{{Name: "answer", Version: "v1", Contract: "answer-ticket",
			AllowedCallers: []crewkubev1beta1.Caller{{ServiceAccount: "frontend"}}}}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "ContractNotFound"))

		c := &crewkubev1beta1.InterfaceContract{Namespace: ns, Name: "answer-ticket",
			Spec: crewkubev1beta1.InterfaceContractSpec{Description: "Answer a support ticket.",
				Versions: []crewkubev1beta1.ContractVersion{contractVersion(ticketInput)}}}
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionTrue, "Resolved"))
		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		markAvailable(ns)
		Eventually(implementations(ns)).Should(Equal([]crewkubev1beta1.ContractImplementation{
			{Version: "v1", Agents: []string{"helper"}}}))
		Expect(meta.IsStatusConditionTrue(contractOf(ns)().Status.Conditions, condReady)).To(BeTrue())
		good := configMapRef(deploymentOf(ns)())

		// A new required input field breaks the callers of v1: the Agent keeps what it applied.
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(c), c); err != nil {
				return err
			}
			c.Spec.Versions[0] = contractVersion(
				`{"type":"object","required":["ticket","priority"],"properties":{"ticket":{"type":"string"},"priority":{"type":"string"}}}`)
			return k8sClient.Update(ctx, c)
		}).Should(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "IncompatibleInterfaceChange"))
		Eventually(implementations(ns)).Should(Equal([]crewkubev1beta1.ContractImplementation{
			{Version: "v1", Agents: []string{"helper"}, Incompatible: []string{"helper"}}}))
		Expect(configMapRef(deploymentOf(ns)())).To(Equal(good))

		// A version the contract does not have.
		updateAgent(a, func(a *crewkubev1beta1.Agent) { a.Spec.Interfaces[0].Version = "v2" })
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, "ContractVersionMissing"))
	})

	It("gives a service tool the contract's schemas; a decision contract is for agents only", func() {
		ns := newNamespace()
		decision := crewkubev1beta1.ContractVersion{Version: "v2", InputSchema: apiextensionsv1.JSON{Raw: []byte(ticketInput)},
			Decision: &crewkubev1beta1.ContractDecision{Options: map[string]string{"yes": "Yes", "no": "No"}}}
		Expect(k8sClient.Create(ctx, &crewkubev1beta1.InterfaceContract{Namespace: ns, Name: "answer-ticket",
			Spec: crewkubev1beta1.InterfaceContractSpec{
				Versions: []crewkubev1beta1.ContractVersion{contractVersion(ticketInput), decision}}})).To(Succeed())
		a := toolAgent()
		a.Namespace = ns
		svc := a.Spec.Tools[1].Target.Service
		svc.InputSchema, svc.Contract = apiextensionsv1.JSON{}, &crewkubev1beta1.ContractRef{Name: "answer-ticket", Version: "v1"}

		resolved, err := withContracts(ctx, k8sClient, a)
		Expect(err).NotTo(HaveOccurred())
		Expect(resolved.Spec.Tools[1].Target.Service.InputSchema.Raw).To(MatchJSON(ticketInput))
		Expect(resolved.Spec.Tools[1].Target.Service.OutputSchema).NotTo(BeNil())
		Expect(svc.InputSchema.Raw).To(BeNil(), "the Agent itself is not changed")

		for version, reason := range map[string]string{"v2": "InvalidTool", "v3": "ContractVersionMissing"} {
			svc.Contract.Version = version
			_, err = withContracts(ctx, k8sClient, a)
			Expect(err).To(MatchError(ContainSubstring("tool lookupOrder")))
			Expect(err.(*invalidSpec).reason).To(Equal(reason))
		}
	})

	It("reports a contract whose schema does not compile", func() {
		ns := newNamespace()
		c := &crewkubev1beta1.InterfaceContract{Namespace: ns, Name: "answer-ticket",
			Spec: crewkubev1beta1.InterfaceContractSpec{
				Versions: []crewkubev1beta1.ContractVersion{contractVersion(`{"type":"nope"}`)}}}
		Expect(k8sClient.Create(ctx, c)).To(Succeed())
		Eventually(func() string {
			if c := contractOf(ns)(); c != nil {
				if r := meta.FindStatusCondition(c.Status.Conditions, condReady); r != nil {
					return r.Reason
				}
			}
			return ""
		}).Should(Equal("InvalidSchema"))
	})

	It("refuses an interface with both a contract and inline schemas", func() {
		a := agent(newNamespace())
		a.Spec.Callers = nil
		a.Spec.Interfaces = []crewkubev1beta1.Interface{{Name: "answer", Version: "v1", Contract: "answer-ticket",
			InputSchema: apiextensionsv1.JSON{Raw: []byte(ticketInput)}}}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("exactly one of contract or inputSchema")))
		a.Spec.Interfaces = []crewkubev1beta1.Interface{{Name: "answer", Version: "v1"}}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("exactly one of contract or inputSchema")))
	})
})

func TestImplementationsSortedByName(t *testing.T) {
	c := &crewkubev1beta1.InterfaceContract{Name: "answer-ticket",
		Spec: crewkubev1beta1.InterfaceContractSpec{Versions: []crewkubev1beta1.ContractVersion{contractVersion(ticketInput)}}}
	agents := make([]crewkubev1beta1.Agent, 0, 3)
	for _, name := range []string{"b", "c", "a"} {
		a := crewkubev1beta1.Agent{Name: name}
		a.Spec.Interfaces = []crewkubev1beta1.Interface{{Name: "answer", Version: "v1", Contract: c.Name}}
		agents = append(agents, a)
	}
	if got := implementations(c, agents)[0].Agents; !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Errorf("implementations: %v", got)
	}
}
