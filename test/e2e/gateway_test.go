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
	"strings"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"

	"github.com/crewkube/crewkube/test/utils"
)

const gatewayURL = "http://crewkube-model-gateway/providers/keyed/chat/completions"

// curlAs runs curl in a Pod with the given labels and returns the HTTP status and body; status 000
// means no connection. Pods labeled as an agent get that agent's NetworkPolicies.
//
// The output is read from the finished Pod's log: kubectl run -i can attach after a short-lived container
// has exited and then shows none of it, and sending the request again would repeat it (a session turn
// twice). Each Pod gets a new name, so a Pod still being deleted never collides with the next call.
func curlAs(name, podLabels string, args ...string) (string, string) {
	return curlIn(agentNS, name, podLabels, args...)
}

// curlIn is curlAs in another namespace.
func curlIn(namespace, name, podLabels string, args ...string) (string, string) {
	if podLabels == "" {
		return curlExec(namespace, args...)
	}
	pod := fmt.Sprintf("%s-%d", name, curlPods.Add(1))
	run := []string{"-n", namespace, "run", pod, "--restart=Never", "--image=" + curlImage}
	if podLabels != "" {
		run = append(run, "--labels="+podLabels)
	}
	run = append(run, "--", "-s", "--connect-timeout", "5", "--max-time", "120", "-w", "\nSTATUS=%{http_code}\n")
	if _, err := utils.Run(exec.Command("kubectl", append(run, args...)...)); err != nil {
		return "", err.Error()
	}
	defer func() {
		_, _ = utils.Run(exec.Command("kubectl", "-n", namespace, "delete", "pod", pod, "--wait=false"))
	}()
	// curl ends within its max time; the rest is for pulling the image and starting the Pod.
	for deadline := time.Now().Add(4 * time.Minute); time.Now().Before(deadline); time.Sleep(time.Second) {
		phase, _ := exec.Command("kubectl", "-n", namespace, "get", "pod", pod, "-o", "jsonpath={.status.phase}").Output() // unlogged
		if p := corev1.PodPhase(phase); p == corev1.PodSucceeded || p == corev1.PodFailed {
			break
		}
	}
	out, _ := utils.Run(exec.Command("kubectl", "-n", namespace, "logs", pod))
	if m := statusLine.FindStringSubmatchIndex(out); m != nil {
		return out[m[2]:m[3]], strings.TrimSpace(out[:m[0]])
	}
	return "", out
}

// curlPods numbers the curl Pods of this test process.
var curlPods atomic.Int64

// curlExec sends a call without Pod labels from the namespace's long-lived caller Pod: starting a Pod per
// call took most of the suite's time. Calls with labels keep a Pod of their own, because the labels make it
// look like an agent's Pod to NetworkPolicies and selectors, and it must not outlive its call.
func curlExec(namespace string, args ...string) (string, string) {
	pod, err := callerPod(namespace)
	if err != nil {
		return "", err.Error()
	}
	cmd := append([]string{"-n", namespace, "exec", pod, "--", "curl", "-s", "--connect-timeout", "5", "--max-time", "120",
		"-w", "\nSTATUS=%{http_code}\n"}, args...)
	out, _ := utils.Run(exec.Command("kubectl", cmd...)) // curl's own failures still print the status line
	if m := statusLine.FindStringSubmatchIndex(out); m != nil {
		return out[m[2]:m[3]], strings.TrimSpace(out[:m[0]])
	}
	return "", out
}

// callerPods serializes creating the caller Pods: specs send concurrent calls.
var callerPods sync.Mutex

// callerPod returns the namespace's caller Pod, creating it when it is not running (first call, or its
// namespace was deleted and created again).
func callerPod(namespace string) (string, error) {
	const pod = "curl-caller"
	callerPods.Lock()
	defer callerPods.Unlock()
	phase, _ := exec.Command("kubectl", "-n", namespace, "get", "pod", pod, "-o", "jsonpath={.status.phase}").Output() // unlogged
	if string(phase) == string(corev1.PodRunning) {
		return pod, nil
	}
	_, _ = utils.Run(exec.Command("kubectl", "-n", namespace, "delete", "pod", pod, "--ignore-not-found", "--wait"))
	// No grace period: sleep ignores SIGTERM, and a namespace deletion would wait for it.
	_, err := utils.Run(exec.Command("kubectl", "-n", namespace, "run", pod, "--restart=Never", "--image="+curlImage,
		`--overrides={"spec":{"terminationGracePeriodSeconds":0}}`, "--command", "--", "sleep", "86400"))
	if err == nil {
		_, err = utils.Run(exec.Command("kubectl", "-n", namespace, "wait", "--for=condition=Ready", "pod/"+pod, "--timeout=4m"))
	}
	return pod, err
}

