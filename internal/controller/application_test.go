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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
)

var _ = Describe("Application and catalog", func() {
	It("reports its members and lists every Agent's interfaces in the catalog", func() {
		ns := newNamespace()
		// The Application first: the order does not matter.
		Expect(k8sClient.Create(ctx, &crewkubev1beta1.Application{Namespace: ns, Name: "shop"})).To(Succeed())
		ready := func() string {
			var app crewkubev1beta1.Application
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "shop"}, &app); err != nil {
				return err.Error()
			}
			c := meta.FindStatusCondition(app.Status.Conditions, condReady)
			if c == nil {
				return ""
			}
			return fmt.Sprintf("%s/%s %s %d", c.Status, c.Reason, strings.Join(app.Status.Agents, ","), app.Status.ReadyAgents)
		}
		Eventually(ready).Should(Equal("False/NoMembers  0"))

		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		member := agent(ns)
		member.Spec.ApplicationRef = &crewkubev1beta1.ApplicationRef{Name: "shop"}
		Expect(k8sClient.Create(ctx, member)).To(Succeed())
		other := agent(ns)
		other.Name = "other"
		Expect(k8sClient.Create(ctx, other)).To(Succeed())
		Eventually(ready).Should(Equal("False/MembersNotReady helper 0"))

		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		markAvailable(ns)
		Eventually(ready).Should(Equal("True/AllReady helper 1"))

		// One catalog ConfigMap per Agent, owned by it: envtest runs no garbage collector, so the
		// owner reference stands for the removal.
		owners := map[string]*crewkubev1beta1.Agent{"helper": member, "other": other}
		catalog := func(agent string) func() string {
			return func() string {
				var cm corev1.ConfigMap
				key := types.NamespacedName{Namespace: ns, Name: gate.CatalogConfigMap(agent)}
				if err := k8sClient.Get(ctx, key, &cm); err != nil || !metav1.IsControlledBy(&cm, owners[agent]) {
					return ""
				}
				return cm.Data[gate.CatalogKey]
			}
		}
		Eventually(catalog("helper")).Should(ContainSubstring(`"x-crewkube-application":"shop"`))
		Eventually(catalog("other")).Should(And(ContainSubstring(`"openapi"`), Not(ContainSubstring("x-crewkube-application"))))

		Expect(k8sClient.Delete(ctx, member)).To(Succeed())
		Eventually(ready).Should(Equal("False/NoMembers  0"))
	})
})
