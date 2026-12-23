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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/oci"
)

// publish stores a skill artifact in the test registry and returns its digest.
func publish(files map[string][]byte) string {
	manifest, digest, blobs, err := oci.Build(files)
	Expect(err).NotTo(HaveOccurred())
	for d, b := range blobs {
		registryBlobs.Store(d, b)
	}
	registryBlobs.Store(digest, manifest)
	return digest
}

func ociSkillObject(ns, name, reference string) *crewkubev1alpha1.Skill {
	return &crewkubev1alpha1.Skill{
		Namespace: ns, Name: name,
		Spec: crewkubev1alpha1.SkillSpec{Source: &crewkubev1alpha1.SkillSource{OCI: crewkubev1alpha1.OCISkillSource{
			Reference: reference, PlainHTTP: true}}},
	}
}

func skillReady(ns, name string) func() string {
	return func() string {
		var s crewkubev1alpha1.Skill
		if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &s); err != nil {
			return err.Error()
		}
		c := meta.FindStatusCondition(s.Status.Conditions, condReady)
		if c == nil || c.ObservedGeneration != s.Generation {
			return ""
		}
		return string(c.Status) + "/" + c.Reason
	}
}

var _ = Describe("OCI skills", func() {
	It("fetches a pinned skill from a registry inside the cluster and delivers it through an init container", func() {
		ns := newNamespace()
		digest := publish(map[string][]byte{
			"runbook/SKILL.md": []byte("---\nname: runbook\ndescription: Follow the runbook.\n---\n\nSteps.\n"),
			"runbook/ref.md":   []byte("reference"),
		})
		ref := "registry.skills.svc:5000/team/runbook@" + digest

		By("a registry outside the cluster")
		outside := ociSkillObject(ns, "outside", "ghcr.io/team/runbook@"+digest)
		Expect(k8sClient.Create(ctx, outside)).To(Succeed())
		Eventually(skillReady(ns, "outside")).Should(Equal("False/EgressGatewayRequired"))

		By("a pull secret that does not allow the Skill")
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			Namespace: ns, Name: "pull",
			Type: corev1.SecretTypeDockerConfigJson,
			Data: map[string][]byte{corev1.DockerConfigJsonKey: []byte(
				`{"auths":{"registry.skills.svc:5000":{"username":"u","password":"p"}}}`)},
		})).To(Succeed())
		s := ociSkillObject(ns, "runbook", ref)
		s.Spec.Source.OCI.PullSecretRef = &corev1.LocalObjectReference{Name: "pull"}
		Expect(k8sClient.Create(ctx, s)).To(Succeed())
		Eventually(skillReady(ns, "runbook")).Should(Equal("False/SecretNotUsable"))

		By("allowing it: the Secret's change reaches the Skill")
		var secret corev1.Secret
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: ns, Name: "pull"}, &secret)).To(Succeed())
		secret.Annotations = map[string]string{annotationUsableBy: "skill/runbook"}
		Expect(k8sClient.Update(ctx, &secret)).To(Succeed())
		Eventually(skillReady(ns, "runbook")).Should(Equal("True/Ready"))
		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(s), s)).To(Succeed())
		Expect(s.Status.Source).To(Equal("oci"))
		Expect(s.Status.Description).To(Equal("Follow the runbook."))
		Expect(s.Status.Digest).To(Equal(digest))
		Expect(s.Status.Files).To(Equal([]string{"SKILL.md", "ref.md"}))

		By("an Agent that uses it")
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Spec.Skills = []crewkubev1alpha1.SkillRef{{Name: "runbook"}}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(func() string {
			d := deploymentOf(ns)()
			if d == nil || len(d.Spec.Template.Spec.InitContainers) == 0 {
				return ""
			}
			return strings.Join(d.Spec.Template.Spec.InitContainers[0].Args, " ")
		}).Should(And(ContainSubstring(ref), ContainSubstring("/etc/crewkube/pull/pull/config.json")))

		By("a manifest the registry does not have")
		missing := ociSkillObject(ns, "missing", "registry.skills.svc:5000/team/missing@sha256:"+strings.Repeat("0", 64))
		Expect(k8sClient.Create(ctx, missing)).To(Succeed())
		Eventually(skillReady(ns, "missing")).Should(Equal("False/PullFailed"))
	})

	It("refuses a Skill with both inline instructions and a source", func() {
		s := ociSkillObject(newNamespace(), "both", "registry.svc/a@sha256:"+strings.Repeat("a", 64))
		s.Spec.Instructions = "Steps."
		Expect(k8sClient.Create(ctx, s)).NotTo(Succeed())
		inline := ociSkillObject(s.Namespace, "nodesc", "")
		inline.Spec.Source, inline.Spec.Instructions = nil, "Steps."
		Expect(k8sClient.Create(ctx, inline)).NotTo(Succeed())
	})
})
