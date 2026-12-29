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

const testIssuers = `userIssuers=[{"issuer":"http://issuer.crewkube-demo.svc","audience":"crewkube-test","usernameClaim":"preferred_username"}]`

// Acceptance row Verified user (0001 §13).
var _ = Describe("Verified user", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		err := redeploy("DEPLOY_ARGS=--set-json '" + testIssuers + "'")
		Expect(err).NotTo(HaveOccurred())
		_, err = utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/verified.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/issuer", "--timeout=3m")
		// The operator reads the issuer's keys into every namespace with Agents, again every 30 s until it has them.
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "configmap", "crewkube-user-issuers",
				"-o", "jsonpath={.data.issuers\\.json}"))
			return out
		}, "2m", "3s").Should(ContainSubstring(`"keys"`))
		waitAgentReady("verified")
	})
	AfterAll(func() {
		removeAgent()
		_ = redeploy() // back to no trusted issuers
	})

	userToken := func(name, query string) string {
		status, body := curlAs(name, "", "http://issuer/token?"+query)
		Expect(status).To(Equal("200"), body)
		return lastLine(body) // kubectl run may print a line of its own before the output
	}
	call := func(name string, headers ...string) (string, string) {
		args := []string{"-H", "Authorization: Bearer " + callerToken(), "-H", "Content-Type: application/json",
			"-d", `{"prompt":"Say hello"}`}
		for _, h := range headers {
			args = append(args, "-H", h)
		}
		return curlAs(name, "", append(args, "http://verified/v1/interfaces/ask/v1")...)
	}

	It("Verified user: the gate takes the user from a token it verified; forged, expired, or missing tokens are refused", func() {
		token := userToken("token-alice", "sub=alice&aud=crewkube-test")
		// The kubelet brings the keys into the gate's mounted ConfigMap within about a minute.
		var status, body string
		Eventually(func() string {
			status, body = call("verified-ok", "Crewkube-User-Token: "+token)
			return status
		}, "2m", "5s").Should(Equal("200"), func() string { return body })
		logs := kubectl("logs", "deploy/verified", "-c", "crewkube-gate")
		Expect(logs).To(ContainSubstring(`"code":"OK"`))

		// A changed signature, another audience, an expired token, and no token at all.
		forged := token[:len(token)-4] + "AAAA"
		for name, header := range map[string]string{
			"verified-forged":   "Crewkube-User-Token: " + forged,
			"verified-audience": "Crewkube-User-Token: " + userToken("token-other", "sub=alice&aud=other"),
			"verified-expired":  "Crewkube-User-Token: " + userToken("token-expired", "sub=alice&aud=crewkube-test&expired=1"),
		} {
			status, body := call(name, header)
			Expect(status).To(Equal("401"), body)
			Expect(body).To(ContainSubstring("Unauthenticated"))
		}
		status, body = call("verified-missing", "Crewkube-User: alice")
		Expect(status).To(Equal("400"), body)
		Expect(body).To(ContainSubstring("UserContextRequired"))
	})
})
