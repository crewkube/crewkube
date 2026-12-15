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
	"os/exec"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// reason returns an object's condition as "status/reason" once it describes the object's current generation.
func reason(kind, name, condType string) func() string {
	return func() string {
		out, err := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", kind, name, "-o",
			`jsonpath={.metadata.generation}|{.status.conditions[?(@.type=="`+condType+`")].observedGeneration}|`+
				`{.status.conditions[?(@.type=="`+condType+`")].status}/{.status.conditions[?(@.type=="`+condType+`")].reason}`))
		if err != nil {
			return ""
		}
		parts := strings.SplitN(out, "|", 3)
		if len(parts) != 3 || parts[0] != parts[1] {
			return ""
		}
		return parts[2]
	}
}

func message(kind, name, condType string) string {
	return kubectl("get", kind, name, "-o", `jsonpath={.status.conditions[?(@.type=="`+condType+`")].message}`)
}

func configDigest(name string) func() string {
	return func() string { return kubectl("get", "agent", name, "-o", "jsonpath={.status.configDigest}") }
}

// Acceptance rows Skills and Single agent (0001 §13).
var _ = Describe("Skills", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/skills.yaml"))
		Expect(err).NotTo(HaveOccurred())
		waitAgentReady("skilled")
	})
	AfterAll(removeAgent)

	It("lets the built-in runner load a skill from an inline Skill", func() {
		// The curl Pod must not be named like the Service: a Pod resolves its own name to itself.
		status, body := post("call-skilled", "http://skilled/v1/interfaces/ask/v1", token("caller", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		// The fake model calls load_skill and appends what it returned: the skill's instructions and file.
		Expect(body).To(ContainSubstring("Rate the severity with the scale in severity-scale.md."))
		Expect(body).To(ContainSubstring("critical: customer-facing outage or data loss"))
		Expect(kubectl("get", "skill", "incident-triage", "-o", "jsonpath={.status.usedBy}")).To(Equal("1"))
	})

	It("reports an invalid Skill, and the Agent that uses it says why", func() {
		Eventually(reason("skill", "broken", "Ready"), "1m", "2s").Should(Equal("False/InvalidSkill"))
		Eventually(reason("agent", "uses-broken", "ResolvedRefs"), "1m", "2s").Should(Equal("False/SkillNotReady"))
		Expect(kubectl("get", "deployment", "-o", "name")).NotTo(ContainSubstring("uses-broken"))
	})

	It("does not roll out an Agent missing a tool the skill requires, and names the tool", func() {
		Eventually(reason("agent", "needs-tool", "ResolvedRefs"), "1m", "2s").Should(Equal("False/SkillToolMissing"))
		Expect(message("agent", "needs-tool", "ResolvedRefs")).To(ContainSubstring("summarizeLogs"))
		Expect(kubectl("get", "deployment", "-o", "name")).NotTo(ContainSubstring("needs-tool"))
	})

	It("refuses a skill with scripts for the built-in runner unless the Agent sets ignoreScripts", func() {
		Eventually(reason("agent", "scripted", "ResolvedRefs"), "1m", "2s").Should(Equal("False/SkillScriptsUnsupported"))
		kubectl("patch", "agent", "scripted", "--type=json", "-p",
			`[{"op":"add","path":"/spec/skills/0/ignoreScripts","value":true}]`)
		waitAgentReady("scripted")
	})

	It("rolls out only the agents that use a changed skill", func() {
		skilled, hello := configDigest("skilled")(), configDigest("hello")()
		kubectl("patch", "skill", "incident-triage", "--type=merge", "-p",
			`{"spec":{"instructions":"Rate the severity, then recommend a next step."}}`)
		Eventually(configDigest("skilled"), "1m", "2s").ShouldNot(Equal(skilled))
		Consistently(configDigest("hello"), "10s", "2s").Should(Equal(hello))
		kubectl("rollout", "status", "deployment/skilled", "--timeout=3m")
		Eventually(func() string {
			_, body := post("call-skilled-after", "http://skilled/v1/interfaces/ask/v1", token("caller", "crewkube.com/"+agentNS))
			return body
		}, "1m", "5s").Should(ContainSubstring("then recommend a next step"))
	})
})
