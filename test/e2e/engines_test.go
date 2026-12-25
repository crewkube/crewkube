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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// argoInstall is the Argo Workflows release the External engine and Flow engines rows run against.
const argoInstall = "https://github.com/argoproj/argo-workflows/releases/download/v4.1.8/install.yaml"

// installArgo installs Argo Workflows for one test and waits for its controller.
func installArgo() {
	_, _ = utils.Run(exec.Command("kubectl", "create", "namespace", "argo"))
	_, err := utils.Run(exec.Command("kubectl", "apply", "--server-side", "-n", "argo", "-f", argoInstall))
	Expect(err).NotTo(HaveOccurred())
	_, err = utils.Run(exec.Command("kubectl", "-n", "argo", "rollout", "status", "deployment/workflow-controller",
		"--timeout=5m"))
	Expect(err).NotTo(HaveOccurred())
}

func removeArgo() {
	_, _ = utils.Run(exec.Command("kubectl", "delete", "-n", "argo", "-f", argoInstall, "--wait", "--timeout=3m"))
	_, _ = utils.Run(exec.Command("kubectl", "delete", "namespace", "argo", "--wait=false"))
}

var _ = Describe("External engine", Ordered, Label("blueprints"), func() {
	BeforeAll(deployAgent) // the fake model in the demo namespace
	AfterAll(func() {
		_, _ = utils.Run(exec.Command("kubectl", "delete", "-f", "blueprints/external-engines/argo/rbac.yaml"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "-k", "blueprints/external-engines", "--wait", "--timeout=3m"))
		removeArgo()
		removeAgent()
	})

	It("an Argo workflow calls an agent interface directly", func() {
		installArgo()
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-k", "blueprints/external-engines"))
			return err
		}, "1m", "3s").Should(Succeed())
		provider := exec.Command("kubectl", "apply", "-n", "engines", "-f", "-")
		provider.Stdin = strings.NewReader(`{"apiVersion":"crewkube.com/v1alpha1","kind":"ModelProvider",` +
			`"metadata":{"name":"model"},"spec":{"type":"openai-compatible","url":"http://fakemodel.` + agentNS + `/v1"}}`)
		_, err := utils.Run(provider)
		Expect(err).NotTo(HaveOccurred())
		_, err = utils.Run(exec.Command("kubectl", "apply", "-f", "blueprints/external-engines/argo/rbac.yaml"))
		Expect(err).NotTo(HaveOccurred())
		waitAgentReadyIn("engines", "summarizer")

		name, err := utils.Run(exec.Command("kubectl", "create", "-f", "blueprints/external-engines/argo/workflow.yaml",
			"-o", "jsonpath={.metadata.name}"))
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", "engines", "get", "workflow", name,
				"-o", "jsonpath={.status.phase}"))
			return out
		}, "5m", "5s").Should(Equal("Succeeded"))
		logs, err := utils.Run(exec.Command("kubectl", "-n", "engines", "logs",
			"-l", "workflows.argoproj.io/workflow="+name, "-c", "main"))
		Expect(err).NotTo(HaveOccurred())
		Expect(logs).To(ContainSubstring(`"text":`))
	})
})
