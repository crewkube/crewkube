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

// lazyPods counts the OnDemand agent's Pods that are not terminating.
func lazyPods() []string {
	var pods []string
	for line := range strings.Lines(kubectl("get", "pods", "-l", "crewkube.com/agent=lazy", "-o",
		`jsonpath={range .items[*]}{.metadata.name} {.metadata.deletionTimestamp}{"\n"}{end}`)) {
		if name, deleting, _ := strings.Cut(strings.TrimSpace(line), " "); name != "" && deleting == "" {
			pods = append(pods, name)
		}
	}
	return pods
}

// Acceptance row OnDemand (0001 §13): KEDA and its HTTP add-on scale an agent from zero for a call and a queued run.
var _ = Describe("OnDemand", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		for _, args := range [][]string{
			{"repo", "add", "kedacore", "https://kedacore.github.io/charts", "--force-update"},
			{"upgrade", "--install", "keda", "kedacore/keda", "--version", "2.21.2", "-n", "keda", "--create-namespace",
				"--wait", "--timeout", "5m"},
			{"upgrade", "--install", "http-add-on", "kedacore/keda-add-ons-http", "--version", "0.16.0", "-n", "keda",
				"--set", "interceptor.replicas.min=1", "--wait", "--timeout", "5m"},
		} {
			_, err := utils.Run(exec.Command("helm", args...))
			Expect(err).NotTo(HaveOccurred())
		}
	})
	AfterAll(func() {
		removeAgent()
		_, _ = utils.Run(exec.Command("kubectl", "delete", "--ignore-not-found", "-f", "test/e2e/testdata/ondemand.yaml"))
		// KEDA's cluster-scoped parts first: an APIService without its Service blocks every namespace deletion.
		_, _ = utils.Run(exec.Command("kubectl", "delete", "--ignore-not-found", "apiservice/v1beta1.external.metrics.k8s.io",
			"validatingwebhookconfiguration/keda-admission"))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "namespace", "keda", "--ignore-not-found", "--wait=false"))
	})

	It("OnDemand: a call starts the agent from zero, a queued run keeps it, and it scales to zero when idle", func() {
		Eventually(func() error { // KEDA's webhook may need a moment after its rollout
			_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/ondemand.yaml"))
			return err
		}, "2m", "5s").Should(Succeed())
		kubectl("rollout", "status", "deployment/fakemodel-lazy", "--timeout=3m")
		Eventually(func() string {
			return kubectl("get", "agent", "lazy", "-o", `jsonpath={.status.conditions[?(@.type=="WorkloadReady")].reason}`)
		}, "4m", "2s").Should(Equal("ScaledToZero"))
		Expect(lazyPods()).To(BeEmpty())

		By("a call through the agent's usual address waits for the first Pod")
		status, body := curlAs("lazy-call", "", "-H", "Authorization: Bearer "+callerToken(),
			"-H", "Content-Type: application/json", "-d", `{"prompt":"Say hello"}`, "http://lazy/v1/interfaces/ask/v1")
		Expect(status).To(Equal("200"), body)
		Expect(lazyPods()).NotTo(BeEmpty())

		By("idle, it scales to zero")
		Eventually(lazyPods, "3m", "5s").Should(BeEmpty())

		By("an async run outlives the idle timeout: its queued-run count keeps the Pod")
		id := startRun("lazy-run", "http://lazy/v1/interfaces/ask/v1")
		Eventually(runPhase(id), "3m", "3s").Should(Equal("Succeeded"))
		Eventually(lazyPods, "3m", "5s").Should(BeEmpty())
	})
})
