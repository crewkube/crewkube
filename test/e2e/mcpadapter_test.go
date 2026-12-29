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
	"fmt"
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

const namedIssuers = `userIssuers=[{"name":"login","issuer":"http://issuer.crewkube-demo.svc","audience":"crewkube-test","usernameClaim":"preferred_username"}]`

// Acceptance rows MCP adapter and Outside callers (0001 §13).
// mcpMeta: MCP 2026-07-28 is stateless, so every request names its protocol version and client.
const mcpMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
	`"io.modelcontextprotocol/clientInfo":{"name":"e2e","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}}`

var _ = Describe("MCP adapter", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		err := redeploy("DEPLOY_ARGS=--set-json '" + namedIssuers + "'")
		Expect(err).NotTo(HaveOccurred())
		// After make deploy the webhook may still route to the old operator for a moment.
		Eventually(func() error {
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(outsideYAML)
			_, err := utils.Run(cmd)
			return err
		}, "2m", "5s").Should(Succeed())
		kubectl("rollout", "status", "deployment/issuer", "--timeout=3m")
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "configmap", "crewkube-user-issuers",
				"-o", "jsonpath={.data.issuers\\.json}"))
			return out
		}, "2m", "3s").Should(And(ContainSubstring(`"keys"`), ContainSubstring(`"name":"login"`)))
		waitAgentReady("outside")
	})
	AfterAll(func() {
		removeAgent()
		_ = redeploy() // back to no trusted issuers
	})

	issuerToken := func(name, query string) string {
		status, body := curlAs(name, "", "http://issuer/token?"+query)
		Expect(status).To(Equal("200"), body)
		return lastLine(body)
	}
	// MCP 2026-07-28 names the method (and a tool call's tool) in headers too.
	mcp := func(name, token, body string) (string, string) {
		headers := []string{"-H", "Mcp-Method: tools/list"}
		if strings.Contains(body, `"tools/call"`) {
			headers = []string{"-H", "Mcp-Method: tools/call", "-H", "Mcp-Name: ask_v1"}
		}
		return curlAs(name, "", append(headers, "-H", "Content-Type: application/json", "-H",
			"Accept: application/json, text/event-stream", "-H", "MCP-Protocol-Version: 2026-07-28",
			"-H", "Authorization: Bearer "+token, "-d", body, "http://outside/mcp")...)
	}
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + mcpMeta + `}}`
	const callAsk = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{` + mcpMeta +
		`,"name":"ask_v1","arguments":{"prompt":"Say hello"}}}`
	audience := fmt.Sprintf("crewkube.com/%s/outside", agentNS)

	It("Outside callers: protected resource metadata names the issuer and the audience", func() {
		status, body := curlAs("prm", "", "http://outside/.well-known/oauth-protected-resource")
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`"resource":"` + audience + `"`))
		Expect(body).To(ContainSubstring(`"authorization_servers":["http://issuer.crewkube-demo.svc"]`))
	})

	It("MCP adapter: a caller with an issuer token in an admitted group lists and calls the interfaces as tools", func() {
		token := issuerToken("mcp-token", "sub=alice&groups=support&aud="+audience)
		// The kubelet brings the issuer's keys into the gate's mounted ConfigMap within about a minute.
		var status, body string
		Eventually(func() string {
			status, body = mcp("mcp-list", token, list)
			return status
		}, "2m", "5s").Should(Equal("200"), func() string { return body })
		Expect(body).To(ContainSubstring(`"name":"ask_v1"`))
		status, body = mcp("mcp-call", token, callAsk)
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`"structuredContent"`))
		Expect(body).NotTo(ContainSubstring(`"isError":true`))
		// The caller is a verified user: the audit line names the issuer caller.
		Expect(kubectl("logs", "deploy/outside", "-c", "crewkube-gate")).To(ContainSubstring(`"caller":"issuer:login:alice"`))
	})

	It("Outside callers: a token of another audience is refused, another group sees no tools", func() {
		status, body := mcp("mcp-audience", issuerToken("mcp-other-aud", "sub=alice&groups=support&aud=crewkube-test"), list)
		Expect(status).To(Equal("401"), body)
		status, body = curlAs("mcp-www", "", "-i", "-H", "Content-Type: application/json", "-d", list, "http://outside/mcp")
		Expect(body).To(ContainSubstring(`resource_metadata="http://outside/.well-known/oauth-protected-resource"`), status)
		status, body = mcp("mcp-group", issuerToken("mcp-other-group", "sub=bob&groups=sales&aud="+audience), list)
		Expect(status).To(Equal("200"), body)
		Expect(body).NotTo(ContainSubstring(`"ask_v1"`))
		status, body = postBody("http-group", "http://outside/v1/interfaces/ask/v1",
			issuerToken("http-other-group", "sub=bob&groups=sales&aud="+audience), `{"prompt":"Say hello"}`)
		Expect(status).To(Equal("403"), body)
	})
})

// outsideYAML: the test issuer and an Agent whose interface admits the issuer's users in the group support.
const outsideYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: issuer, namespace: crewkube-demo}
spec:
  selector: {matchLabels: {app: issuer}}
  template:
    metadata: {labels: {app: issuer}}
    spec:
      securityContext: {runAsNonRoot: true, seccompProfile: {type: RuntimeDefault}}
      containers:
        - name: issuer
          image: ghcr.io/crewkube/fakemodel:dev
          args: ["-issuer", "http://issuer.crewkube-demo.svc"]
          resources: {requests: {cpu: 10m}}
          securityContext: {allowPrivilegeEscalation: false, capabilities: {drop: ["ALL"]}}
---
apiVersion: v1
kind: Service
metadata: {name: issuer, namespace: crewkube-demo}
spec:
  selector: {app: issuer}
  ports: [{port: 80, targetPort: 8080}]
---
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata: {name: outside, namespace: crewkube-demo}
spec:
  instructions: Answer in one sentence.
  model: {provider: local, name: qwen3:0.6b}
  interfaces:
    - name: ask
      version: v1
      inputSchema: {type: object, properties: {prompt: {type: string}}, required: [prompt]}
      outputSchema: {type: object, properties: {text: {type: string}}, required: [text]}
      allowedCallers:
        - serviceAccount: caller
        - issuer: {name: login, groups: [support]}
`
