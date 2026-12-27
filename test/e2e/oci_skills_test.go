//go:build e2e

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
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/internal/oci"
	"github.com/crewkube/crewkube/test/utils"
)

const runbookSkill = "---\nname: runbook\ndescription: Follow the team's runbook for every answer.\n---\n\n" +
	"Start with a greeting.\n"

// Acceptance row OCI skills (0001 §13): a skill from a registry inside the cluster.
var _ = Describe("OCI skills", Ordered, Label("tools"), func() {
	var digest string
	BeforeAll(func() {
		deployAgent()
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/registry.yaml"))
			return err
		}, "2m", "3s").Should(Succeed(), "the Evaluation gating spec may still be deleting the registry's namespace")
		_, err := utils.Run(exec.Command("kubectl", "-n", "skills", "rollout", "status", "deployment/registry",
			"--timeout=3m"))
		Expect(err).NotTo(HaveOccurred())

		By("publishing the skill through a port-forward")
		forward := exec.Command("kubectl", "-n", "skills", "port-forward", "service/registry", "15000:5000")
		Expect(forward.Start()).To(Succeed())
		DeferCleanup(func() { _ = forward.Process.Kill() })
		Eventually(func() error {
			digest, err = oci.Push(context.Background(), &http.Client{Timeout: 10 * time.Second}, "http://127.0.0.1:15000",
				"team/runbook", map[string][]byte{"runbook/SKILL.md": []byte(runbookSkill), "runbook/ref.md": []byte("ref")})
			return err
		}, "1m", "2s").Should(Succeed())
	})
	AfterAll(func() {
		_, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "delete", "agent", "oci-agent", "--ignore-not-found"))
		_, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "delete", "skill", "runbook", "--ignore-not-found"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "-f", "test/e2e/testdata/registry.yaml", "--wait=false"))
		removeAgent()
	})

	It("OCI skills: an agent loads a pinned skill from a registry in the cluster; the revision has its digest", func() {
		apply := exec.Command("kubectl", "apply", "-f", "-")
		apply.Stdin = strings.NewReader(fmt.Sprintf(`apiVersion: crewkube.com/v1alpha1
kind: Skill
metadata:
  name: runbook
  namespace: %[1]s
spec:
  source:
    oci:
      reference: registry.skills.svc:5000/team/runbook@%[2]s
      plainHTTP: true
---
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: oci-agent
  namespace: %[1]s
spec:
  instructions: Answer in one sentence.
  model:
    provider: local
    name: qwen3:0.6b
  skills:
    - name: runbook
  callers:
    - serviceAccount: caller
`, agentNS, digest))
		_, err := utils.Run(apply)
		Expect(err).NotTo(HaveOccurred())
		Eventually(reason("skill", "runbook", "Ready"), "1m", "2s").Should(Equal("True/Ready"))
		Expect(kubectl("get", "skill", "runbook", "-o", "jsonpath={.status.description}")).
			To(Equal("Follow the team's runbook for every answer."))
		waitAgentReady("oci-agent")

		status, body := post("call-oci-skill", "http://oci-agent/v1/interfaces/ask/v1", callerToken())
		Expect(status).To(Equal("200"), body)
		Expect(kubectl("logs", "deployment/oci-agent", "-c", "crewkube-gate")).
			To(ContainSubstring(`"skillsLoaded":["runbook"]`))
		Expect(kubectl("logs", "deployment/oci-agent", "-c", "fetch-skills")).To(ContainSubstring(`"skills fetched"`))
		Expect(kubectl("get", "controllerrevision", "-l", "crewkube.com/agent=oci-agent", "-o", "jsonpath={.items[*].data}")).
			To(ContainSubstring(digest))
	})
})
