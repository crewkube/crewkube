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
	"os/exec"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// codexImage is the Codex runner example (runners/codex), built and loaded by this spec only.
const codexImage = "ghcr.io/crewkube/runner-codex:dev"

// A coding agent runner (v0.5 step 8b): the Codex CLI in Job mode, its tool over the gate's tool route over MCP.
var _ = Describe("Coding runner", Ordered, func() {
	BeforeAll(func() {
		By("building the Codex runner example and loading it into kind")
		_, err := utils.Run(exec.Command("docker", "build", "-f", "runners/codex/Dockerfile", "-t", codexImage, "."))
		Expect(err).NotTo(HaveOccurred())
		Expect(utils.LoadImageToKindClusterWithName(codexImage)).To(Succeed())
		deployAgent()
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/coding.yaml"))
			return err
		}, "1m", "3s").Should(Succeed())
		kubectl("rollout", "status", "deployment/fakemodel-coding", "--timeout=3m")
		kubectl("rollout", "status", "deployment/repo-mcp", "--timeout=3m")
	})
	AfterAll(func() {
		if CurrentSpecReport().Failed() {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "logs", "-l", "batch.kubernetes.io/job-name",
				"--all-containers", "--prefix", "--tail=100"))
			_, _ = GinkgoWriter.Write([]byte("job logs:\n" + out))
		}
		removeAgent()
	})

	It("runs Codex in a Job of its own, which calls the Agent's tool over MCP and answers", func() {
		waitAgentReady("coder")
		id := startRun("coding", "http://coder/v1/interfaces/ask/v1")
		Eventually(runPhase(id), "4m", "2s").Should(Equal("Succeeded"))
		Expect(runTools(id)()).To(ContainSubstring("readFile"), "Codex called the tool through the gate")
		Expect(kubectl("get", "agentrun", id, "-o", "jsonpath={.metadata.annotations.crewkube\\.com/pod}")).
			To(HavePrefix("run-"+id), "the run's own Job ran it")
		// In Job mode the runner is a sidecar: an init container that keeps running (0002 §1).
		Expect(kubectl("get", "job", "run-"+id, "-o",
			"jsonpath={.spec.template.spec.initContainers[?(@.name=='runner')].image}")).To(Equal(codexImage))
	})
})
