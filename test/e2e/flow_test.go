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
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// Acceptance row Flow (0001 §13, proposal 0005 §3).
var _ = Describe("Flow", Ordered, func() {
	const flowURL = "http://crewkube-flows.crewkube-system/v1/namespaces/" + agentNS + "/flows/incident"
	BeforeAll(func() {
		deployAgent()
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/flow.yaml"))
			return err
		}, "1m", "3s").Should(Succeed())
		kubectl("rollout", "status", "deployment/status-page", "--timeout=3m")
		for _, a := range []string{"incident-logs", "incident-metrics", "incident-classify"} {
			waitAgentReady(a)
		}
		Eventually(func() string {
			return kubectl("get", "flow", "incident", "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status}`)
		}, "1m", "2s").Should(Equal("True"))
	})
	AfterAll(func() {
		if CurrentSpecReport().Failed() {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "flowrun", "-o", "yaml"))
			_, _ = fmt.Fprintf(GinkgoWriter, "flow runs:\n%s", out)
			out, _ = utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "logs", "-l", "control-plane=flow-engine", "--prefix", "--tail=100"))
			_, _ = fmt.Fprintf(GinkgoWriter, "flow engine logs:\n%s", out)
		}
		_, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "delete", "flowrun", "--all"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "--ignore-not-found", "-f", "test/e2e/testdata/flow.yaml"))
		removeAgent()
	})

	field := func(run, path string) func() string {
		return func() string { return kubectl("get", "flowrun", run, "-o", "jsonpath={"+path+"}") }
	}
	start := func(name, key string) string {
		status, body := curlAs(name, "", "-H", "Authorization: Bearer "+callerToken(), "-H", "Content-Type: application/json",
			"-H", "Idempotency-Key: "+key, "-H", "Crewkube-User: carol", "-d", `{"id":"INC-7"}`, flowURL)
		Expect(status).To(Equal("202"), body)
		var ref struct{ RunID string }
		Expect(json.Unmarshal([]byte(jsonPart(body)), &ref)).To(Succeed(), body)
		return ref.RunID
	}
	approve := func(user, run, as string) error {
		patch := fmt.Sprintf(`{"spec":{"approvals":[{"step":"approve","decision":"Approve","user":%q}]}}`, as)
		_, err := utils.Run(exec.Command("kubectl", "-n", agentNS, "--as", user, "patch", "flowrun", run,
			"--type=merge", "-p", patch))
		return err
	}
	agentRuns := func(agent string) int {
		return len(strings.Fields(kubectl("get", "agentrun", "-l", "crewkube.com/agent="+agent, "-o", "name")))
	}

	It("Flow: runs two agents in parallel, passes both outputs on, pauses for approval, refuses others, and resumes "+
		"after an engine restart without repeating steps", func() {
		By("starting a run over HTTP, once per idempotency key")
		status, body := curlAs("flow-stranger", "", "-H", "Authorization: Bearer "+token("stranger", "crewkube.com/"+agentNS),
			"-d", `{"id":"INC-7"}`, flowURL)
		Expect(status).To(Equal("403"), body)
		status, body = curlAs("flow-invalid", "", "-H", "Authorization: Bearer "+callerToken(), "-d", `{"ticket":1}`, flowURL)
		Expect(status).To(Equal("400"), "the input is checked against the Flow's inputSchema: "+body)
		run := start("flow-start", "incident-7")
		Expect(start("flow-again", "incident-7")).To(Equal(run))

		Eventually(field(run, ".status.phase"), "3m", "2s").Should(Equal("AwaitingApproval"))
		Expect(field(run, ".status.steps[*].phase")()).To(Equal("Succeeded Succeeded Succeeded AwaitingApproval Pending"))
		Expect(field(run, ".spec.user.username")()).To(Equal("carol"))
		Expect(field(run, ".status.steps[2].revisions[0]")()).NotTo(BeEmpty(), "each step records the revision that served it")
		logsStart := field(run, ".status.steps[0].startTime")()
		Expect(field(run, ".status.steps[1].startTime")()).To(Equal(logsStart), "logs and metrics start together")

		By("reading the steps' agent runs and outputs while the run waits")
		Expect(field(run, ".status.steps[2].runs[0].agent")()).To(Equal("incident-classify"))
		classifyRun := field(run, ".status.steps[2].runs[0].id")()
		Expect(classifyRun).NotTo(BeEmpty())
		status, body = curlAs("flow-waiting", "", "-H", "Authorization: Bearer "+callerToken(), "-H", "Crewkube-User: carol",
			flowURL+"/runs/"+run)
		Expect(status).To(Equal("200"), body)
		Expect(body).To(MatchRegexp(`"name":"classify",.*"output":\{"text".*"name":"approve"`), "a finished step's output, before the approval")
		status, body = curlAs("flow-events", "", "-H", "Authorization: Bearer "+callerToken(), "-H", "Crewkube-User: carol",
			flowURL+"/runs/"+run+"/steps/classify/events?run="+classifyRun)
		Expect(status).To(Equal("200"), body)
		Expect(body).To(And(ContainSubstring("event: timeline"), ContainSubstring("event: result")),
			"the agent's own timeline, read by the engine as the Flow")

		By("refusing an approver outside the step's approvers, and one naming another user")
		err := approve("mallory", run, "mallory")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("mallory is no approver of step approve"))
		err = approve("mallory", run, "alice")
		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("an approval names its approver"))
		create := exec.Command("kubectl", "-n", agentNS, "--as", "mallory", "create", "-f", "-")
		create.Stdin = strings.NewReader(`{"apiVersion":"crewkube.com/v1beta1","kind":"FlowRun","metadata":{"generateName":"incident-"},` +
			`"spec":{"flow":"incident","input":{"id":"INC-8"},"user":{"username":"alice","issuer":"kubernetes"}}}`)
		_, err = utils.Run(create)
		Expect(err).To(HaveOccurred(), "a run's user can only be the requesting user")

		By("restarting the flow engine while the run waits")
		_, err = utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "rollout", "restart", "deployment/crewkube-flow-engine"))
		Expect(err).NotTo(HaveOccurred())
		_, err = utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "rollout", "status", "deployment/crewkube-flow-engine",
			"--timeout=3m"))
		Expect(err).NotTo(HaveOccurred())

		Expect(approve("alice", run, "alice")).To(Succeed())
		Eventually(field(run, ".status.phase"), "3m", "2s").Should(Equal("Succeeded"), field(run, ".status")())
		Expect(field(run, ".status.steps[3].approvedBy")()).To(Equal("alice"))
		for _, a := range []string{"incident-logs", "incident-metrics", "incident-classify"} {
			Expect(agentRuns(a)).To(Equal(1), "no finished step is repeated: "+a)
		}
		logs := kubectl("logs", "deployment/status-page")
		Expect(strings.Count(logs, "report published")).To(Equal(1), logs)
		Expect(logs).To(ContainSubstring(`"approvedBy":"alice"`))

		status, body = curlAs("flow-read", "", "-H", "Authorization: Bearer "+callerToken(), "-H", "Crewkube-User: carol",
			flowURL+"/runs/"+run)
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`"output":{"approvedBy":"alice","published":true}`))
		Expect(kubectl("get", "flowrun", run, "-o", "yaml")).NotTo(ContainSubstring("published"),
			"outputs stay in the engine's Secret")

		By("stopping the flow engine's leader: the other replica serves the endpoint and takes over the runs")
		var old string // the lease is empty for a moment after the engine restart above
		Eventually(func() string { old = leader(flowEngineLease); return old }, "1m", "2s").ShouldNot(BeEmpty())
		stopReplica(namespace, old)
		for i := range 3 {
			status, body = curlAs(fmt.Sprint("flow-read-ha-", i), "", "-H", "Authorization: Bearer "+callerToken(),
				"-H", "Crewkube-User: carol", flowURL+"/runs/"+run)
			Expect(status).To(Equal("200"), body)
		}
		Eventually(func() string { return leader(flowEngineLease) }, "1m", "2s").ShouldNot(Or(BeEmpty(), Equal(old)))

		By("starting and approving a run with the plugin, as the requesting Kubernetes user")
		_, err = utils.Run(exec.Command("make", "build-plugin"))
		Expect(err).NotTo(HaveOccurred())
		dir, _ := utils.GetProjectDir()
		plugin := func(args ...string) (string, error) {
			cmd := exec.Command("kubectl", append([]string{"crewkube"}, append(args, "-n", agentNS)...)...)
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput() // utils.Run sets its own environment
			return string(out), err
		}
		out, err := plugin("flow", "run", "incident", "--input", `{"id":"INC-9"}`)
		Expect(err).NotTo(HaveOccurred(), out)
		cli := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(out), "flowrun/"), " created")
		Expect(field(cli, ".spec.user.username")()).To(Equal("kubernetes-admin"))
		Eventually(field(cli, ".status.phase"), "3m", "2s").Should(Equal("AwaitingApproval"))
		out, err = plugin("flow", "approve", cli, "approve", "--reason", "checked")
		Expect(err).NotTo(HaveOccurred(), out)
		Eventually(field(cli, ".status.phase"), "3m", "2s").Should(Equal("Succeeded"))
	})
})
