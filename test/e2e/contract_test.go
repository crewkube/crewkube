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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const ticketContract = `apiVersion: crewkube.com/v1alpha1
kind: InterfaceContract
metadata:
  name: answer-ticket
  namespace: crewkube-demo
spec:
  description: Answer a support ticket.
  versions:
    - version: v1
      inputSchema: {type: object, required: [ticket], properties: {ticket: {type: string}}}
      outputSchema: {type: object, required: [answer], properties: {answer: {type: string}}}
%s`

func contractAgent(name string, versions ...string) string {
	out := fmt.Sprintf(`apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: %s
  namespace: crewkube-demo
spec:
  instructions: Answer the ticket in one sentence.
  model:
    provider: local
    name: qwen3:0.6b
  interfaces:
`, name)
	for _, v := range versions {
		out += fmt.Sprintf("    - {name: answer, version: %s, contract: answer-ticket, allowedCallers: [{serviceAccount: caller}]}\n", v)
	}
	return out
}

// Acceptance row Contract (0001 §13).
var _ = Describe("Contract", Ordered, func() {
	BeforeAll(deployAgent)
	AfterAll(removeAgent)

	answer := func(name, agent, version, body string) (string, string) {
		return postBody(name, "http://"+agent+"/v1/interfaces/answer/"+version, callerToken(), body)
	}

	It("Contract: two Agents implement one version; neither applies an incompatible edit; a new version works", func() {
		applyStdin(fmt.Sprintf(ticketContract, ""))
		for _, a := range []string{"answer-a", "answer-b"} {
			applyStdin(contractAgent(a, "v1"))
		}
		for _, a := range []string{"answer-a", "answer-b"} {
			waitAgentReady(a)
			status, body := answer("contract-"+a, a, "v1", `{"ticket":"My order is late."}`)
			Expect(status).To(Equal("200"), body)
			Expect(body).To(ContainSubstring(`"answer"`))
		}
		Eventually(func() string {
			return kubectl("get", "interfacecontract", "answer-ticket", "-o", "jsonpath={.status.implementations[0].agents}")
		}, "1m", "2s").Should(Equal(`["answer-a","answer-b"]`))

		// A new required field would break v1's callers: both Agents keep serving what they applied.
		kubectl("patch", "interfacecontract", "answer-ticket", "--type=json",
			`-p=[{"op":"add","path":"/spec/versions/0/inputSchema/required/-","value":"priority"}]`)
		for _, a := range []string{"answer-a", "answer-b"} {
			Eventually(reason("agent", a, "ResolvedRefs"), "1m", "2s").Should(Equal("False/IncompatibleInterfaceChange"))
			status, body := answer("contract-old-"+a, a, "v1", `{"ticket":"My order is late."}`)
			Expect(status).To(Equal("200"), body)
		}
		Eventually(func() string {
			return kubectl("get", "interfacecontract", "answer-ticket", "-o", "jsonpath={.status.implementations[0].incompatible}")
		}, "1m", "2s").Should(Equal(`["answer-a","answer-b"]`))

		// The edit goes to a new version instead.
		applyStdin(fmt.Sprintf(ticketContract, `    - version: v2
      inputSchema: {type: object, required: [ticket, priority], properties: {ticket: {type: string}, priority: {type: string}}}
      outputSchema: {type: object, required: [answer], properties: {answer: {type: string}}}`))
		for _, a := range []string{"answer-a", "answer-b"} {
			applyStdin(contractAgent(a, "v1", "v2"))
		}
		for _, a := range []string{"answer-a", "answer-b"} {
			Eventually(reason("agent", a, "ResolvedRefs"), "1m", "2s").Should(Equal("True/Resolved"))
			waitAgentReady(a)
			status, body := answer("contract-v2-"+a, a, "v2", `{"ticket":"My order is late."}`)
			Expect(status).To(Equal("400"), body) // v2 needs a priority
			status, body = answer("contract-v2-ok-"+a, a, "v2", `{"ticket":"My order is late.","priority":"high"}`)
			Expect(status).To(Equal("200"), body)
		}
	})
})
