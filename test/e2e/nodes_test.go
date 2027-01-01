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

// nodesOf lists the nodes of the running Pods a selector picks in a namespace, one per Pod.
func nodesOf(namespace, selector string) []string {
	out, err := utils.Run(exec.Command("kubectl", "-n", namespace, "get", "pods", "-l", selector,
		"--field-selector=status.phase=Running", "-o", "jsonpath={.items[*].spec.nodeName}"))
	Expect(err).NotTo(HaveOccurred())
	return strings.Fields(out)
}

func distinct(items []string) int {
	seen := map[string]bool{}
	for _, i := range items {
		seen[i] = true
	}
	return len(seen)
}

// make e2e-cluster runs these on three nodes (E2E_NODES): high availability means replicas on
// different nodes, and a drained node must not stop an agent.
var _ = Describe("Nodes", Label("nodes"), Ordered, func() {
	BeforeAll(func() {
		if os.Getenv("E2E_NODES") == "" {
			Skip("make e2e-cluster runs it on three nodes")
		}
		deployAgent()
		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"workload":{"replicas":2}}}`)
		Eventually(func() int { return len(nodesOf(agentNS, "crewkube.com/agent=hello")) }, "3m", "3s").Should(Equal(2))
		waitReady()
	})
	AfterAll(removeAgent)

	It("Nodes: the two replicas of the operator, the flow engine, and an agent run on two nodes", func() {
		for _, c := range []struct{ namespace, selector string }{
			{namespace, "control-plane=controller-manager"},
			{namespace, "control-plane=flow-engine"},
			{agentNS, "crewkube.com/agent=hello"},
		} {
			nodes := nodesOf(c.namespace, c.selector)
			Expect(nodes).To(HaveLen(2), c.selector)
			Expect(distinct(nodes)).To(Equal(2), "%s: both replicas on %v", c.selector, nodes)
		}
	})

	It("Nodes: draining a node keeps the agent answering; its replica comes back on another node", func() {
		node := nodesOf(agentNS, "crewkube.com/agent=hello")[0]
		drain := exec.Command("kubectl", "drain", node, "--ignore-daemonsets", "--delete-emptydir-data", "--timeout=5m",
			// Everything but the tests' bare caller Pods (kubectl run), which a drain refuses to evict without --force.
			"--pod-selector=run!=curl-caller")
		dir, _ := utils.GetProjectDir()
		drain.Dir, drain.Stdout, drain.Stderr = dir, GinkgoWriter, GinkgoWriter
		Expect(drain.Start()).To(Succeed())
		DeferCleanup(func() { _, _ = utils.Run(exec.Command("kubectl", "uncordon", node)) })
		done := make(chan error, 1)
		go func() { done <- drain.Wait() }()
		deadline := time.Now().Add(6 * time.Minute)
		var drainErr error
	watch:
		for {
			select {
			case drainErr = <-done:
				break watch
			default:
			}
			Expect(time.Now().Before(deadline)).To(BeTrue(), "the drain did not finish")
			status, body := post("during-drain", askURL, callerToken())
			Expect(status).To(Equal("200"), "a call during the drain: %s", body)
		}
		Expect(drainErr).NotTo(HaveOccurred())
		Eventually(func() []string { return nodesOf(agentNS, "crewkube.com/agent=hello") }, "3m", "3s").
			Should(And(HaveLen(2), Not(ContainElement(node))))
		status, body := post("after-drain", askURL, callerToken())
		Expect(status).To(Equal("200"), body)
	})
})
