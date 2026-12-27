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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/checkpointrunner"
)

// Acceptance row Provider-run tools (0001 §13). hello runs on the test runner, which adds Gemini's
// google_search tool to the model request of a prompt that asks for it.
var _ = Describe("Provider-run tools", Ordered, func() {
	hello := "http://hello/v1/interfaces/ask/v1"
	ask := func(name, prompt string) (string, string) {
		return postBody(name, hello, callerToken(), `{"prompt":"`+prompt+`"}`)
	}
	compliant := func() string {
		return kubectl("get", "agent", "hello", "-o", `jsonpath={.status.conditions[?(@.type=="PolicyCompliant")].message}`)
	}

	BeforeAll(func() {
		deployAgent()
		kubectl("patch", "agent", "hello", "--type=merge", "-p",
			`{"spec":{"runner":{"image":"ghcr.io/crewkube/checkpointrunner:dev"}}}`)
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		waitAgentReady("hello")
	})
	AfterAll(func() {
		kubectl("delete", "agentpolicies", "--all")
		removeAgent()
	})

	It("refuses a provider-run tool the Agent does not list, allows a listed one, and a Hard policy caps the list", func() {
		status, body := ask("server-plain", "hi")
		Expect(status).To(Equal("200"), body)
		status, body = ask("server-refused", checkpointrunner.ServerToolPrompt)
		Expect(status).To(Equal("502"), body)
		Expect(body).To(ContainSubstring("ServerToolNotAllowed"))

		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"model":{"serverTools":["google_search"]}}}`)
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		waitAgentReady("hello")
		// The rollout's old Pod may still answer a call or two.
		Eventually(func() string { s, _ := ask("server-listed", checkpointrunner.ServerToolPrompt); return s }, "1m", "3s").
			Should(Equal("200"))

		applyStdin(policy("server-tools", `  models:
    enforcement: Hard
    serverTools: [google_search]
`))
		Eventually(compliant, "1m", "2s").Should(Equal("covered by AgentPolicy server-tools"))
		before := configDigest("hello")()
		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"model":{"serverTools":["google_search","code_execution"]}}}`)
		Eventually(compliant, "1m", "2s").Should(Equal("AgentPolicy server-tools: models rule, spec.model.serverTools"))
		Consistently(configDigest("hello"), "10s", "2s").Should(Equal(before))
	})
})
