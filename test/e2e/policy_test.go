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

// policy is an AgentPolicy covering hello; rules is its spec without agentSelector.
func policy(name, rules string) string {
	return fmt.Sprintf(`apiVersion: crewkube.com/v1alpha1
kind: AgentPolicy
metadata:
  name: %s
  namespace: crewkube-demo
spec:
%s`, name, rules)
}

// Acceptance rows Policy violation, Policy tightening, and Policy merge (0001 §13).
var _ = Describe("Policies", Ordered, func() {
	hello := "http://hello/v1/interfaces/ask/v1"
	ask := func(name, prompt string) (string, string) {
		return postBody(name, hello, callerToken(), `{"prompt":"`+prompt+`"}`)
	}
	digest := func() string { return kubectl("get", "agent", "hello", "-o", "jsonpath={.status.configDigest}") }
	compliant := func() string {
		return kubectl("get", "agent", "hello", "-o",
			`jsonpath={.status.conditions[?(@.type=="PolicyCompliant")].status}/{.status.conditions[?(@.type=="PolicyCompliant")].message}`)
	}
	pod := func() string {
		return kubectl("get", "pods", "-l", "crewkube.com/agent=hello", "-o",
			`jsonpath={range .items[*]}{.metadata.name}:{.status.containerStatuses[*].restartCount}{" "}{end}`)
	}

	BeforeAll(func() {
		deployAgent()
		waitAgentReady("hello")
	})
	AfterEach(func() { kubectl("delete", "agentpolicies", "--all") })
	AfterAll(removeAgent)

	It("Policy violation: a Hard rule keeps an Agent change from rolling out; Soft lets it", func() {
		applyStdin(policy("models", `  models:
    enforcement: Hard
    allowed:
      - provider: local
        name: qwen3:0.6b
`))
		Eventually(compliant, "1m", "2s").Should(HavePrefix("True/"))
		before := digest()

		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"model":{"name":"qwen3:4b"}}}`)
		Eventually(compliant, "1m", "2s").Should(Equal("False/AgentPolicy models: models rule, spec.model"))
		Consistently(digest, "10s", "2s").Should(Equal(before))
		status, body := ask("policy-old", "hi")
		Expect(status).To(Equal("200"), body) // the previous revision keeps serving

		kubectl("patch", "agentpolicy", "models", "--type=merge", "-p", `{"spec":{"models":{"enforcement":"Soft"}}}`)
		Eventually(digest, "1m", "2s").ShouldNot(Equal(before))
		Expect(compliant()).To(HavePrefix("False/"))
		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"model":{"name":"qwen3:0.6b"}}}`)
		waitAgentReady("hello")
	})

	It("Policy tightening: a required guardrail and a suspension reach the running agent without a restart", func() {
		// The previous spec's rollout may still be ending: start from a single Pod.
		Eventually(pod, "2m", "2s").Should(MatchRegexp(`^\S+:0 0 $`))
		pods, before := pod(), digest()
		status, body := ask("tighten-before", "a forbidden word")
		Expect(status).To(Equal("200"), body)

		applyStdin(policy("guarded", `  guardrails:
    input:
      - check: denylist
        words: [forbidden]
`))
		// The kubelet refreshes the mounted file, the gate re-reads it every 10 s.
		Eventually(func() string { s, _ := ask("tighten-guard", "a forbidden word"); return s }, "3m", "5s").Should(Equal("422"))

		applyStdin(policy("models", `  models:
    enforcement: Hard
    allowed:
      - provider: other
`))
		Eventually(func() string { s, _ := ask("tighten-suspend", "hi"); return s }, "3m", "5s").Should(Equal("503"))
		_, body = ask("tighten-suspended", "hi")
		Expect(body).To(ContainSubstring("PolicyViolation"))
		Expect(pod()).To(Equal(pods), "no Pod restarted")
		Expect(digest()).To(Equal(before), "no rollout")

		kubectl("delete", "agentpolicy", "models", "guarded")
		Eventually(func() string { s, _ := ask("tighten-after", "a forbidden word"); return s }, "3m", "5s").Should(Equal("200"))
	})

	It("Sandbox runtimes: a policy requires a RuntimeClass; a missing one holds the rollout until it exists", func() {
		const rc = "crewkube-e2e-sandbox"
		DeferCleanup(func() { kubectl("delete", "runtimeclass", rc, "--ignore-not-found") })
		runtimeClass := func() string {
			return kubectl("get", "deployment", "hello", "-o", "jsonpath={.spec.template.spec.runtimeClassName}")
		}
		applyStdin(policy("sandbox", `  runtime:
    enforcement: Soft
    runtimeClassNames: [`+rc+`]
`))
		Eventually(compliant, "1m", "2s").Should(Equal("False/AgentPolicy sandbox: runtime rule, spec.workload.runtimeClassName"))

		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"workload":{"runtimeClassName":"`+rc+`"}}}`)
		Eventually(func() string {
			return kubectl("get", "agent", "hello", "-o", `jsonpath={.status.conditions[?(@.type=="ResolvedRefs")].reason}`)
		}, "1m", "2s").Should(Equal("RuntimeClassNotFound"))
		Expect(runtimeClass()).To(BeEmpty())
		status, body := ask("sandbox-old", "hi")
		Expect(status).To(Equal("200"), body) // the previous revision keeps serving

		// kind's containerd has the runc handler; a real cluster names gVisor's runsc or Kata's here.
		applyStdin(`apiVersion: node.k8s.io/v1