const chatBody = `{"model":"qwen3:0.6b","messages":[{"role":"user","content":"hi"}]}`

// Acceptance rows Model gateway and Enforcement (0001 §13), and Secret reference.
var _ = Describe("Model gateway", Ordered, func() {
	agentPod := "app.kubernetes.io/name=crewkube-agent,crewkube.com/agent=gated"

	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/gateway.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/keyed-model", "--timeout=3m")
		waitAgentReady("gated")
		waitAgentReady("messages")
	})
	AfterAll(removeAgent)

	It("lets an agent use a provider that needs a key, through the gateway", func() {
		status, body := post("call-gated", "http://gated/v1/interfaces/ask/v1", token("caller", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring("Hello from the fake model"))
		Expect(kubectl("get", "modelprovider", "keyed", "-o", "jsonpath={.status.gateway}/{.status.usedBy}")).To(Equal("true/1"))
	})

	// The same instructions and interface as gated, on a second provider with the other API shape.
	It("Portability: the same task and interface pass on a second provider, over the Anthropic Messages API", func() {
		status, body := post("call-messages", "http://messages/v1/interfaces/ask/v1", token("caller", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring("Hello from the fake model"))

		// nano streams over the Messages API too: the text arrives in deltas before the output.
		status, body = curlAs("stream-messages", "", "-N", "-H", "Accept: text/event-stream", "-H", "Content-Type: application/json",
			"-H", "Authorization: Bearer "+token("caller", "crewkube.com/"+agentNS), "-d", `{"prompt":"Say hello"}`,
			"http://messages/v1/interfaces/ask/v1")
		Expect(status).To(Equal("200"), body)
		delta, output := strings.Index(body, "event: delta\n"), strings.Index(body, "event: output\n")
		Expect(delta).To(BeNumerically(">=", 0), body)
		Expect(output).To(BeNumerically(">", delta), body)
		Expect(body[output:]).To(ContainSubstring("Hello from the fake model"))
	})

	It("refuses a call without a gate token of an Agent its provider admits", func() {
		audience := "crewkube.com/" + agentNS + "/model-gateway"
		status, body := curlAs("gw-anonymous", agentPod, "-H", "Content-Type: application/json", "-d", chatBody, gatewayURL)
		Expect(status).To(Equal("401"), body)
		status, body = curlAs("gw-stranger", agentPod, "-H", "Content-Type: application/json", "-d", chatBody,
			"-H", "Authorization: Bearer "+token("stranger", audience), gatewayURL)
		Expect(status).To(Equal("403"), body)
		status, body = curlAs("gw-wrong-audience", agentPod, "-H", "Content-Type: application/json", "-d", chatBody,
			"-H", "Authorization: Bearer "+token("gated", "crewkube.com/"+agentNS), gatewayURL)
		Expect(status).To(Equal("401"), body)
	})

	It("passes answers, including streams, through unchanged", func() {
		bearer := "Authorization: Bearer " + token("gated", "crewkube.com/"+agentNS+"/model-gateway")
		status, body := curlAs("gw-call", agentPod, "-H", "Content-Type: application/json", "-d", chatBody, "-H", bearer, gatewayURL)
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring(`"content":"Hello from the fake model"`))

		stream := strings.Replace(chatBody, `{"model"`, `{"stream":true,"model"`, 1)
		status, body = curlAs("gw-stream", agentPod, "-N", "-H", "Content-Type: application/json", "-d", stream, "-H", bearer, gatewayURL)
		Expect(status).To(Equal("200"), body)
		Expect(strings.Count(body, "data: ")).To(Equal(4), body)
		// The fake model sends its text in two halves, then the finish reason.
		Expect(body).To(ContainSubstring(`"delta":{"content":"Hello from t"}`))
		Expect(body).To(ContainSubstring(`"delta":{"content":"he fake model"}`))
		Expect(body).To(HaveSuffix("data: [DONE]"))
	})

	It("keeps serving calls while one of its two replicas stops", func() {
		duringReplicaStop(agentNS, "app.kubernetes.io/name=crewkube-model-gateway", func(i int) (string, string) {
			return post(fmt.Sprint("call-gw-ha-", i), "http://gated/v1/interfaces/ask/v1", token("caller", "crewkube.com/"+agentNS))
		})
	})

	It("is reachable only from agent Pods", func() {
		status, _ := curlAs("gw-outsider", "", "-H", "Content-Type: application/json", "-d", chatBody, gatewayURL)
		Expect(status).To(Equal("000"))
	})

	It("keeps keys out of agent Pods: no container holds one", func() {
		pod := kubectl("get", "pod", "-l", "crewkube.com/agent=gated", "-o", "json")
		Expect(pod).NotTo(ContainSubstring("keyed-model-key"))
		Expect(pod).NotTo(ContainSubstring("secretKeyRef"))
	})

	It("lets agent Pods reach only their declared destinations, never the internet", func() {
		kubectl("run", "egress-probe", "--labels="+agentPod, "--image="+curlImage, "--restart=Never",
			"--command", "--", "sleep", "600")
		DeferCleanup(func() { kubectl("delete", "pod", "egress-probe", "--grace-period=0", "--wait=false") })
		kubectl("wait", "pod/egress-probe", "--for=condition=Ready", "--timeout=2m")
		probe := func(url string) func() string {
			return func() string {
				out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "exec", "egress-probe", "--",
					"curl", "-s", "-o", "/dev/null", "-w", "%{http_code}", "--connect-timeout", "5", url))
				return out[:min(3, len(out))] // curl's status; kubectl adds its own message on a failed command
			}
		}
		// A network plugin applies a policy to a new Pod a moment after it starts; then it must hold.
		for _, url := range []string{
			"https://1.1.1.1",                        // the internet
			"http://keyed-model/v1/chat/completions", // the provider itself: the agent reaches it only through the gateway
			"http://hello/health/ready",              // another agent, not one of its tools
			"http://fakemodel/v1/models",             // another agent's model
		} {
			Eventually(probe(url), "1m", "5s").Should(Equal("000"), url)
			Consistently(probe(url), "10s", "5s").Should(Equal("000"), url)
		}
		// Its declared destination, the namespace's model gateway, answers; it refuses the probe, which has no token.
		Eventually(probe(gatewayURL), "1m", "5s").ShouldNot(Equal("000"))
	})

	It("uses a Secret only if its usable-by annotation allows the provider", func() {
		Eventually(reason("modelprovider", "unusable", "Ready"), "1m", "2s").Should(Equal("False/SecretNotUsable"))
	})

	It("refuses a direct apply by a user who cannot read the referenced Secret", func() {
		provider := fmt.Sprintf(`{"apiVersion":"crewkube.com/v1beta1","kind":"ModelProvider",`+
			`"metadata":{"name":"sneaky","namespace":"%s"},"spec":{"type":"openai",`+
			`"credentialRef":{"name":"keyed-model-key","key":"api-key"}}}`, agentNS)
		cmd := exec.Command("kubectl", "create", "--as=system:serviceaccount:"+agentNS+":stranger", "-f", "-")
		cmd.Stdin = strings.NewReader(provider)
		_, err := utils.Run(cmd)
		Expect(err).To(MatchError(ContainSubstring("you cannot read Secret keyed-model-key")))
	})

	It("refuses a Skill whose pull secret its author cannot read", func() {
		skill := fmt.Sprintf(`{"apiVersion":"crewkube.com/v1beta1","kind":"Skill",`+
			`"metadata":{"name":"sneaky","namespace":"%s"},"spec":{"source":{"oci":{`+
			`"reference":"registry.skills.svc:5000/team/skill@sha256:%s","pullSecretRef":{"name":"keyed-model-key"}}}}}`,
			agentNS, strings.Repeat("0", 64))
		cmd := exec.Command("kubectl", "create", "--as=system:serviceaccount:"+agentNS+":stranger", "-f", "-")
		cmd.Stdin = strings.NewReader(skill)
		_, err := utils.Run(cmd)
		Expect(err).To(MatchError(ContainSubstring("you cannot read Secret keyed-model-key")))
	})

	It("uses a rotated key without a restart of the gateway or the agent", func() {
		gatewayPods := func() string {
			return kubectl("get", "pods", "-l", "app.kubernetes.io/name=crewkube-model-gateway",
				"--sort-by=.metadata.uid", "-o", "jsonpath={.items[*].metadata.uid}")
		}
		before := gatewayPods()
		// The provider takes only the new key from now on: the fake model reads it at start.
		kubectl("patch", "secret", "keyed-model-key", "--type=merge", "-p", `{"stringData":{"api-key":"sk-e2e-rotated"}}`)
		kubectl("rollout", "restart", "deployment/keyed-model")
		kubectl("rollout", "status", "deployment/keyed-model", "--timeout=3m")
		// The kubelet updates the mounted Secret within its sync period; the gateway reads it per call.
		Eventually(func() string {
			status, body := post("call-rotated", "http://gated/v1/interfaces/ask/v1", token("caller", "crewkube.com/"+agentNS))
			return status + " " + body
		}, "3m", "5s").Should(And(HavePrefix("200 "), ContainSubstring("Hello from the fake model")))
		Expect(gatewayPods()).To(Equal(before))
	})
})
