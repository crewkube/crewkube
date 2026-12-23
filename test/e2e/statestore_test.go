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

// stateStore is a StateStore serving sessions from the test Redis as user.
func stateStore(name, user, secret string) string {
	return `apiVersion: crewkube.com/v1alpha1
kind: StateStore
metadata:
  name: ` + name + `
  namespace: crewkube-demo
spec:
  type: redis
  url: redis://redis.crewkube-demo.svc:6379
  username: ` + user + `
  credentialRef:
    name: ` + secret + `
    key: password
  serves: [sessions]
`
}

func applyStdin(yaml string) {
	cmd := exec.Command("kubectl", "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(yaml)
	_, err := utils.Run(cmd)
	Expect(err).NotTo(HaveOccurred())
}

// Acceptance row State store (0001 §13); its session part comes with sessions.
var _ = Describe("StateStore", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/statestore.yaml"))
		Expect(err).NotTo(HaveOccurred())
		kubectl("rollout", "status", "deployment/redis", "--timeout=3m")
	})
	AfterAll(removeAgent)

	It("State store: a credential that reaches outside its prefix is not ready; a second store for sessions reports StoreConflict", func() {
		applyStdin(stateStore("wide", "wide", "redis-wide"))
		Eventually(reason("statestore", "wide", "Ready"), "1m", "2s").Should(Equal("False/StoreNotIsolated"))
		kubectl("delete", "statestore", "wide")

		applyStdin(stateStore("sessions", "crewkube-demo-sessions", "redis-sessions"))
		Eventually(reason("statestore", "sessions", "Ready"), "1m", "2s").Should(Equal("True/Ready"))
		time.Sleep(time.Second) // creation timestamps have a resolution of one second; a tie goes by name
		applyStdin(stateStore("second", "crewkube-demo-sessions", "redis-sessions"))
		Eventually(reason("statestore", "second", "Ready"), "1m", "2s").Should(Equal("False/StoreConflict"))
		Expect(message("statestore", "second", "Ready")).To(ContainSubstring("sessions is served by StateStore sessions"))
		Expect(reason("statestore", "sessions", "Ready")()).To(Equal("True/Ready"))
		Expect(kubectl("get", "statestore", "sessions", "-o", "jsonpath={.status.serves}")).To(Equal(`["sessions"]`))
	})
})
