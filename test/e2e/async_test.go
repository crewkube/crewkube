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
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

const slowURL = "http://slow/v1/interfaces/ask/v1"

// asyncRun is the part of GET /v1/runs/{id} the specs read.
type asyncRun struct {
	RunID    string          `json:"runId"`
	Status   string          `json:"status"`
	Output   json.RawMessage `json:"output"`
	Error    *struct{ Code, Detail string }
	Timeline []struct {
		Phase string `json:"phase"`
		Tool  string `json:"tool"`
	} `json:"timeline"`
}

// jsonPart drops what kubectl run prints before the answer.
func jsonPart(out string) string {
	if i := strings.Index(out, "{"); i >= 0 {
		return out[i:]
	}
	return out
}

// startRun sends an async call as caller and answers the run ID.
func startRun(name, url string, headers ...string) string {
	args := []string{"-H", "Authorization: Bearer " + callerToken(), "-H", "Prefer: respond-async",
		"-H", "Content-Type: application/json", "-d", `{"prompt":"Say hello"}`}
	for _, h := range headers {
		args = append(args, "-H", h)
	}
	// Right after a new Pod is ready, kindnet may not admit it yet (000): the call never arrived, so retry.
	var status, body string
	attempt := 0
	Eventually(func() string {
		attempt++
		status, body = curlAs(fmt.Sprintf("%s-r%d", name, attempt), "", append(args, url)...)
		return status
	}, "1m", "2s").ShouldNot(Equal("000"))
	Expect(status).To(Equal("202"), body)
	var ref asyncRun
	Expect(json.Unmarshal([]byte(jsonPart(body)), &ref)).To(Succeed(), body)
	Expect(ref.Status).NotTo(BeEmpty()) // a repeated key answers with the run as it stands
	return ref.RunID
}

// readRun reads a run of an agent as the given ServiceAccount.
func readRun(name, agent, sa, id string) (string, asyncRun) {
	status, body := curlAs(name, "", "-H", "Authorization: Bearer "+token(sa, "crewkube.com/"+agentNS),
		"http://"+agent+"/v1/runs/"+id)
	var run asyncRun
	_ = json.Unmarshal([]byte(jsonPart(body)), &run)
	return status, run
}

// runPhase reads a run's phase from its AgentRun, without a curl Pod per poll.
func runPhase(id string) func() string {
	return func() string {
		out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "agentrun", id, "-o", "jsonpath={.status.phase}"))
		return out
	}
}

func runTools(id string) func() string {
	return func() string {
		out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "agentrun", id, "-o", "jsonpath={.status.timeline[*].tool}"))
		return out
	}
}

