//go:build e2e
// +build e2e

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

package e2e

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// Every Pod the operator generates must pass the restricted Pod Security level, in whatever
// namespace it runs: hardened clusters enforce it everywhere. The test namespaces are not labeled
// (their helper Pods, such as curl and the fake servers, are not CrewKube's), so after each spec
// the Pod templates of every generated workload are dry-run created in a restricted namespace,
// and the API server's own Pod Security admission judges them.
const podSecurityNS = "crewkube-psa-check"

var checkedTemplates = map[[32]byte]bool{}

// setupPodSecurityCheck creates the restricted namespace and proves the check refuses a root Pod.
func setupPodSecurityCheck() {
	_, _ = utils.Run(exec.Command("kubectl", "create", "ns", podSecurityNS))
	_, err := utils.Run(exec.Command("kubectl", "label", "--overwrite", "ns", podSecurityNS,
		"pod-security.kubernetes.io/enforce=restricted", "pod-security.kubernetes.io/enforce-version=latest"))
	Expect(err).NotTo(HaveOccurred())
	// The check itself: a Pod that runs as root must be refused.
	Expect(dryRunPod(map[string]any{"containers": []any{map[string]any{"name": "root", "image": "busybox"}}})).
		To(ContainSubstring("violates PodSecurity"))
}

var _ = AfterEach(func() {
	out, err := utils.Run(exec.Command("kubectl", "get", "deployments,jobs,cronjobs", "-A",
		"-l", "app.kubernetes.io/managed-by=crewkube", "-o", "json"))
	Expect(err).NotTo(HaveOccurred())
	var list struct {
		Items []struct {
			Kind     string `json:"kind"`
			Metadata struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				Template    podTemplate `json:"template"`
				JobTemplate struct {
					Spec struct {
						Template podTemplate `json:"template"`
					} `json:"spec"`
				} `json:"jobTemplate"`
			} `json:"spec"`
		} `json:"items"`
	}
	Expect(json.Unmarshal([]byte(out), &list)).To(Succeed())
	for _, item := range list.Items {
		spec := item.Spec.Template.Spec
		if item.Kind == "CronJob" {
			spec = item.Spec.JobTemplate.Spec.Template.Spec
		}
		raw, _ := json.Marshal(spec)
		key := sha256.Sum256(raw)
		if checkedTemplates[key] {
			continue
		}
		// What admission looks up in the Pod's own namespace; Pod Security does not depend on it.
		for _, field := range []string{"serviceAccountName", "serviceAccount", "runtimeClassName", "priorityClassName"} {
			delete(spec, field)
		}
		Expect(dryRunPod(spec)).NotTo(ContainSubstring("violates PodSecurity"),
			"%s %s/%s does not pass the restricted Pod Security level", item.Kind, item.Metadata.Namespace, item.Metadata.Name)
		checkedTemplates[key] = true
	}
})

type podTemplate struct {
	Spec map[string]any `json:"spec"`
}

// dryRunPod creates a Pod with the spec in the restricted namespace without storing it, and
// returns the API server's answer.
func dryRunPod(spec map[string]any) string {
	pod, _ := json.Marshal(map[string]any{
		"apiVersion": "v1", "kind": "Pod",
		"metadata": map[string]any{"name": "check", "namespace": podSecurityNS},
		"spec":     spec,
	})
	cmd := exec.Command("kubectl", "create", "--dry-run=server", "-o", "name", "-f", "-")
	cmd.Stdin = strings.NewReader(string(pod))
	out, err := utils.Run(cmd)
	if err != nil {
		return fmt.Sprintf("%s %v", out, err)
	}
	return out
}
