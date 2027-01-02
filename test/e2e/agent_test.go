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
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

const (
	agentNS   = "crewkube-demo"
	curlImage = "curlimages/curl:8.11.1"
	askURL    = "http://hello/v1/interfaces/ask/v1"
)

var statusLine = regexp.MustCompile(`(?m)^STATUS=(\d+)$`)

func kubectl(args ...string) string {
	out, err := utils.Run(exec.Command("kubectl", append([]string{"-n", agentNS}, args...)...))
	Expect(err).NotTo(HaveOccurred())
	return out
}

// post calls url from a Pod in the cluster and returns the HTTP status ("000" if nothing answered) and body.
func post(name, url, bearer string) (string, string) {
	return postBody(name, url, bearer, `{"prompt":"Say hello"}`)
}

func postBody(name, url, bearer, body string) (string, string) {
	args := []string{"-H", "Content-Type: application/json", "-d", body}
	if bearer != "" {
		args = append(args, "-H", "Authorization: Bearer "+bearer)
	}
	return curlAs(name, "", append(args, url)...)
}

func token(sa, audience string) string {
	return strings.TrimSpace(kubectl("create", "token", sa, "--audience", audience))
}

// deployAgent builds and loads the images and deploys the hand-written agent with the fake model.
func deployAgent() {
	By("applying an Agent and its ModelProvider")
	// The admission webhook's Service may need a moment after the operator is ready before it routes.
	Eventually(func() error {
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "hack/demo/agent.yaml"))
		return err
	}, "1m", "3s").Should(Succeed())
	kubectl("create", "serviceaccount", "stranger")
	kubectl("rollout", "status", "deployment/fakemodel", "--timeout=3m")
	waitReady()
}

// waitReady waits until the operator reports the Agent Ready: generated, rolled out, and callable.
func waitReady() { waitAgentReady("hello") }

func waitAgentReady(name string) { waitAgentReadyIn(agentNS, name) }

func waitAgentReadyIn(namespace, name string) {
	Eventually(func() (string, error) {
		return utils.Run(exec.Command("kubectl", "-n", namespace, "get", "agent", name,
			"-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status}/{.status.conditions[?(@.type=="WorkloadReady")].status}/{.status.observedGeneration}`))
	}, "4m", "2s").Should(MatchRegexp(`^True/True/[1-9]`), "Ready, and the current revision rolled out")
}

// podIP is the agent Pod's address, found by the label the operator sets.
func podIP() string {
	return strings.TrimSpace(kubectl("get", "pod", "-l", "crewkube.com/agent=hello",
		"--field-selector=status.phase=Running", "-o", "jsonpath={.items[0].status.podIP}"))
}

func removeAgent() {
	if CurrentSpecReport().Failed() {
		out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "logs", "-l", "app.kubernetes.io/name=crewkube-agent",
			"--all-containers", "--prefix", "--tail=200"))
		_, _ = fmt.Fprintf(GinkgoWriter, "agent logs:\n%s", out)
		out, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "logs", "-l",
			"app.kubernetes.io/name=crewkube-model-gateway", "--prefix", "--tail=50"))
		_, _ = fmt.Fprintf(GinkgoWriter, "model gateway logs:\n%s", out)
		out, _ = utils.Run(exec.Command("kubectl", "get", "events", "-A", "--field-selector=type=Warning"))
		_, _ = fmt.Fprintf(GinkgoWriter, "warning events:\n%s", out)
		out, _ = utils.Run(exec.Command("kubectl", "describe", "nodes"))
		if i := strings.Index(out, "Allocated resources:"); i >= 0 {
			_, _ = fmt.Fprintf(GinkgoWriter, "node %s\n", out[i:min(len(out), i+600)])
		}
		out, _ = utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "get", "pods", "-o",
			"custom-columns=NAME:.metadata.name,RESTARTS:.status.containerStatuses[0].restartCount,"+
				"LAST:.status.containerStatuses[0].lastState.terminated.reason"))
		_, _ = fmt.Fprintf(GinkgoWriter, "operator pods:\n%s", out)
		out, _ = utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "logs", "-l", "control-plane=controller-manager",
			"--prefix", "--previous", "--tail=30"))
		_, _ = fmt.Fprintf(GinkgoWriter, "previous operator logs:\n%s", out)
		out, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "agents", "-o", "yaml"))
		_, _ = fmt.Fprintf(GinkgoWriter, "agents:\n%s", out)
	}
	// Wait, so the next container can create the namespace again.
	_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", agentNS, "--wait", "--timeout=3m"))
}

