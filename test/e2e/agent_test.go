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
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

const (
	agentNS   = "e2e-agent"
	curlImage = "curlimages/curl:8.11.1"
	askURL    = "http://agent/v1/interfaces/ask/v1"
)

var statusLine = regexp.MustCompile(`(?m)^STATUS=(\d+)$`)

func kubectl(args ...string) string {
	out, err := utils.Run(exec.Command("kubectl", append([]string{"-n", agentNS}, args...)...))
	Expect(err).NotTo(HaveOccurred())
	return out
}

// post calls url from a Pod in the cluster and returns the HTTP status ("000" if nothing answered) and body.
func post(name, url, bearer string) (string, string) {
	args := []string{"-n", agentNS, "run", name, "--rm", "-i", "--restart=Never", "--image=" + curlImage, "--",
		"-s", "--max-time", "120", "-w", "\nSTATUS=%{http_code}\n",
		"-H", "Content-Type: application/json", "-d", `{"prompt":"Say hello"}`}
	if bearer != "" {
		args = append(args, "-H", "Authorization: Bearer "+bearer)
	}
	out, _ := utils.Run(exec.Command("kubectl", append(args, url)...))
	m := statusLine.FindStringSubmatchIndex(out)
	if m == nil {
		return "", out
	}
	return out[m[2]:m[3]], strings.TrimSpace(out[:m[0]])
}

func token(sa, audience string) string {
	return strings.TrimSpace(kubectl("create", "token", sa, "--audience", audience))
}

// deployAgent builds and loads the images and deploys the hand-written agent with the fake model.
func deployAgent() {
	By("building the gate, runner, and fake model images")
	_, err := utils.Run(exec.Command("make", "docker-build-agent", "TAG=e2e"))
	Expect(err).NotTo(HaveOccurred())
	for _, name := range []string{"gate", "runner", "fakemodel"} {
		Expect(utils.LoadImageToKindClusterWithName("ghcr.io/crewkube/" + name + ":e2e")).To(Succeed())
	}

	By("deploying the agent by hand")
	_, err = utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/agent.yaml"))
	Expect(err).NotTo(HaveOccurred())
	for _, d := range []string{"fakemodel", "agent"} {
		kubectl("rollout", "status", "deployment/"+d, "--timeout=3m")
	}
}

func removeAgent() {
	if CurrentSpecReport().Failed() {
		out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "logs", "deployment/agent", "--all-containers"))
		_, _ = fmt.Fprintf(GinkgoWriter, "agent logs:\n%s", out)
	}
	_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", agentNS, "--wait=false"))
}

// The spike's agent (step 1): gate and nano in one Pod, deployed by hand, calling the fake model.
var _ = Describe("Agent call", Ordered, func() {
	BeforeAll(deployAgent)
	AfterAll(removeAgent)

	It("answers an allowed caller with the model's text", func() {
		status, body := post("call-allowed", askURL, token("caller", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`{"text":"Hello from the fake model"}`))
	})

	It("refuses callers that are not allowed", func() {
		status, body := post("call-stranger", askURL, token("stranger", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("403"), body)
		Expect(body).To(ContainSubstring(`"code":"Forbidden"`))

		status, body = post("call-no-token", askURL, "")
		Expect(status).To(Equal("401"), body)

		status, body = post("call-wrong-audience", askURL, token("caller", "crewkube.com/other"))
		Expect(status).To(Equal("401"), body)
	})

	It("counts calls in the gate's metrics on port 9090", func() {
		ip := strings.TrimSpace(kubectl("get", "pod", "-l", "app=agent", "-o", "jsonpath={.items[0].status.podIP}"))
		out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "run", "metrics", "--rm", "-i", "--restart=Never",
			"--image="+curlImage, "--", "-s", fmt.Sprintf("http://%s:9090/metrics", ip)))
		Expect(out).To(ContainSubstring(`crewkube_gate_calls_total{code="OK",interface="ask",version="v1"}`))
		Expect(out).To(ContainSubstring(`crewkube_gate_calls_total{code="Forbidden",interface="ask",version="v1"}`))
	})

	It("keeps the runner and the gate's internal port inside the Pod", func() {
		ip := strings.TrimSpace(kubectl("get", "pod", "-l", "app=agent", "-o", "jsonpath={.items[0].status.podIP}"))
		for _, port := range []string{"8081", "8082"} {
			status, body := post("reach-"+port, fmt.Sprintf("http://%s:%s/", ip, port), "")
			Expect(status).To(Equal("000"), "port %s answered from outside the Pod: %s", port, body)
		}
	})
})

// Opt-in (make smoke): the same agent against a real small model in Ollama. Downloads about 4 GB.
var _ = Describe("Agent call with a real model", Ordered, Label("smoke"), func() {
	BeforeAll(func() {
		deployAgent()
		By("starting Ollama and pulling Qwen3 0.6B")
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/ollama.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/ollama", "--timeout=15m")
		kubectl("exec", "deployment/ollama", "--", "ollama", "pull", "qwen3:0.6b")

		By("pointing the agent at Ollama")
		kubectl("patch", "configmap", "agent-gate", "--type=merge", "-p", `{"data":{"config.json":
			"{\"audience\":\"crewkube.com/e2e-agent\",\"allowedCallers\":[\"system:serviceaccount:e2e-agent:caller\"],\"modelURL\":\"http://ollama:11434/v1\"}"}}`)
		kubectl("patch", "deployment", "agent", "--type=json", "-p",
			`[{"op":"replace","path":"/spec/template/spec/containers/1/args/1","value":"--model=qwen3:0.6b"}]`)
		kubectl("rollout", "status", "deployment/agent", "--timeout=3m")
	})
	AfterAll(removeAgent)

	It("answers with the model's text", func() {
		status, body := post("call-ollama", askURL, token("caller", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		Expect(body).To(MatchRegexp(`(?m)^\{"text":"[^"]+"\}$`))
	})
})
