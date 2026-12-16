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
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// Graceful shutdown (0002 §8): a call that is running when its agent Pod gets SIGTERM still finishes.
var _ = Describe("Graceful shutdown", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/shutdown.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/slow-model", "--timeout=3m")
		waitAgentReady("slow")
	})
	AfterAll(removeAgent)

	It("Overload: 100 concurrent calls against a concurrency of 10 produce fast 503s with Retry-After", func() {
		// curl's own parallel mode sends the 100 calls from one Pod; each line is "status seconds retry-after".
		kubectl("run", "call-overload", "--restart=Never", "--image="+curlImage, "--",
			"-s", "-Z", "--parallel-immediate", "--parallel-max", "100", "--max-time", "60",
			"-o", "/dev/null", "-w", "%{http_code} %{time_total} %header{retry-after}\n",
			"-H", "Content-Type: application/json", "-d", `{"prompt":"Say hello"}`,
			"-H", "Authorization: Bearer "+token("caller", "crewkube.com/"+agentNS),
			"http://slow/v1/interfaces/ask/v1?call=[1-100]")
		kubectl("wait", "pod/call-overload", "--for=jsonpath={.status.phase}=Succeeded", "--timeout=2m")
		out := kubectl("logs", "call-overload")
		answered, refused := 0, 0
		for _, line := range strings.Split(out, "\n") {
			f := strings.Fields(line)
			if len(f) < 2 {
				continue
			}
			switch f[0] {
			case "200":
				answered++
			case "503":
				refused++
				seconds, err := strconv.ParseFloat(f[1], 64)
				Expect(err).NotTo(HaveOccurred())
				Expect(seconds).To(BeNumerically("<", 5), "a refusal is fast, not a timeout: %s", line)
				Expect(f).To(HaveLen(3), "a refusal says when to retry: %s", line)
			}
		}
		Expect(answered).To(BeNumerically("<=", 10), out)
		Expect(answered+refused).To(Equal(100), out)
	})

	It("Upgrade during a run: a rolling update lets a running call finish", func() {
		kubectl("run", "call-upgrade", "--restart=Never", "--image="+curlImage, "--",
			"-s", "--max-time", "120", "-w", "\nSTATUS=%{http_code}\n",
			"-H", "Content-Type: application/json", "-d", `{"prompt":"Say hello"}`,
			"-H", "Authorization: Bearer "+token("caller", "crewkube.com/"+agentNS), "http://slow/v1/interfaces/ask/v1")
		kubectl("wait", "pod/call-upgrade", "--for=condition=Ready", "--timeout=2m")
		time.Sleep(5 * time.Second) // the call has reached the model, which answers after 20 s

		kubectl("patch", "agent", "slow", "--type=merge", "-p", `{"spec":{"instructions":"Answer briefly."}}`)
		kubectl("rollout", "status", "deployment/slow", "--timeout=3m")
		kubectl("wait", "pod/call-upgrade", "--for=jsonpath={.status.phase}=Succeeded", "--timeout=2m")
		out := kubectl("logs", "call-upgrade")
		Expect(out).To(ContainSubstring("STATUS=200"))
		Expect(out).To(ContainSubstring(`{"text":"Hello from the fake model"}`))
	})

	It("lets a running call finish when its Pod is stopped", func() {
		pod := strings.TrimSpace(kubectl("get", "pod", "-l", "crewkube.com/agent=slow",
			"--field-selector=status.phase=Running", "-o", "jsonpath={.items[0].metadata.name}"))
		Expect(pod).NotTo(BeEmpty())

		// The call runs in its own Pod, so it keeps going while this test stops the agent's Pod.
		kubectl("run", "call-slow", "--restart=Never", "--image="+curlImage, "--",
			"-s", "--max-time", "120", "-w", "\nSTATUS=%{http_code}\n",
			"-H", "Content-Type: application/json", "-d", `{"prompt":"Say hello"}`,
			"-H", "Authorization: Bearer "+token("caller", "crewkube.com/"+agentNS), "http://slow/v1/interfaces/ask/v1")
		kubectl("wait", "pod/call-slow", "--for=condition=Ready", "--timeout=2m")
		time.Sleep(5 * time.Second) // the call has reached the model, which answers after 20 s

		stopped := time.Now()
		kubectl("delete", "pod", pod, "--wait=false")
		kubectl("wait", "pod/call-slow", "--for=jsonpath={.status.phase}=Succeeded", "--timeout=2m")
		out := kubectl("logs", "call-slow")
		Expect(out).To(ContainSubstring("STATUS=200"))
		Expect(out).To(ContainSubstring(`{"text":"Hello from the fake model"}`))
		// The answer came after the Pod got SIGTERM; a hard stop would have cut the connection.
		Expect(time.Since(stopped)).To(BeNumerically(">", 5*time.Second), "the call ended with the model's answer")
	})
})
