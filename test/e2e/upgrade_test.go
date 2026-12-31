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
	"os"
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// upgradeFrom is the published release make upgrade-test starts from (E2E_UPGRADE_FROM, such as
// 0.6.0); the suite then installs that chart from ghcr.io instead of the one in the working tree.
var upgradeFrom = strings.TrimPrefix(os.Getenv("E2E_UPGRADE_FROM"), "v")

// installPublished installs the published chart of upgradeFrom, with its own images from ghcr.io.
func installPublished() error {
	runner := "runner-nano"
	if v := strings.Split(upgradeFrom, "."); len(v) > 1 && v[0] == "0" && len(v[1]) == 1 && v[1] <= "6" {
		runner = "runner" // releases up to 0.6 named nano's image runner
	}
	for _, name := range []string{"operator", "gate", runner} {
		loadFromHost("ghcr.io/crewkube/" + name + ":" + upgradeFrom)
	}
	_, err := utils.Run(exec.Command("helm", "install", "crewkube", "oci://ghcr.io/crewkube/charts/crewkube",
		"--version", upgradeFrom, "--namespace", namespace, "--wait", "--timeout", "5m"))
	return err
}

var _ = Describe("Upgrade", Label("upgrade"), Ordered, func() {
	BeforeAll(func() {
		if upgradeFrom == "" {
			Skip("make upgrade-test FROM=<release> runs it")
		}
		deployAgent()
	})
	AfterAll(removeAgent)

	It("Upgrade: from the published release, with the guide's commands; agents stay Ready and answering, and runs survive", func() {
		status, body := post("before-upgrade", askURL, callerToken())
		Expect(status).To(Equal("200"), body)
		id := startRun("run-before-upgrade", askURL)
		Eventually(runPhase(id), "1m", "2s").Should(Equal("Succeeded"))
		imagesBefore := kubectl("get", "agent", "hello", "-o", "jsonpath={.status.images}")

		By("step 2 of the guide: the new CRDs, before the operator that needs them")
		_, err := utils.Run(exec.Command("kubectl", "apply", "--server-side", "--force-conflicts", "-f", "charts/crewkube/crds/"))
		Expect(err).NotTo(HaveOccurred())

		By("step 3: the new chart, keeping the install's values; the agent keeps answering meanwhile")
		upgrade := exec.Command("helm", "upgrade", "crewkube", "charts/crewkube", "--namespace", namespace,
			"--reset-then-reuse-values", "--set", "images.registry=ghcr.io/crewkube", "--set", "images.tag=dev",
			"--wait", "--timeout", "5m")
		dir, _ := utils.GetProjectDir()
		upgrade.Dir = dir
		Expect(upgrade.Start()).To(Succeed())
		done := make(chan error, 1)
		go func() { done <- upgrade.Wait() }()
		var upgradeErr error
		deadline := time.Now().Add(8 * time.Minute)
	watch:
		for {
			select {
			case upgradeErr = <-done:
				break watch
			default:
			}
			Expect(time.Now().Before(deadline)).To(BeTrue(), "the upgrade did not finish")
			ready := kubectl("get", "agent", "hello", "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status}`)
			Expect(ready).To(Equal("True"), "the agent stays Ready during the upgrade")
			status, body := post("during-upgrade", askURL, callerToken())
			Expect(status).To(Equal("200"), "a call during the upgrade: %s", body)
		}
		Expect(upgradeErr).NotTo(HaveOccurred())
		_, err = utils.Run(exec.Command("kubectl", "-n", namespace, "rollout", "status",
			"deployment/crewkube-controller-manager", "--timeout=3m"))
		Expect(err).NotTo(HaveOccurred())

		By("step 5: the agent is on the new images, Ready, and answers; the earlier run is still there")
		Eventually(func() string { return kubectl("get", "agent", "hello", "-o", "jsonpath={.status.images}") },
			"5m", "5s").ShouldNot(Equal(imagesBefore))
		waitReady()
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		status, body = post("after-upgrade", askURL, callerToken())
		Expect(status).To(Equal("200"), body)
		Expect(runPhase(id)()).To(Equal("Succeeded"))
		after := startRun("run-after-upgrade", askURL)
		Eventually(runPhase(after), "1m", "2s").Should(Equal("Succeeded"))
	})
})
