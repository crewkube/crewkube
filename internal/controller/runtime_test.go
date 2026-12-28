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
	nodev1 "k8s.io/api/node/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

func TestRuntimeRule(t *testing.T) {
	p := &crewkubev1alpha1.AgentPolicy{Spec: crewkubev1alpha1.AgentPolicySpec{Runtime: &crewkubev1alpha1.RuntimeRule{
		Enforcement: crewkubev1alpha1.EnforcementHard, RuntimeClassNames: []string{"gvisor"}}}}
	a := testAgent()
	if v := policyViolations(p, a, nil, nil); len(v) != 1 || v[0].Rule != ruleRuntime || v[0].Field != "spec.workload.runtimeClassName" {
		t.Errorf("no RuntimeClass: %+v", v)
	}
	a.Spec.Workload = &crewkubev1alpha1.Workload{RuntimeClassName: "runc"}
	if v := policyViolations(p, a, nil, nil); len(v) != 1 {
		t.Errorf("another RuntimeClass: %+v", v)
	}
	a.Spec.Workload.RuntimeClassName = "gvisor"
	if v := policyViolations(p, a, nil, nil); len(v) != 0 {
		t.Errorf("an allowed RuntimeClass: %+v", v)
	}

	e, err := effectiveConfig(a, testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	if got := podTemplate(e, testCluster).Spec.RuntimeClassName; got == nil || *got != "gvisor" {
		t.Errorf("the Pod runs under %v", got)
	}
	e, _ = effectiveConfig(testAgent(), testProvider(), nil, "r")
	if got := podTemplate(e, testCluster).Spec.RuntimeClassName; got != nil {
		t.Errorf("without one, the Pod runs under %q", *got)
	}
}

var _ = Describe("Sandbox runtimes", func() {
	It("holds an Agent back until its RuntimeClass exists", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		name := "sandbox-" + ns
		a.Spec.Workload = &crewkubev1alpha1.Workload{RuntimeClassName: name}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, reasonRuntimeClassNotFound))
		Expect(deploymentOf(ns)()).To(BeNil())

		rc := &nodev1.RuntimeClass{Handler: "runc"}
		rc.Name = name
		Expect(k8sClient.Create(ctx, rc)).To(Succeed())
		DeferCleanup(func() { _ = k8sClient.Delete(ctx, rc) })
		Eventually(func() string {
			if d := deploymentOf(ns)(); d != nil && d.Spec.Template.Spec.RuntimeClassName != nil {
				return *d.Spec.Template.Spec.RuntimeClassName
			}
			return ""
		}).Should(Equal(name))
	})
})
