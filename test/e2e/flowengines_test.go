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
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// Acceptance row Flow engines (0001 §13, proposal 0005 §2.4): the same Flow on both engines.
var _ = Describe("Flow engines", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		installArgo()
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/flow.yaml"))
			return err
		}, "1m", "3s").Should(Succeed())
		kubectl("rollout", "status", "deployment/status-page", "--timeout=3m")
		for _, a := range []string{"incident-logs", "incident-metrics", "incident-classify"} {
			waitAgentReady(a)
		}
		// The same Flow, on Argo Workflows.
		var f map[string]any
		Expect(json.Unmarshal([]byte(kubectl("get", "flow", "incident", "-o", "json")), &f)).To(Succeed())
		spec := f["spec"].(map[string]any)
		spec["engine"] = "argo"
		b, _ := json.Marshal(map[string]any{"apiVersion": f["apiVersion"], "kind": "Flow",
			"metadata": map[string]any{"name": "incident-argo", "namespace": agentNS}, "spec": spec})
		applyStdin(string(b))
		for _, name := range []string{"incident", "incident-argo"} {
			Eventually(func() string {
				return kubectl("get", "flow", name, "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].reason}`)
			}, "2m", "2s").Should(Equal("Ready"))
		}
	})
	AfterAll(func() {
		if CurrentSpecReport().Failed() {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "flowrun,workflow", "-o", "yaml"))
			_, _ = fmt.Fprintf(GinkgoWriter, "flow runs and workflows:\n%s", out)
			out, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "logs", "-l", "workflows.argoproj.io/workflow",
				"--all-containers", "--prefix", "--tail=50"))
			_, _ = fmt.Fprintf(GinkgoWriter, "step pods:\n%s", out)
			out, _ = utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "logs", "-l", "control-plane=flow-engine", "--prefix", "--tail=100"))
			_, _ = fmt.Fprintf(GinkgoWriter, "flow engine logs:\n%s", out)
		}
		_, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "delete", "flowrun", "--all", "--wait", "--timeout=3m"))
		_, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "delete", "flow", "incident-argo", "--ignore-not-found"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "--ignore-not-found", "-f", "test/e2e/testdata/flow.yaml"))
		removeArgo()
		removeAgent()
	})

	field := func(run, path string) func() string {
		return func() string { return kubectl("get", "flowrun", run, "-o", "jsonpath={"+path+"}") }
	}
	start := func(flow string) string {
		cmd := exec.Command("kubectl", "-n", agentNS, "create", "-o", "name", "-f", "-")
		cmd.Stdin = strings.NewReader(`{"apiVersion":"crewkube.com/v1beta1","kind":"FlowRun","metadata":{"generateName":"` +
			flow + `-"},"spec":{"flow":"` + flow + `","input":{"id":"INC-5"}}}`)
		out, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
		return strings.TrimPrefix(strings.TrimSpace(out), "flowrun.crewkube.com/")
	}

	It("Flow engines: the same Flow gives the same steps and output on the built-in engine and on Argo Workflows", func() {
		runs := map[string]string{"crewkube": start("incident"), "argo": start("incident-argo")}
		outputs := map[string]string{}
		for engine, run := range runs {
			By("running on " + engine)
			Eventually(field(run, ".status.phase"), "5m", "3s").Should(Equal("AwaitingApproval"), field(run, ".status"))
			_, err := utils.Run(exec.Command("kubectl", "-n", agentNS, "--as", "alice", "patch", "flowrun", run, "--type=merge",
				"-p", `{"spec":{"approvals":[{"step":"approve","decision":"Approve","user":"alice"}]}}`))
			Expect(err).NotTo(HaveOccurred())
			Eventually(field(run, ".status.phase"), "5m", "3s").Should(Equal("Succeeded"), field(run, ".status"))
			Expect(field(run, ".status.steps[*].phase")()).To(Equal("Succeeded Succeeded Succeeded Succeeded Succeeded"))
			Expect(field(run, ".status.steps[3].approvedBy")()).To(Equal("alice"))
			Expect(field(run, ".status.steps[2].revisions[0]")()).NotTo(BeEmpty())
			out, err := base64.StdEncoding.DecodeString(kubectl("get", "secret", run+"-outputs", "-o", "jsonpath={.data.output}"))
			Expect(err).NotTo(HaveOccurred())
			outputs[engine] = string(out)
		}
		Expect(outputs["argo"]).To(Equal(outputs["crewkube"]))
		Expect(outputs["argo"]).To(Equal(`{"approvedBy":"alice","published":true}`))
		Expect(kubectl("get", "workflow", runs["argo"], "-o", "jsonpath={.status.phase}")).To(Equal("Succeeded"))
		logs := kubectl("logs", "deployment/status-page")
		Expect(strings.Count(logs, "report published")).To(Equal(2), logs)
	})
})
