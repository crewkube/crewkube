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
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

const triggered = `apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: scheduled
  namespace: crewkube-demo
spec:
  instructions: Write a one-line report.
  model:
    provider: local
    name: qwen3:0.6b
  callers:
    - trigger: every-minute
---
apiVersion: crewkube.com/v1alpha1
kind: AgentTrigger
metadata:
  name: every-minute
  namespace: crewkube-demo
spec:
  schedule: "* * * * *"
  target:
    agent: scheduled
  input:
    prompt: "${'Report for ' + trigger.scheduledTime}"
---
apiVersion: crewkube.com/v1alpha1
kind: AgentTrigger
metadata:
  name: stranger
  namespace: crewkube-demo
spec:
  schedule: "* * * * *"
  target:
    agent: hello
  input:
    prompt: Hello
`

// Acceptance row Trigger (0001 §13).
var _ = Describe("Trigger", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		applyStdin(triggered)
		waitAgentReady("scheduled")
	})
	AfterAll(removeAgent)

	lastRun := func() string {
		return kubectl("get", "agenttrigger", "every-minute", "-o", "jsonpath={.status.lastRun.status}/{.status.lastRun.id}")
	}

	It("Trigger: calls its interface on schedule; a retried Job returns the same run; a target that does not admit it is reported", func() {
		Eventually(reason("agenttrigger", "every-minute", "Ready"), "1m", "2s").Should(Equal("True/Ready"))
		Eventually(reason("agenttrigger", "stranger", "Ready"), "1m", "2s").Should(Equal("False/CallerNotAllowed"))
		Expect(kubectl("get", "cronjob", "stranger", "-o", "jsonpath={.spec.suspend}")).To(Equal("true"))
		Expect(kubectl("get", "cronjob", "every-minute", "-o", "jsonpath={.spec.concurrencyPolicy}")).To(Equal("Forbid"))

		// The first scheduled call: the run is the trigger's, as its own caller.
		Eventually(lastRun, "3m", "5s").Should(HavePrefix("Succeeded/"))
		id := strings.TrimPrefix(lastRun(), "Succeeded/")
		Expect(kubectl("get", "agentrun", id, "-o", "jsonpath={.spec.caller}")).
			To(Equal("system:serviceaccount:crewkube-demo:trigger-every-minute"))

		// A retried Job for the same scheduled time returns the same run instead of starting another.
		kubectl("patch", "agenttrigger", "every-minute", "--type=merge", "-p", `{"spec":{"suspend":true}}`)
		Eventually(func() string { return kubectl("get", "cronjob", "every-minute", "-o", "jsonpath={.spec.suspend}") }).
			Should(Equal("true"))
		Eventually(func() string { return kubectl("get", "cronjob", "every-minute", "-o", "jsonpath={.status.active}") },
			"2m", "2s").Should(BeEmpty(), "a call started before the suspension ends first")
		job := kubectl("get", "pods", "-l", "crewkube.com/trigger=every-minute", "--field-selector=status.phase=Succeeded",
			"-o", "jsonpath={.items[0].metadata.labels.batch\\.kubernetes\\.io/job-name}")
		Expect(job).NotTo(BeEmpty())
		runs := kubectl("get", "agentruns", "-l", "crewkube.com/agent=scheduled", "-o", "name")
		_, err := utils.Run(exec.Command("kubectl", "-n", agentNS, "delete", "job", job, "--wait"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("create", "job", job, "--from=cronjob/every-minute")
		kubectl("wait", "--for=condition=complete", "job/"+job, "--timeout=2m")
		message := kubectl("get", "pods", "-l", "batch.kubernetes.io/job-name="+job,
			"-o", "jsonpath={.items[0].status.containerStatuses[0].state.terminated.message}")
		Expect(message).To(ContainSubstring(`"runId":"`))
		retried := message[strings.Index(message, `"runId":"`)+len(`"runId":"`):]
		retried = retried[:strings.IndexByte(retried, '"')]
		Expect(kubectl("get", "agentruns", "-l", "crewkube.com/agent=scheduled", "-o", "name")).To(Equal(runs))
		Expect(kubectl("get", "agentrun", retried, "-o", "jsonpath={.spec.caller}")).
			To(Equal("system:serviceaccount:crewkube-demo:trigger-every-minute"))
	})
})
