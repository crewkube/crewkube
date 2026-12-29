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
	"slices"
	"strings"

	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// Lease names of the operator and the flow engine.
const (
	operatorLease   = "34eb993b.com"
	flowEngineLease = "crewkube-flow-engine"
)

// leader returns the Pod that holds a Lease in the CrewKube namespace.
func leader(lease string) string {
	out, _ := utils.Run(exec.Command("kubectl", "-n", namespace, "get", "lease", lease, "-o", "jsonpath={.spec.holderIdentity}"))
	pod, _, _ := strings.Cut(out, "_") // empty while a released lease waits for the next leader
	return pod
}

// redeploy upgrades the chart with make deploy and waits until the replaced operator Pods are gone and a
// new one leads: until then the old leader may still reconcile with the old settings.
func redeploy(args ...string) error {
	if _, err := utils.Run(exec.Command("make", append([]string{"deploy"}, args...)...)); err != nil {
		return err
	}
	Eventually(func() bool {
		out, _ := utils.Run(exec.Command("kubectl", "-n", namespace, "get", "pods", "-l", "control-plane=controller-manager",
			"-o", "jsonpath={.items[*].metadata.name}"))
		pods := strings.Fields(out)
		return len(pods) == 2 && slices.Contains(pods, leader(operatorLease))
	}, "2m", "2s").Should(BeTrue(), "the new operator Pods lead")
	return nil
}

// replicas returns the names of the Pods with the label selector that are not stopping.
func replicas(ns, selector string) []string {
	out, err := utils.Run(exec.Command("kubectl", "-n", ns, "get", "pods", "-l", selector, "-o",
		`go-template={{range .items}}{{if not .metadata.deletionTimestamp}}{{.metadata.name}}{{"\n"}}{{end}}{{end}}`))
	Expect(err).NotTo(HaveOccurred())
	return utils.GetNonEmptyLines(out)
}

// stopReplica deletes a Pod without waiting, so what follows runs while it stops.
func stopReplica(ns, pod string) {
	_, err := utils.Run(exec.Command("kubectl", "-n", ns, "delete", "pod", pod, "--wait=false"))
	Expect(err).NotTo(HaveOccurred())
}

// duringReplicaStop stops one of the two replicas with the selector and calls while it stops and its
// replacement starts: every call must succeed.
func duringReplicaStop(ns, selector string, call func(i int) (string, string)) {
	pods := replicas(ns, selector)
	Expect(pods).To(HaveLen(2), "two replicas")
	stopReplica(ns, pods[0])
	for i := range 4 {
		status, body := call(i)
		Expect(status).To(Equal("200"), body)
	}
	Eventually(func() []string { return replicas(ns, selector) }, "2m", "2s").Should(HaveLen(2))
}