// Acceptance rows Async, Run events, and Tool approval (0001 §13), and the v0.2 part of Upgrade during a run.
var _ = Describe("Async", Ordered, Label("tools"), func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/async.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/fakemodel-slow", "--timeout=3m")
		waitAgentReady("quick")
		waitAgentReady("slow")
	})
	AfterAll(removeAgent)

	It("Async: 202 and a run that any replica serves, only to its caller; the same key returns the same run", func() {
		id := startRun("async-start", slowURL, "Idempotency-Key: order-4711")
		Expect(startRun("async-again", slowURL, "Idempotency-Key: order-4711")).To(Equal(id))
		Eventually(runPhase(id), "2m", "2s").Should(Equal("Succeeded"))
		// Two replicas behind the Service: every read finds the run, whichever replica answers.
		for i := range 3 {
			status, run := readRun("async-read-"+string(rune('a'+i)), "slow", "caller", id)
			Expect(status).To(Equal("200"))
			Expect(run.Status).To(Equal("Succeeded"))
			Expect(string(run.Output)).To(ContainSubstring("text"))
			Expect(run.Timeline).NotTo(BeEmpty())
		}
		status, _ := readRun("async-stranger", "slow", "stranger", id)
		Expect(status).To(Equal("404"))
	})

	It("Dashboard: kubectl crewkube dashboard serves the agent graph and a run timeline, never a payload", func() {
		id := startRun("dashboard-run", slowURL)
		Eventually(runPhase(id), "2m", "2s").Should(Equal("Succeeded"))
		output := kubectl("get", "agentrun", id, "-o", "jsonpath={.status.output}")
		Expect(output).NotTo(BeEmpty())

		_, err := utils.Run(exec.Command("make", "build-plugin"))
		Expect(err).NotTo(HaveOccurred())
		dir, _ := utils.GetProjectDir()
		const addr = "127.0.0.1:18765"
		cmd := exec.Command(filepath.Join(dir, "bin", "kubectl-crewkube"), "dashboard", "--port", "18765", "-n", agentNS)
		var log bytes.Buffer
		cmd.Stdout, cmd.Stderr = &log, &log
		Expect(cmd.Start()).To(Succeed())
		DeferCleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		page := func(path string) string {
			resp, err := http.Get("http://" + addr + path)
			if err != nil {
				return ""
			}
			defer func() { _ = resp.Body.Close() }()
			b, _ := io.ReadAll(resp.Body)
			return string(b)
		}
		Eventually(func() string { return page("/") }, "30s", "1s").Should(ContainSubstring("Agent graph"), log.String)
		Expect(page("/")).To(And(ContainSubstring("agent slow"), ContainSubstring("serviceaccount caller")))
		Expect(page("/agents/slow")).To(ContainSubstring(`href="/runs/` + id + `"`))
		run := page("/runs/" + id)
		Expect(run).To(And(ContainSubstring("Timeline"), ContainSubstring("Succeeded"), ContainSubstring("Running")))
		var answer map[string]any
		Expect(json.Unmarshal([]byte(output), &answer)).To(Succeed(), output)
		for _, v := range answer {
			if text, ok := v.(string); ok && text != "" {
				Expect(run).NotTo(ContainSubstring(text), "the run's output")
			}
		}
		Expect(run).NotTo(ContainSubstring("Say hello"), "the run's input")
	})

	It("Tool approval: a held call goes on once an approver approves; the caller cannot; a sync run is refused at once", func() {
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/approval.yaml"))
		Expect(err).NotTo(HaveOccurred())
		waitAgentReady("guarded")
		const url = "http://guarded/v1/interfaces/ask/v1"
		id := startRun("approval-start", url)
		Eventually(runPhase(id), "1m", "1s").Should(Equal("AwaitingApproval"))
		Expect(runTools(id)()).To(BeEmpty()) // held, not called
		approve := func(name, sa string) (string, string) {
			return curlAs(name, "", "-X", "POST", "-H", "Authorization: Bearer "+token(sa, "crewkube.com/"+agentNS),
				"-H", "Content-Type: application/json", "-d", `{"reason":"checked"}`, "http://guarded/v1/runs/"+id+":approve")
		}
		status, body := approve("approval-by-caller", "caller")
		Expect(status).To(Equal("409"), body)
		status, body = approve("approval-by-console", "stranger")
		Expect(status).To(Equal("204"), body)
		Eventually(runPhase(id), "2m", "2s").Should(Equal("Succeeded"))
		Expect(kubectl("get", "agentrun", id, "-o", "jsonpath={.status.approvals.*.decision} {.status.approvals.*.by}")).
			To(Equal("approved system:serviceaccount:" + agentNS + ":stranger"))
		Expect(runTools(id)()).To(ContainSubstring("askQuick"))

		By("a rejection reaches the runner as the tool's result, and the run goes on without the tool")
		rejected := startRun("approval-start-2", url)
		Eventually(runPhase(rejected), "1m", "1s").Should(Equal("AwaitingApproval"))
		status, body = curlAs("approval-reject", "", "-X", "POST", "-H", "Authorization: Bearer "+token("stranger", "crewkube.com/"+agentNS),
			"-H", "Content-Type: application/json", "-d", `{"reason":"not now"}`, "http://guarded/v1/runs/"+rejected+":reject")
		Expect(status).To(Equal("204"), body)
		Eventually(runPhase(rejected), "2m", "2s").Should(Equal("Succeeded"))
		Expect(kubectl("get", "agentrun", rejected, "-o", "jsonpath={.status.approvals.*.decision}")).To(Equal("rejected"))
		// The decision is the tool's only timeline entry: a call would add one of its own.
		Expect(runTools(rejected)()).To(Equal("askQuick"))
		Expect(kubectl("get", "agentrun", rejected, "-o", `jsonpath={.status.timeline[?(@.tool=="askQuick")].approval}`)).
			To(Equal("rejected"))

		status, body = curlAs("approval-sync", "", "-H", "Authorization: Bearer "+callerToken(),
			"-H", "Content-Type: application/json", "-d", `{"prompt":"Say hello"}`, url)
		Expect(status).To(Equal("200"), body)
		_, err = utils.Run(exec.Command("kubectl", "delete", "-f", "test/e2e/testdata/approval.yaml"))
		Expect(err).NotTo(HaveOccurred())
	})

	It("Run events: the timeline streams as the run goes; another replica continues after Last-Event-ID", func() {
		ips := strings.Fields(kubectl("get", "pods", "-l", "crewkube.com/agent=slow", "-o", "jsonpath={.items[*].status.podIP}"))
		Expect(ips).To(HaveLen(2))
		id := startRun("events-start", slowURL)
		Eventually(runPhase(id), "1m", "1s").Should(Equal("Running"))
		events := func(name, ip, maxTime string, headers ...string) string {
			args := []string{"-N", "--max-time", maxTime, "-H", "Authorization: Bearer " + callerToken(),
				"-H", "Accept: text/event-stream"}
			for _, h := range headers {
				args = append(args, "-H", h)
			}
			_, body := curlAs(name, "", append(args, "http://"+ip+":8080/v1/runs/"+id+"/events")...)
			return body
		}
		// The first connection drops before the run ends: it has the entries so far and no result.
		// kubectl run -i sometimes loses a short-lived Pod's output under load: connect again while the run goes.
		var first string
		Eventually(func() string { first = events("events-a", ips[0], "5"); return first }, "40s", "1s").
			Should(ContainSubstring("event: timeline\nid: 1\n"))
		Expect(first).NotTo(ContainSubstring("event: result"))
		rest := events("events-b", ips[1], "110", "Last-Event-ID: 1")
		Expect(rest).NotTo(ContainSubstring("id: 1\n"))
		Expect(rest).To(ContainSubstring("event: timeline\nid: 2\n"))
		Expect(rest).To(ContainSubstring(`"phase":"Succeeded"`))
		Expect(rest).To(ContainSubstring("event: result\ndata: {\"runId\":\"" + id + "\",\"status\":\"Succeeded\""))
	})

	It("Async: cancel stops the runner", func() {
		id := startRun("async-cancel", slowURL)
		Eventually(runPhase(id), "1m", "1s").Should(Equal("Running"))
		status, body := curlAs("async-cancel-req", "", "-X", "POST", "-H", "Authorization: Bearer "+callerToken(),
			"http://slow/v1/runs/"+id+":cancel")
		Expect(status).To(Equal("202"), body)
		Eventually(runPhase(id), "30s", "1s").Should(Equal("Cancelled"))
	})

	It("Async: killing the Pod mid-run ends the run Interrupted with its tool-call records; queued runs still run", func() {
		first, second, queued := startRun("async-a", slowURL), startRun("async-b", slowURL), startRun("async-c", slowURL)
		Eventually(runTools(first), "1m", "1s").Should(ContainSubstring("askQuick"))
		pod := kubectl("get", "agentrun", first, "-o", "jsonpath={.status.pod}")
		Expect(runPhase(queued)()).To(Equal(""), "with two replicas of concurrency 1, the third run waits")
		kubectl("delete", "pod", pod, "--grace-period=0", "--force")

		Eventually(runPhase(first), "2m", "2s").Should(Equal("Interrupted"))
		Expect(runTools(first)()).To(ContainSubstring("askQuick"))
		Eventually(runPhase(queued), "3m", "2s").Should(Equal("Succeeded"))
		Eventually(runPhase(second), "3m", "2s").Should(Or(Equal("Succeeded"), Equal("Interrupted")))
	})

	It("Pod lost: a sync call's connection breaks; the same idempotency key returns the Interrupted async run", func() {
		waitAgentReady("slow")
		// One sync call while both replicas are idle, so it is served, not queued or refused.
		started := make(chan struct{})
		result := make(chan string, 1)
		go func() {
			defer GinkgoRecover()
			close(started)
			status, body := post("lost-sync", slowURL, callerToken())
			result <- status + " " + body
		}()
		<-started
		time.Sleep(5 * time.Second) // within the slow model's 10 s answer
		Consistently(result, "1s").ShouldNot(Receive(), "the call is still being served")
		// A crash, not a deletion: a deleted Pod's gate drains and finishes the call. SIGKILL the gates on
		// the kind node.
		gates := kubectl("get", "pods", "-l", "crewkube.com/agent=slow", "-o",
			`jsonpath={range .items[*]}{.spec.nodeName} {.status.containerStatuses[?(@.name=="crewkube-gate")].containerID}{"\n"}{end}`)
		for _, line := range strings.Split(strings.TrimSpace(gates), "\n") {
			node, id, _ := strings.Cut(line, " ")
			_, err := utils.Run(exec.Command("docker", "exec", node, "crictl", "stop", "-t", "0", strings.TrimPrefix(id, "containerd://")))
			Expect(err).NotTo(HaveOccurred())
		}
		var got string
		Eventually(result, "1m").Should(Receive(&got))
		Expect(got).To(HavePrefix("000"), "the caller sees a broken connection, not an answer: "+got)

		By("losing the Pod of an async run sent with an idempotency key")
		waitAgentReady("slow")
		keyed := startRun("lost-async", slowURL, "Idempotency-Key: lost-1")
		Eventually(runPhase(keyed), "1m", "1s").Should(Equal("Running"))
		kubectl("delete", "pod", kubectl("get", "agentrun", keyed, "-o", "jsonpath={.status.pod}"), "--grace-period=0", "--force")
		Eventually(runPhase(keyed), "2m", "2s").Should(Equal("Interrupted"))
		Expect(startRun("lost-again", slowURL, "Idempotency-Key: lost-1")).To(Equal(keyed),
			"the same key returns the run, so the caller learns how it ended")
	})

	It("Upgrade during a run: an unfinished async run is not lost when its Pod is replaced", func() {
		waitAgentReady("slow")
		id := startRun("async-upgrade", slowURL)
		Eventually(runPhase(id), "1m", "1s").Should(Equal("Running"))
		kubectl("patch", "agent", "slow", "--type=merge", "-p", `{"spec":{"instructions":"Ask quick, please."}}`)
		// The old Pod drains: the run finishes within the grace period, or ends Interrupted, never stays open.
		Eventually(runPhase(id), "4m", "2s").Should(Or(Equal("Succeeded"), Equal("Interrupted")))
		Expect(strings.TrimSpace(kubectl("get", "agentrun", id, "-o", "jsonpath={.metadata.labels.crewkube\\.com/phase}"))).
			To(Equal(runPhase(id)()))
	})

	It("Job mode: each async run gets a Job of its own, one at a time; a sync call is refused", func() {
		applyStdin(`apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: batch
  namespace: crewkube-demo
spec:
  instructions: Answer.
  model:
    provider: local
    name: fake
  callers:
    - serviceAccount: caller
  limits:
    concurrency: 1
  workload:
    mode: Job
`)
		waitAgentReady("batch")
		Expect(kubectl("get", "deployment", "batch", "-o", "jsonpath={.spec.template.spec.containers[*].name}")).
			To(Equal("crewkube-gate"), "the serving replicas have no runner")
		const url = "http://batch/v1/interfaces/ask/v1"
		var status, body string
		Eventually(func() string {
			status, body = post("job-sync", url, callerToken())
			return status
		}, "1m", "3s").Should(Equal("405"), body)
		Expect(body).To(ContainSubstring("SyncNotSupported"))

		first, second := startRun("job-first", url), startRun("job-second", url)
		for _, id := range []string{first, second} {
			Eventually(runPhase(id), "3m", "2s").Should(Equal("Succeeded"))
			// The gate ends the run, then drains and exits; the runner sidecar stops with it.
			Eventually(func() string {
				return kubectl("get", "job", "run-"+id, "-o", "jsonpath={.status.succeeded}/{.spec.ttlSecondsAfterFinished}")
			}, "1m", "2s").Should(Equal("1/3600"))
			Expect(kubectl("get", "agentrun", id, "-o", "jsonpath={.metadata.annotations.crewkube\\.com/pod}")).
				To(HavePrefix("run-"+id), "the run's own Job ran it")
		}
		// Concurrency 1: one Job started after the other ended. Either may go first: runs accepted in the
		// same second are dispatched by name.
		times := func(id string) (string, string) {
			return kubectl("get", "job", "run-"+id, "-o", "jsonpath={.status.startTime}"),
				kubectl("get", "job", "run-"+id, "-o", "jsonpath={.status.completionTime}")
		}
		s1, e1 := times(first)
		s2, e2 := times(second)
		Expect(s2 >= e1 || s1 >= e2).To(BeTrue(), fmt.Sprintf("first ran %s to %s, second %s to %s", s1, e1, s2, e2))
		kubectl("delete", "agent", "batch")
	})

	It("Async: a run waits in the queue until a replica is free", func() {
		start := time.Now()
		ids := []string{startRun("async-q1", slowURL), startRun("async-q2", slowURL), startRun("async-q3", slowURL)}
		for _, id := range ids {
			Eventually(runPhase(id), "3m", "2s").Should(Equal("Succeeded"))
		}
		// Each run takes about 20 s; two replicas of concurrency 1 need two rounds for three runs.
		Expect(time.Since(start)).To(BeNumerically(">", 35*time.Second))
	})
})
