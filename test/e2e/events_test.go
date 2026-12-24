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
	"os/exec"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

const knativeRelease = "https://github.com/knative/eventing/releases/download/knative-v1.24.1/"

// The PingSource posts a CloudEvent every minute with its own OIDC identity, for the namespace audience.
const pingSource = `apiVersion: sources.knative.dev/v1
kind: PingSource
metadata:
  name: alerts
  namespace: crewkube-demo
spec:
  schedule: "* * * * *"
  contentType: application/json
  data: '{"prompt":"Disk almost full on node-1"}'
  sink:
    uri: http://alerts.crewkube-demo.svc/v1/interfaces/ask/v1
    audience: crewkube.com/crewkube-demo
`

func alertsAgent(sender string) string {
	return fmt.Sprintf(`apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: alerts
  namespace: crewkube-demo
spec:
  instructions: Explain the alert in one sentence.
  model:
    provider: local
    name: qwen3:0.6b
  callers:
    - serviceAccount: %s
    - serviceAccount: caller
`, sender)
}

// Acceptance row Events (0001 §13): Knative Eventing with its OIDC sender identity.
var _ = Describe("Events", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		for _, f := range []string{"eventing-crds.yaml", "eventing-core.yaml"} {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-f", knativeRelease+f))
			Expect(err).NotTo(HaveOccurred())
		}
		_, err := utils.Run(exec.Command("kubectl", "-n", "knative-eventing", "patch", "configmap", "config-features",
			"--type=merge", "-p", `{"data":{"authentication-oidc":"enabled"}}`))
		Expect(err).NotTo(HaveOccurred())
		for _, d := range []string{"eventing-controller", "eventing-webhook"} {
			_, err := utils.Run(exec.Command("kubectl", "-n", "knative-eventing", "rollout", "status", "deployment/"+d,
				"--timeout=5m"))
			Expect(err).NotTo(HaveOccurred())
		}
	})
	AfterAll(func() {
		removeAgent()
		for _, f := range []string{"eventing-core.yaml", "eventing-crds.yaml"} {
			_, _ = utils.Run(exec.Command("kubectl", "delete", "--ignore-not-found", "--wait=false", "-f", knativeRelease+f))
		}
	})

	It("Events: a Knative source calls with its own identity; a redelivered CloudEvent returns its run", func() {
		Eventually(func() error { // the eventing webhook may need a moment after its rollout
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(pingSource)
			_, err := utils.Run(cmd)
			return err
		}, "2m", "5s").Should(Succeed())
		var sender string
		Eventually(func() string {
			sender = kubectl("get", "pingsource", "alerts", "-o", "jsonpath={.status.auth.serviceAccountName}")
			return sender
		}, "2m", "3s").ShouldNot(BeEmpty())
		applyStdin(alertsAgent(sender))
		waitAgentReady("alerts")

		// The next minute's event arrives as an async run of the source's ServiceAccount, and succeeds.
		subject := "system:serviceaccount:" + agentNS + ":" + sender
		Eventually(func() string {
			return kubectl("get", "agentruns", "-l", "crewkube.com/agent=alerts", "-o",
				`jsonpath={range .items[*]}{.spec.caller} {.status.phase}{"\n"}{end}`)
		}, "4m", "5s").Should(ContainSubstring(subject + " Succeeded"))

		// The same event delivered twice is one run.
		event := []string{"-H", "Authorization: Bearer " + callerToken(), "-H", "Content-Type: application/json",
			"-H", "Ce-Specversion: 1.0", "-H", "Ce-Type: alert", "-H", "Ce-Source: /alertmanager", "-H", "Ce-Id: a-1",
			"-d", `{"prompt":"Disk almost full on node-2"}`, "http://alerts/v1/interfaces/ask/v1"}
		status, first := curlAs("event-1", "", event...)
		Expect(status).To(Equal("202"), first)
		status, again := curlAs("event-2", "", event...)
		Expect(status).To(Equal("202"), again)
		runID := regexp.MustCompile(`"runId":"([0-9a-f]+)"`)
		Expect(runID.FindStringSubmatch(first)).To(HaveLen(2), first)
		Expect(runID.FindStringSubmatch(again)).To(Equal(runID.FindStringSubmatch(first)))
	})
})
