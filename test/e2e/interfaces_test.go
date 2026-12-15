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

// get calls url with GET from a Pod in the cluster and returns the status and body.
func get(name, url, bearer string) (string, string) {
	out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "run", name, "--rm", "-i", "--restart=Never",
		"--image="+curlImage, "--", "-s", "--connect-timeout", "5", "--max-time", "60", "-w", "\nSTATUS=%{http_code}\n",
		"-H", "Authorization: Bearer "+bearer, url))
	m := statusLine.FindStringSubmatchIndex(out)
	if m == nil {
		return "", out
	}
	return out[m[2]:m[3]], strings.TrimSpace(out[:m[0]])
}

// resolved returns the reason of triage's ResolvedRefs condition once it describes the current generation.
func resolved() string {
	out, err := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "agent", "triage", "-o",
		`jsonpath={.metadata.generation}/{.status.conditions[?(@.type=="ResolvedRefs")].observedGeneration}/`+
			`{.status.conditions[?(@.type=="ResolvedRefs")].reason}`))
	if err != nil {
		return ""
	}
	parts := strings.SplitN(out, "/", 3)
	if len(parts) != 3 || parts[0] != parts[1] {
		return ""
	}
	return parts[2]
}

func patchTriage(ops string) {
	kubectl("patch", "agent", "triage", "--type=json", "-p", ops)
}

// Acceptance rows Contract and Decisions (0001 §13).
var _ = Describe("Interfaces", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/triage.yaml"))
		Expect(err).NotTo(HaveOccurred())
		waitAgentReady("triage")
	})
	AfterAll(removeAgent)

	It("answers a decision with exactly one of its options", func() {
		status, body := postBody("decide", "http://triage/v1/interfaces/decide/v1",
			token("caller", "crewkube.com/"+agentNS), `{"title":"Disk full on db-1"}`)
		Expect(status).To(Equal("200"), body)
		var out map[string]any
		Expect(json.Unmarshal([]byte(lastLine(body)), &out)).To(Succeed(), body)
		Expect(out["decision"]).To(BeElementOf("escalate", "auto-resolve", "ignore"))
		Expect(out["unsure"]).To(BeFalse())
		Expect(out).To(HaveKey("reason"))

		status, body = postBody("summarize", "http://triage/v1/interfaces/summarize/v1",
			token("caller", "crewkube.com/"+agentNS), `{"title":"Disk full on db-1"}`)
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`"summary":`))
	})

	It("describes every interface version in OpenAPI, the decision's generated schema included", func() {
		status, body := get("openapi", "http://triage/v1/openapi.json", token("caller", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`"/v1/interfaces/summarize/v1"`))
		Expect(body).To(ContainSubstring(`"/v1/interfaces/decide/v1"`))
		Expect(body).To(ContainSubstring(`"enum":["auto-resolve","escalate","ignore"]`))

		status, body = get("discovery", "http://triage/v1/interfaces", token("stranger", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`{"interfaces":[]}`))
	})

	It("refuses incompatible changes to a version and accepts a new version", func() {
		By("making a new input field required in summarize/v1")
		patchTriage(`[{"op":"add","path":"/spec/interfaces/0/inputSchema/required/-","value":"severity"}]`)
		Eventually(resolved, "1m", "2s").Should(Equal("IncompatibleInterfaceChange"))
		Expect(kubectl("get", "agent", "triage", "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].reason}`)).
			To(Equal("LastConfiguration"))

		By("adding an option to decide/v1 instead")
		patchTriage(`[{"op":"remove","path":"/spec/interfaces/0/inputSchema/required/1"},` +
			`{"op":"add","path":"/spec/interfaces/1/decision/options/retry","value":"Try again later"}]`)
		Eventually(resolved, "1m", "2s").Should(Equal("IncompatibleInterfaceChange"))
		Expect(kubectl("get", "agent", "triage", "-o", `jsonpath={.status.conditions[?(@.type=="ResolvedRefs")].message}`)).
			To(ContainSubstring("decide/v1"))

		By("publishing decide/v2 with the new option")
		patchTriage(`[{"op":"remove","path":"/spec/interfaces/1/decision/options/retry"},` +
			`{"op":"add","path":"/spec/interfaces/-","value":{"name":"decide","version":"v2",` +
			`"inputSchema":{"type":"object","required":["title"],"properties":{"title":{"type":"string"}}},` +
			`"decision":{"options":{"escalate":"Now","ignore":"Noise","retry":"Try again later"}},` +
			`"allowedCallers":[{"serviceAccount":"caller"}]}}]`)
		Eventually(resolved, "1m", "2s").Should(Equal("Resolved"))
		Eventually(func() string {
			status, _ := postBody(fmt.Sprintf("decide-v2-%d", GinkgoRandomSeed()%1000),
				"http://triage/v1/interfaces/decide/v2", token("caller", "crewkube.com/"+agentNS), `{"title":"x"}`)
			return status
		}, "3m", "5s").Should(Equal("200"))
	})
})

// lastLine is the response body without kubectl's notices before it.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
