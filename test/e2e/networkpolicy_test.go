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
	"os/exec"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// The Enforcement acceptance row relies on NetworkPolicies being enforced.
// If the test cluster's network plugin ignores them, this fails first, with a
// clear reason, instead of a misleading failure in a later test.
var _ = Describe("Test cluster", Ordered, func() {
	const ns = "e2e-networkpolicy"
	const agnhost = "registry.k8s.io/e2e-test-images/agnhost:2.53"

	kubectl := func(args ...string) (string, error) {
		return utils.Run(exec.Command("kubectl", append([]string{"-n", ns}, args...)...))
	}
	// reachable reports whether a new client Pod can open a TCP connection to the server.
	reachable := func(client string) bool {
		_, err := kubectl("run", client, "--rm", "-i", "--restart=Never", "--image="+agnhost,
			"--", "connect", "server:8080", "--timeout=5s")
		return err == nil
	}

	BeforeAll(func() {
		_, err := utils.Run(exec.Command("kubectl", "create", "ns", ns))
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() error {
			_, err := kubectl("get", "serviceaccount", "default")
			return err
		}, time.Minute, time.Second).Should(Succeed())

		_, err = kubectl("run", "server", "--image="+agnhost, "--labels=app=server", "--port=8080",
			"--", "netexec", "--http-port=8080")
		Expect(err).NotTo(HaveOccurred())
		_, err = kubectl("expose", "pod", "server", "--port=8080")
		Expect(err).NotTo(HaveOccurred())
		_, err = kubectl("wait", "--for=condition=Ready", "pod/server", "--timeout=3m")
		Expect(err).NotTo(HaveOccurred())
	})

	AfterAll(func() {
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", ns, "--wait=false"))
	})

	It("enforces NetworkPolicies", func() {
		Expect(reachable("client-before")).To(BeTrue(), "the server must be reachable without a policy")

		cmd := exec.Command("kubectl", "-n", ns, "apply", "-f", "-")
		cmd.Stdin = strings.NewReader(`apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: deny-all-ingress
spec:
  podSelector: {}
  policyTypes:
    - Ingress
`)
		_, err := utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())

		Eventually(func() bool { return reachable("client-after") }, time.Minute, 5*time.Second).
			Should(BeFalse(), "a deny-all NetworkPolicy must block the server; the cluster's network plugin does not enforce NetworkPolicies")
	})
})