// The internal demo (0001 §13): the Helm chart and one Agent YAML give a callable agent.
var _ = Describe("Internal demo", Ordered, func() {
	var applied time.Time
	BeforeAll(func() {
		applied = time.Now()
		deployAgent()
	})
	AfterAll(removeAgent)

	It("answers an allowed caller with the model's text", func() {
		status, body := post("call-allowed", askURL, token("caller", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`{"text":"Hello from the fake model"}`))

		// First agent (0001 §13): chart install through the first successful call, cluster and images excluded.
		firstAgent := chartInstall + time.Since(applied)
		AddReportEntry("first agent", firstAgent.Round(time.Second).String())
		Expect(firstAgent).To(BeNumerically("<", 5*time.Minute))
	})

	It("answers through the kubectl plugin", func() {
		_, err := utils.Run(exec.Command("make", "build-plugin"))
		Expect(err).NotTo(HaveOccurred())
		dir, _ := utils.GetProjectDir()
		cmd := exec.Command("kubectl", "crewkube", "call", "hello", "ask/v1", "--caller", "caller", "-n", agentNS, "-f", "-")
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
		cmd.Stdin = strings.NewReader(`{"prompt":"Say hello"}`)
		out, err := cmd.CombinedOutput()
		Expect(err).NotTo(HaveOccurred(), string(out))
		Expect(string(out)).To(Equal(`{"text":"Hello from the fake model"}` + "\n"))

		cmd = exec.Command("kubectl", "crewkube", "call", "hello", "ask/v1", "--caller", "stranger", "-n", agentNS)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
		cmd.Stdin = strings.NewReader(`{"prompt":"Say hello"}`)
		out, err = cmd.CombinedOutput()
		Expect(err).To(HaveOccurred())
		Expect(string(out)).To(ContainSubstring("403"))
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

	It("grants the agent's gate the TokenReview fallback", func() {
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "get", "clusterrolebinding", "crewkube-gate-token-review",
				"-o", "jsonpath={range .subjects[*]}{.namespace}/{.name} {end}"))
			return out
		}, "1m", "2s").Should(ContainSubstring(agentNS + "/hello"))
	})

	It("refuses input that does not match the interface's schema", func() {
		status, body := postBody("call-invalid", askURL, token("caller", "crewkube.com/"+agentNS), `{"question":"hi"}`)
		Expect(status).To(Equal("400"), body)
		Expect(body).To(ContainSubstring(`"code":"InvalidInput"`))
	})

	It("serves the gate's metrics on port 9090 to the monitoring namespace only", func() {
		url := fmt.Sprintf("http://%s:9090/metrics", podIP())
		_, _ = utils.Run(exec.Command("kubectl", "create", "ns", "monitoring"))
		// A new Pod's NetworkPolicy can arrive a moment late: retry while nothing answers.
		var status, out string
		Eventually(func() string {
			status, out = curlIn("monitoring", "metrics", "", url)
			return status
		}, "1m", "2s").Should(Equal("200"), out)
		Expect(out).To(ContainSubstring(`crewkube_gate_calls_total{code="OK",interface="ask",version="v1"}`))
		Expect(out).To(ContainSubstring(`crewkube_gate_calls_total{code="Forbidden",interface="ask",version="v1"}`))

		status, _ = post("metrics-elsewhere", url, "")
		Expect(status).To(Equal("000"), "port 9090 answered outside the monitoring namespace")
	})

	It("keeps the runner and the gate's internal port inside the Pod", func() {
		ip := podIP()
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
		_, err := utils.Run(exec.Command("kubectl", "apply", "-n", agentNS, "-f", "hack/demo/ollama.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/ollama", "--timeout=15m")
		kubectl("exec", "deployment/ollama", "--", "ollama", "pull", "qwen3:0.6b")

		By("pointing the ModelProvider at Ollama; the operator rolls the agent out")
		before := kubectl("get", "agent", "hello", "-o", "jsonpath={.status.configDigest}")
		kubectl("patch", "modelprovider", "local", "--type=merge", "-p", `{"spec":{"url":"http://ollama:11434/v1"}}`)
		Eventually(func() string {
			return kubectl("get", "agent", "hello", "-o", "jsonpath={.status.configDigest}")
		}, "1m", "2s").ShouldNot(Equal(before))
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		waitReady()
	})
	AfterAll(removeAgent)

	It("answers with the model's text", func() {
		status, body := post("call-ollama", askURL, token("caller", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		// kubectl run prints its own notices first; the answer is the last line. A real model may quote its text.
		lines := strings.Split(strings.TrimSpace(body), "\n")
		var answer struct{ Text string }
		Expect(json.Unmarshal([]byte(lines[len(lines)-1]), &answer)).To(Succeed(), body)
		Expect(answer.Text).NotTo(BeEmpty())
	})

	// A small model decides itself whether to load a skill, so the test requires schema-valid answers and
	// a skillsLoaded field in every audit line, and reports how often the skill was loaded.
	It("offers a skill to a real model, and the audit line says whether it was loaded", func() {
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/smoke-skill.yaml"))
		Expect(err).NotTo(HaveOccurred())
		waitAgentReady("checker")
		ticket := `{"subject":"Invoice layout","body":"We are a Gold customer and want the invoice in a different format."}`
		answers := []string{}
		for i := range 3 {
			status, body := postBody(fmt.Sprintf("call-skill-%d", i), "http://checker/v1/interfaces/summarize/v1",
				token("caller", "crewkube.com/"+agentNS), ticket)
			Expect(status).To(Equal("200"), body)
			answers = append(answers, lastLine(body))
		}

		var audits []map[string]any
		for _, line := range strings.Split(kubectl("logs", "deployment/checker", "-c", "crewkube-gate"), "\n") {
			var entry map[string]any
			if json.Unmarshal([]byte(line), &entry) == nil && entry["msg"] == "audit" {
				audits = append(audits, entry)
			}
		}
		Expect(audits).To(HaveLen(3))
		loaded := 0
		for _, a := range audits {
			Expect(a).To(HaveKey("skillsLoaded"))
			if skills, _ := a["skillsLoaded"].([]any); len(skills) > 0 {
				loaded++
			}
		}
		AddReportEntry("skill loaded", fmt.Sprintf("%d of 3 calls; answers: %s", loaded, strings.Join(answers, " ")))
		kubectl("delete", "-f", "test/e2e/testdata/smoke-skill.yaml", "--wait")
	})
})
