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
	"encoding/json"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const profiles = `apiVersion: crewkube.com/v1alpha1
kind: AgentProfile
metadata:
  name: small
  namespace: crewkube-demo
spec:
  model:
    provider: local
    name: qwen3:0.6b
  limits:
    concurrency: %d
    budget:
      maxModelCalls: 7
---
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: profiled
  namespace: crewkube-demo
spec:
  profile: small
  instructions: Answer.
  callers:
    - serviceAccount: caller
  limits:
    budget:
      maxModelCalls: 4
`

// Acceptance row Profile (0003 §11).
var _ = Describe("Profiles", Ordered, func() {
	digest := func(agent string) func() string {
		return func() string { return kubectl("get", "agent", agent, "-o", "jsonpath={.status.configDigest}") }
	}
	gateConfig := func() (cfg struct {
		Concurrency int
		Limits      struct{ ModelCalls int }
	}) {
		raw := kubectl("get", "configmap", "profiled-"+digest("profiled")(), "-o", "jsonpath={.data.gate\\.json}")
		Expect(json.Unmarshal([]byte(raw), &cfg)).To(Succeed(), raw)
		return cfg
	}

	BeforeAll(func() {
		deployAgent()
		waitAgentReady("hello")
	})
	AfterAll(func() {
		kubectl("delete", "agent", "profiled", "--ignore-not-found")
		kubectl("delete", "agentprofile", "small", "--ignore-not-found")
		kubectl("delete", "agentpolicies", "--all")
		removeAgent()
	})

	It("Profile: an Agent gets its profile's model and limits, its own value wins, a policy ceiling caps both, "+
		"and a profile change rolls out only its Agents", func() {
		applyStdin(fmt.Sprintf(profiles, 3))
		waitAgentReady("profiled")
		status, body := postBody("profile-call", "http://profiled/v1/interfaces/ask/v1", callerToken(), `{"prompt":"hi"}`)
		Expect(status).To(Equal("200"), body)
		cfg := gateConfig()
		Expect(cfg.Concurrency).To(Equal(3), "concurrency from the profile")
		Expect(cfg.Limits.ModelCalls).To(Equal(4), "the Agent's own maxModelCalls wins over the profile's 7")
		Expect(kubectl("get", "agentprofile", "small", "-o", "jsonpath={.status.usedBy}")).To(Equal("1"))

		hello, before := digest("hello")(), digest("profiled")()
		applyStdin(fmt.Sprintf(profiles, 5))
		Eventually(digest("profiled"), "1m", "2s").ShouldNot(Equal(before))
		Expect(digest("hello")()).To(Equal(hello), "an Agent without the profile does not roll out")

		applyStdin(policy("ceiling", `  limits:
    enforcement: Soft
    budget:
      maxModelCalls: 2
`))
		Eventually(func() string {
			return kubectl("get", "agent", "profiled", "-o", `jsonpath={.status.conditions[?(@.type=="PolicyCompliant")].message}`)
		}, "1m", "2s").Should(Equal("AgentPolicy ceiling: limits rule, spec.limits.budget.maxModelCalls"))
	})
})