kind: RuntimeClass
metadata:
  name: ` + rc + `
handler: runc
`)
		Eventually(runtimeClass, "1m", "2s").Should(Equal(rc))
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		waitAgentReady("hello")
		Expect(kubectl("get", "pods", "-l", "crewkube.com/agent=hello", "-o", "jsonpath={.items[*].spec.runtimeClassName}")).
			To(MatchRegexp(`^(` + rc + ` ?)+$`))
		Expect(compliant()).To(HavePrefix("True/"))
		status, body = ask("sandbox-new", "hi")
		Expect(status).To(Equal("200"), body)

		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"workload":{"runtimeClassName":null}}}`)
		Eventually(runtimeClass, "1m", "2s").Should(BeEmpty())
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		waitAgentReady("hello")
	})

	It("Policy merge: the lowest ceilings, the allowlists' intersection, and the guardrails' union", func() {
		applyStdin(policy("team", `  models:
    enforcement: Hard
    allowed:
      - provider: local
  limits:
    enforcement: Soft
    budget:
      maxModelCalls: 20
      maxToolCalls: 5
  guardrails:
    input:
      - check: denylist
        words: [secretword]
`))
		applyStdin(policy("platform", `  models:
    enforcement: Soft
    allowed:
      - provider: local
        name: qwen3:0.6b
  limits:
    enforcement: Hard
    budget:
      maxModelCalls: 10
      maxDuration: 30s
  guardrails:
    input:
      - check: denylist
        words: [forbidden]
`))
		Eventually(func() string {
			return kubectl("get", "agent", "hello", "-o",
				`jsonpath={.status.policies}|{.status.effectiveBudget.maxModelCalls}|{.status.effectiveBudget.maxToolCalls}|{.status.effectiveBudget.maxDuration}`)
		}, "1m", "2s").Should(Equal(`["platform","team"]|10|5|30s`))
		Expect(compliant()).To(HavePrefix("True/"))
		for _, word := range []string{"secretword", "forbidden"} {
			Eventually(func() string { s, _ := ask("merge-"+word, "a "+word); return s }, "3m", "5s").Should(Equal("422"))
		}
		Expect(kubectl("get", "agentpolicy", "platform", "-o", "jsonpath={.status.matchedAgents}")).To(Equal("1"))
	})
})
