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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// The embedding of a memory or knowledge holding records cannot change (0001 §14.4 P8): the API server
// refuses it by status.records, which the operator counts.
var _ = Describe("Embedding lock", func() {
	embedding := func(model string) *crewkubev1alpha1.MemoryEmbedding {
		return &crewkubev1alpha1.MemoryEmbedding{Provider: "embedder", Model: model, Dimensions: 16}
	}
	// records sets status.records, as the operator does after counting; with no store it keeps it.
	records := func(o client.Object, set func(int64), n int64) {
		Expect(retry.RetryOnConflict(retry.DefaultRetry, func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(o), o); err != nil {
				return err
			}
			set(n)
			return k8sClient.Status().Update(ctx, o)
		})).To(Succeed())
	}
	change := func(o client.Object, edit func()) error {
		return retry.RetryOnConflict(retry.DefaultRetry, func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(o), o); err != nil {
				return err
			}
			edit()
			return k8sClient.Update(ctx, o)
		})
	}

	It("refuses an embedding change of a memory or knowledge with records, and allows it while empty", func() {
		ns := newNamespace()
		m := testMemory(crewkubev1alpha1.MemoryRead)
		m.Namespace, m.Spec.Search, m.Spec.Embedding = ns, "vector", embedding("small")
		Expect(k8sClient.Create(ctx, m)).To(Succeed())
		Expect(change(m, func() { m.Spec.Embedding.Model = "large" })).To(Succeed(), "an empty memory")

		records(m, func(n int64) { m.Status.Records = n }, 3)
		err := change(m, func() { m.Spec.Embedding.Model = "other" })
		Expect(err).To(MatchError(ContainSubstring("the embedding cannot change once the memory holds records")))
		Expect(change(m, func() { m.Spec.Embedding, m.Spec.Search = nil, "fulltext" })).NotTo(Succeed(), "nor be removed")
		Expect(change(m, func() { m.Spec.Description = "Still the same records." })).To(Succeed(), "other fields change")

		k := &crewkubev1alpha1.AgentKnowledge{Name: "faq", Namespace: ns, Spec: crewkubev1alpha1.AgentKnowledgeSpec{
			Description: "Support hours.", Search: "vector", Embedding: embedding("small"),
			Editors: []crewkubev1alpha1.KnowledgeEditor{{ServiceAccount: "sync"}},
			Access:  []crewkubev1alpha1.KnowledgeAccess{{AgentSelector: m.Spec.Access[0].AgentSelector}}}}
		Expect(k8sClient.Create(ctx, k)).To(Succeed())
		records(k, func(n int64) { k.Status.Records = n }, 1)
		Expect(change(k, func() { k.Spec.Embedding.Dimensions = 32 })).
			To(MatchError(ContainSubstring("the embedding cannot change once the knowledge holds records")))
	})
})
