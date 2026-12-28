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

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

type a2aTask struct {
	ID        string `json:"id"`
	ContextID string `json:"contextId"`
	Status    struct {
		State string `json:"state"`
	} `json:"status"`
	Artifacts []struct {
		Parts []json.RawMessage `json:"parts"`
	} `json:"artifacts"`
}

// a2aReply is a JSON-RPC answer with a task: GetTask and CancelTask answer the task, SendMessage {"task": …}.
type a2aReply struct {
	Result *struct {
		a2aTask
		Task *a2aTask `json:"task"`
	} `json:"result"`
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// a2aRPC sends one JSON-RPC request to an agent's A2A adapter as the caller.
func a2aRPC(name, agent, method, params string) a2aReply {
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":%q,"params":%s}`, method, params)
	var status, out string
	attempt := 0
	Eventually(func() string { // kindnet may not admit a new Pod at once (000)
		attempt++
		status, out = curlAs(fmt.Sprintf("%s-%d", name, attempt), "", "-H", "Content-Type: application/json",
			"-H", "A2A-Version: 1.0", "-H", "Authorization: Bearer "+callerToken(), "-d", body, "http://"+agent+"/a2a")
		return status
	}, "1m", "2s").ShouldNot(Equal("000"))
	Expect(status).To(Equal("200"), out)
	var r a2aReply
	Expect(json.Unmarshal([]byte(jsonPart(out)), &r)).To(Succeed(), out)
	if r.Result != nil && r.Result.Task != nil {
		r.Result.a2aTask = *r.Result.Task
	}
	return r
}

const a2aMessage = `{"message":{"messageId":"%s","role":"ROLE_USER","parts":[{"data":{"prompt":"Say hello"}}]}%s}`

// Acceptance row A2A adapter (0001 §13): an A2A client calls an interface sync and async and cancels a task.
var _ = Describe("A2A adapter", Ordered, Label("tools"), func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/async.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/fakemodel-slow", "--timeout=3m")
		waitAgentReady("quick")
		waitAgentReady("slow")
	})
	AfterAll(removeAgent)

	It("serves the agent card to its callers only, with one skill per interface", func() {
		status, body := curlAs("a2a-card-anon", "", "http://slow/.well-known/agent-card.json")
		Expect(status).To(Equal("401"), body)
		status, body = curlAs("a2a-card", "", "-H", "Authorization: Bearer "+callerToken(), "http://slow/.well-known/agent-card.json")
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`"id":"ask/v1"`))
		Expect(body).To(ContainSubstring(`"url":"http://slow.crewkube-demo.svc/a2a"`))
	})

	It("answers a message with a completed task whose ID is the run ID", func() {
		r := a2aRPC("a2a-sync", "slow", "SendMessage", fmt.Sprintf(a2aMessage, "m-sync", ""))
		Expect(r.Error).To(BeNil())
		Expect(r.Result.Status.State).To(Equal("TASK_STATE_COMPLETED"))
		Expect(r.Result.ID).NotTo(BeEmpty())
		Expect(string(r.Result.Artifacts[0].Parts[0])).To(ContainSubstring(`"data"`))
	})

	It("runs a message async as a task, and cancelling the task cancels the run", func() {
		async := `,"configuration":{"returnImmediately":true}`
		done := a2aRPC("a2a-async", "slow", "SendMessage", fmt.Sprintf(a2aMessage, "m-async", async))
		Expect(done.Error).To(BeNil())
		Expect(done.Result.Status.State).To(Equal("TASK_STATE_SUBMITTED"))
		Eventually(runPhase(done.Result.ID), "2m", "2s").Should(Equal("Succeeded"))
		got := a2aRPC("a2a-get", "slow", "GetTask", fmt.Sprintf(`{"id":%q}`, done.Result.ID))
		Expect(got.Result.Status.State).To(Equal("TASK_STATE_COMPLETED"))

		cancel := a2aRPC("a2a-async2", "slow", "SendMessage", fmt.Sprintf(a2aMessage, "m-cancel", async))
		Eventually(runPhase(cancel.Result.ID), "1m", "1s").Should(Equal("Running"))
		r := a2aRPC("a2a-cancel", "slow", "CancelTask", fmt.Sprintf(`{"id":%q}`, cancel.Result.ID))
		Expect(r.Error).To(BeNil())
		Eventually(runPhase(cancel.Result.ID), "1m", "2s").Should(Equal("Cancelled"))
		got = a2aRPC("a2a-get2", "slow", "GetTask", fmt.Sprintf(`{"id":%q}`, cancel.Result.ID))
		Expect(got.Result.Status.State).To(Equal("TASK_STATE_CANCELED"))
	})

	It("refuses a caller the interface does not allow, as over HTTP", func() {
		status, body := curlAs("a2a-stranger", "", "-H", "Content-Type: application/json", "-H",
			"Authorization: Bearer "+token("stranger", "crewkube.com/"+agentNS), "-d",
			`{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":`+fmt.Sprintf(a2aMessage, "m-x", "")+`}`, "http://slow/a2a")
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`"error"`))
		Expect(body).NotTo(ContainSubstring(`"result"`))
	})
})
