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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// Acceptance rows Peer unavailable and the cycle part of Budgets (0001 §13).
var _ = Describe("Tools", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/tools.yaml"))
		Expect(err).NotTo(HaveOccurred())
		for _, name := range []string{"ping", "pong", "front"} {
			waitAgentReady(name)
		}
	})
	AfterAll(removeAgent)

	It("Peer unavailable: the tool call fails with ToolFailed within the caller's deadline", func() {
		start := time.Now()
		status, body := post("call-peer-down", "http://front/v1/interfaces/ask/v1", callerToken())
		Expect(status).To(Equal("200"), body)
		// The fake model appends the tool result, which is the gate's model-facing error.
		Expect(body).To(ContainSubstring("ToolFailed"))
		Expect(time.Since(start)).To(BeNumerically("<", 30*time.Second))
		Expect(kubectl("logs", "deployment/front", "-c", "crewkube-gate")).To(MatchRegexp(`"msg":"audit".*"toolCalls":1`))
	})

	It("Budgets: a call from ping through pong back to ping fails with CallCycle", func() {
		status, body := post("call-cycle", "http://ping/v1/interfaces/ask/v1", callerToken())
		Expect(status).To(Equal("422"), body)
		Expect(body).To(ContainSubstring(`"code":"CallCycle"`))
	})
})
