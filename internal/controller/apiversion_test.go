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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

// v1beta1 replaces v1alpha1 without conversion (0001 §9): the CRDs serve no v1alpha1, so an object
// of an earlier internal release is refused until it is reapplied with the new apiVersion.
var _ = Describe("API version", func() {
	It("refuses crewkube.com/v1alpha1 and accepts crewkube.com/v1beta1", func() {
		ns := newNamespace()
		agent := func(version string) *unstructured.Unstructured {
			return &unstructured.Unstructured{Object: map[string]any{
				"apiVersion": "crewkube.com/" + version, "kind": "Agent",
				"metadata": map[string]any{"name": "old", "namespace": ns},
				"spec":     map[string]any{"instructions": "x", "model": map[string]any{"provider": "p", "name": "m"}},
			}}
		}
		Expect(meta.IsNoMatchError(k8sClient.Create(ctx, agent("v1alpha1")))).To(BeTrue())
		Expect(k8sClient.Create(ctx, agent("v1beta1"))).To(Succeed())
	})

	// An Agent's Services are named <name> and <name>-pods, so its name is a DNS label of at most 58.
	It("refuses Agent names that its Services cannot carry", func() {
		ns := newNamespace()
		named := func(name string) *crewkubev1beta1.Agent {
			a := agent(ns)
			a.Name = name
			return a
		}
		Expect(k8sClient.Create(ctx, named(strings.Repeat("a", 58)))).To(Succeed())
		for _, name := range []string{strings.Repeat("a", 59), "1agent"} {
			err := k8sClient.Create(ctx, named(name))
			Expect(err).To(MatchError(ContainSubstring("an Agent name is a DNS label")), name)
		}
	})
})
