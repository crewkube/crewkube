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

// The v0.1 blueprints, applied as their README says, with the fake model as their ModelProvider model.
var _ = Describe("Blueprints", Ordered, func() {
	blueprints := []struct {
		dir, namespace, agent, caller, route, input, want, skill string
	}{
		{"hello-agent", "hello-agent", "hello", "app", "ask/v1", `{"prompt":"Say hello"}`, `"text":`, ""},
		{"ticket-triage", "helpdesk", "ticket-triage", "helpdesk", "route/v1",
			`{"subject":"Charged twice","body":"My card was charged twice."}`, `"decision":`, ""},
		{"pr-review", "pr-review", "pr-review", "ci", "review/v1",
			`{"title":"Add retry","diff":"--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-x\n+y\n"}`, `"verdict":`, "review-guidelines"},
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
			Eventually(func() error { // the admission webhook may need a moment after the operator is ready
				_, err := utils.Run(exec.Command("kubectl", "apply", "-k", "blueprints/"+b.dir))
				return err
			}, "1m", "3s").Should(Succeed())
			provider := exec.Command("kubectl", "apply", "-n", b.namespace, "-f", "-")
			provider.Stdin = strings.NewReader(`{"apiVersion":"crewkube.com/v1alpha1","kind":"ModelProvider",` +
				`"metadata":{"name":"model"},"spec":{"type":"openai-compatible","url":"http://fakemodel.` + agentNS + `/v1"}}`)
			_, err := utils.Run(provider)
			Expect(err).NotTo(HaveOccurred())
			waitAgentReadyIn(b.namespace, b.agent)

			bearer, err := utils.Run(exec.Command("kubectl", "-n", b.namespace, "create", "token", b.caller,
				"--audience", "crewkube.com/"+b.namespace))
			Expect(err).NotTo(HaveOccurred())
			url := fmt.Sprintf("http://%s.%s/v1/interfaces/%s", b.agent, b.namespace, b.route)
			status, body := postBody("call-"+b.dir, url, strings.TrimSpace(bearer), b.input)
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
