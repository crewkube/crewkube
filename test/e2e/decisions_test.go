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

// Acceptance row Unsure decisions (0001 §13).
var _ = Describe("Decisions", Ordered, Label("tools"), func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/decisions.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/fakemodel-logprobs", "--timeout=3m")
		waitAgentReady("triage-sure")
		waitAgentReady("triage-strict")
	})
	AfterAll(removeAgent)

	It("Unsure decisions: below minConfidence the decision is whenUnsure, which needs token probabilities", func() {
		decide := func(name, agent string) (string, string) {
			return postBody(name, "http://"+agent+"/v1/interfaces/triage/v1", callerToken(), `{"title":"x"}`)
		}
		status, body := decide("decide-sure", "triage-sure")
		Expect(status).To(Equal("200"), body)
		Expect(body).To(And(ContainSubstring(`"decision":"auto-close"`), ContainSubstring(`"unsure":false`),
			MatchRegexp(`"confidence":0\.86`)))

		status, body = decide("decide-strict", "triage-strict")
		Expect(status).To(Equal("200"), body)
		Expect(body).To(And(ContainSubstring(`"decision":"escalate"`), ContainSubstring(`"unsure":true`)))

		By("the decision metric counts the unsure decision under its option")
		ip := strings.TrimSpace(kubectl("get", "pod", "-l", "crewkube.com/agent=triage-strict",
			"--field-selector=status.phase=Running", "-o", "jsonpath={.items[0].status.podIP}"))
		_, _ = utils.Run(exec.Command("kubectl", "create", "ns", "monitoring"))
		Eventually(func() string {
			_, out := curlIn("monitoring", "decision-metrics", "", "http://"+ip+":9090/metrics")
			return out
		}, "1m", "2s").Should(ContainSubstring(`crewkube_decisions_total{decision="escalate",interface="triage",unsure="true",version="v1"} 1`))

		Eventually(reason("agent", "triage-plain", "ResolvedRefs"), "1m", "2s").Should(Equal("False/ConfidenceUnsupported"))
	})
})
