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

// Acceptance rows Peer unavailable and Budgets (0001 §13); parallel child calls are covered by the
// gate's component tests, as nano calls tools one at a time.
var _ = Describe("Tools", Ordered, Label("tools"), func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/tools.yaml"))
		Expect(err).NotTo(HaveOccurred())
		for _, name := range []string{"ping", "pong", "front", "chief", "worker"} {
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

	It("Budgets: a call tree that exceeds the root budget fails with BudgetExceeded", func() {
		call := func(name string) (string, string) {
			return post(name, "http://chief/v1/interfaces/ask/v1", callerToken())
		}
		status, body := call("call-budget-fits")
		Expect(status).To(Equal("200"), body)
		Expect(kubectl("logs", "deployment/worker", "-c", "crewkube-gate")).To(MatchRegexp(`"msg":"audit".*"status":200`))

		kubectl("patch", "agent", "chief", "--type=merge", "-p", `{"spec":{"limits":{"budget":{"maxModelCalls":2}}}}`)
		Eventually(func() string { status, body = call("call-budget-exceeded"); return status }, "2m", "5s").Should(Equal("422"))
		Expect(body).To(ContainSubstring("a peer agent used up its share"))
		Expect(kubectl("logs", "deployment/worker", "-c", "crewkube-gate")).To(ContainSubstring(`"code":"BudgetExceeded"`))

		kubectl("patch", "agent", "chief", "--type=merge", "-p", `{"spec":{"limits":{"budget":{"maxModelCalls":4,"maxDelegationDepth":0}}}}`)
		Eventually(func() string { status, body = call("call-budget-no-depth"); return status + body }, "2m", "5s").
			Should(And(HavePrefix("422"), ContainSubstring("no delegation depth left")))
	})

	It("Budgets: a call tree that exceeds its cost fails with BudgetExceeded", func() {
		call := func(name string) (string, string) {
			return post(name, "http://chief/v1/interfaces/ask/v1", callerToken())
		}
		// Each answer of the priced model costs 0.015; only the cost is limited now.
		generation := func(agent string) string {
			return kubectl("get", "deployment", agent, "-o", "jsonpath={.metadata.generation}")
		}
		before := map[string]string{"worker": generation("worker"), "chief": generation("chief")}
		kubectl("patch", "agent", "worker", "--type=merge", "-p", `{"spec":{"model":{"provider":"priced"}}}`)
		kubectl("patch", "agent", "chief", "--type=merge", "-p",
			`{"spec":{"model":{"provider":"priced"},"limits":{"budget":{"maxModelCalls":null,"maxDelegationDepth":null,"maxCost":"0.1"}}}}`)
		// A call before both rollouts finished would reach an old Pod on the unpriced model.
		for agent, gen := range before {
			Eventually(func() string { return generation(agent) }, "2m", "2s").ShouldNot(Equal(gen))
			kubectl("rollout", "status", "deployment/"+agent, "--timeout=3m")
		}
		gateLogs := func(agent string) string {
			return kubectl("logs", "-l", "crewkube.com/agent="+agent, "-c", "crewkube-gate", "--tail=-1")
		}
		var status, body string
		Eventually(func() string { status, body = call("call-cost-fits"); return status }, "2m", "5s").Should(Equal("200"))
		// chief's two answers cost 0.03; worker's answer is in worker's own audit line.
		Eventually(func() string { return gateLogs("chief") }, "30s", "3s").
			Should(MatchRegexp(`"msg":"audit".*"status":200.*"cost":"0.03","currency":"USD"`))
		Expect(gateLogs("worker")).To(MatchRegexp(`"msg":"audit".*"cost":"0.015"`))

		// With 0.015 chief's first answer uses it all: worker's share is 0, and the whole call fails.
		kubectl("patch", "agent", "chief", "--type=merge", "-p", `{"spec":{"limits":{"budget":{"maxCost":"0.015"}}}}`)
		Eventually(func() string { status, body = call("call-cost-exceeded"); return status }, "2m", "5s").Should(Equal("422"))
		Expect(body).To(And(ContainSubstring(`"code":"BudgetExceeded"`), ContainSubstring("a peer agent used up its share")))
	})
})
