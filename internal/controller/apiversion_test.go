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
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
})
