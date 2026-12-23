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

// Acceptance row Guardrails (0001 §13).
var _ = Describe("Guardrails", Ordered, Label("tools"), func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/guardrails.yaml"))
		Expect(err).NotTo(HaveOccurred())
		waitAgentReady("guarded")
	})
	AfterAll(removeAgent)

	It("Guardrails: the gate redacts and blocks input, and blocks output, for any runner", func() {
		url := "http://guarded/v1/interfaces/"
		status, body := postBody("guard-redact", url+"ask/v1", callerToken(), `{"prompt":"Mail ada@example.com"}`)
		Expect(status).To(Equal("200"), body)
		Eventually(func() string { return kubectl("logs", "deployment/guarded", "-c", "crewkube-gate") }, "30s", "2s").
			Should(MatchRegexp(`"msg":"audit".*"guardrails":\["input/pii:redact"\]`))
		Expect(kubectl("logs", "deployment/guarded", "-c", "crewkube-gate")).NotTo(ContainSubstring("ada@example.com"))

		status, body = postBody("guard-block", url+"ask/v1", callerToken(), `{"prompt":"This is Forbidden"}`)
		Expect(status).To(Equal("422"), body)
		Expect(body).To(ContainSubstring("GuardrailViolation"))

		status, body = postBody("guard-output", url+"strict/v1", callerToken(), `{}`)
		Expect(status).To(Equal("502"), body)
		Expect(body).To(And(ContainSubstring("OutputBlocked"), Not(ContainSubstring("fake model"))))
	})
})
