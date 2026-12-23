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
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// fakeKubernetesMCP stands in for the Kubernetes MCP server with the tools the troubleshooter uses.
const fakeKubernetesMCP = `[{"op":"replace","path":"/spec/template/spec/containers/0/image",` +
	`"value":"ghcr.io/crewkube/fakemcp:dev"},` +
	`{"op":"replace","path":"/spec/template/spec/containers/0/args","value":["-tools",` +
	`"[{\"name\":\"pods_list_in_namespace\",\"description\":\"List pods.\"},` +
	`{\"name\":\"events_list\",\"description\":\"List events.\"},` +
	`{\"name\":\"pods_log\",\"description\":\"Pod logs.\"}]"]}]`

// The blueprints, applied as their README says, with the fake model as their ModelProvider model.
var _ = Describe("Blueprints", Ordered, func() {
	blueprints := []struct {
		dir, namespace, agent, caller, route, input, want, skill string
		header                                                   string    // an extra request header
		capabilities                                             string    // of the ModelProvider, as JSON
		patch                                                    [2]string // a JSON patch for a Deployment
	}{
		{"hello-agent", "hello-agent", "hello", "app", "ask/v1", `{"prompt":"Say hello"}`, `"text":`, "",
			"", "", [2]string{}},
		{"ticket-triage", "helpdesk", "ticket-triage", "helpdesk", "route/v1",
			`{"subject":"Charged twice","body":"My card was charged twice."}`, `"decision":`, "", "", "", [2]string{}},
		{"pr-review", "pr-review", "pr-review", "ci", "review/v1",
			`{"title":"Add retry","diff":"--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n"}`, `"verdict":`, "review-guidelines",
			"", "", [2]string{}},
		{"supervisor", "supervisor", "supervisor", "app", "ask/v1", `{"prompt":"When do I get my refund?"}`, `"text":`, "",
			"", "", [2]string{}},
		{"document-extraction", "documents", "extractor", "batch", "extract/v1",
			`{"document":"Example Supplies Ltd. Invoice 1001. Total EUR 385.50"}`, `"supplier":`, "", "", "", [2]string{}},
		{"customer-support", "shop", "support", "storefront", "ask/v1", `{"prompt":"Where is my order?"}`, `"text":`, "",
			"Crewkube-User: jane@example.com", "", [2]string{}},
		{"soc-alert-triage", "soc", "alert-triage", "siem", "triage/v1",
			`{"source":"proxy","rule":"Credential","details":"sent AKIAIOSFODNN7EXAMPLE to a paste site"}`,
			`"decision":"suspicious"`, "", "", `,"capabilities":["tokenProbabilities"]`, [2]string{}},
		{"k8s-troubleshooting", "troubleshooting", "troubleshooter", "oncall", "diagnose/v1",
			`{"question":"Why does checkout not start?"}`, `"cause":`, "", "", "",
			[2]string{"kubernetes-mcp", fakeKubernetesMCP}},
	}

	BeforeAll(deployAgent) // the fake model in the demo namespace
	AfterAll(func() {
		for _, b := range blueprints {
			_, _ = utils.Run(exec.Command("kubectl", "delete", "-k", "blueprints/"+b.dir, "--wait", "--timeout=3m"))
		}
		removeAgent()
	})

	for _, b := range blueprints {
		It(fmt.Sprintf("runs %s as written", b.dir), func() {
			// One blueprint at a time: CI's kind node has 2 CPUs for all agents' requests.
			DeferCleanup(func() {
				_, _ = utils.Run(exec.Command("kubectl", "delete", "-k", "blueprints/"+b.dir, "--wait", "--timeout=3m"))
			})
			Eventually(func() error { // the admission webhook may need a moment after the operator is ready
				_, err := utils.Run(exec.Command("kubectl", "apply", "-k", "blueprints/"+b.dir))
				return err
			}, "1m", "3s").Should(Succeed())
			provider := exec.Command("kubectl", "apply", "-n", b.namespace, "-f", "-")
			provider.Stdin = strings.NewReader(`{"apiVersion":"crewkube.com/v1alpha1","kind":"ModelProvider",` +
				`"metadata":{"name":"model"},"spec":{"type":"openai-compatible","url":"http://fakemodel.` + agentNS + `/v1"` +
				b.capabilities + `}}`)
			_, err := utils.Run(provider)
			Expect(err).NotTo(HaveOccurred())
			if b.patch[0] != "" {
				_, err = utils.Run(exec.Command("kubectl", "-n", b.namespace, "patch", "deployment", b.patch[0],
					"--type=json", "-p", b.patch[1]))
				Expect(err).NotTo(HaveOccurred())
			}
			waitAgentReadyIn(b.namespace, b.agent)

			bearer, err := utils.Run(exec.Command("kubectl", "-n", b.namespace, "create", "token", b.caller,
				"--audience", "crewkube.com/"+b.namespace))
			Expect(err).NotTo(HaveOccurred())
			url := fmt.Sprintf("http://%s.%s/v1/interfaces/%s", b.agent, b.namespace, b.route)
			args := []string{"-H", "Content-Type: application/json", "-H", "Authorization: Bearer " + strings.TrimSpace(bearer),
				"-d", b.input}
			if b.header != "" {
				args = append(args, "-H", b.header)
			}
			// 000: nothing answered, as when kindnet has not yet programmed the new Pod's NetworkPolicy.
			var status, body string
			Eventually(func() string {
				status, body = curlAs("call-"+b.dir, "", append(args, url)...)
				return status
			}, "2m", "5s").ShouldNot(Equal("000"))
			if status != "200" { // the suite's failure dump covers only the demo namespace
				logs, _ := utils.Run(exec.Command("kubectl", "-n", b.namespace, "logs", "deployment/"+b.agent,
					"--all-containers", "--prefix", "--tail=100"))
				GinkgoWriter.Println(logs)
				state, _ := utils.Run(exec.Command("kubectl", "-n", b.namespace, "get", "events,rs,pods,agent",
					"-o", "wide"))
				GinkgoWriter.Println(state)
			}
			Expect(status).To(Equal("200"), body)
			Expect(lastLine(body)).To(ContainSubstring(b.want))

			if b.skill != "" { // the fake model loads every skill it is offered
				logs, err := utils.Run(exec.Command("kubectl", "-n", b.namespace, "logs", "deployment/"+b.agent,
					"-c", "crewkube-gate"))
				Expect(err).NotTo(HaveOccurred())
				var audit struct{ SkillsLoaded []string }
				for _, line := range strings.Split(logs, "\n") {
					if strings.Contains(line, `"msg":"audit"`) {
						Expect(json.Unmarshal([]byte(line), &audit)).To(Succeed())
					}
				}
				Expect(audit.SkillsLoaded).To(ConsistOf(b.skill))
			}
		})
	}
})
