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

// uninstallLikeTheGuide removes CrewKube at the end of the suite with the commands of
// docs/guides/uninstall.md, after deleting a namespace that still holds a running agent: each
// step must succeed within its bound and leave nothing of CrewKube behind.
func uninstallLikeTheGuide() {
	sh := func(script string, bound time.Duration) string {
		started := time.Now()
		out, err := utils.Run(exec.Command("bash", "-c", "set -euo pipefail\n"+script))
		Expect(err).NotTo(HaveOccurred(), script)
		Expect(time.Since(started)).To(BeNumerically("<", bound), "took too long: %s", script)
		return out
	}

	// The metrics spec's own binding is the suite's, not CrewKube's.
	_, _ = utils.Run(exec.Command("kubectl", "delete", "clusterrolebinding", metricsRoleBindingName, "--ignore-not-found"))

	By("deleting a namespace that still holds a running agent")
	Eventually(func() error {
		_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "hack/demo/agent.yaml"))
		return err
	}, "1m", "3s").Should(Succeed())
	waitReady()
	sh("kubectl delete ns "+agentNS+" --wait --timeout=2m", 2*time.Minute)

	By("step 1 of the guide: every CrewKube resource, while the operator runs")
	sh(`kinds=$(kubectl api-resources --api-group=crewkube.com -o name | paste -sd, -)
kubectl delete "$kinds" --all --all-namespaces --wait --timeout=3m`, 3*time.Minute)
	Eventually(func() string {
		out, _ := utils.Run(exec.Command("kubectl", "get", "deployments,jobs,cronjobs", "--all-namespaces",
			"-l", "app.kubernetes.io/managed-by=crewkube", "-o", "name"))
		return out
	}, "2m", "3s").Should(BeEmpty())

	By("steps 2 and 3: the chart, its namespace, and the CRDs")
	sh("helm uninstall crewkube --namespace "+namespace+" --wait --timeout 3m", 3*time.Minute)
	sh("kubectl delete namespace "+namespace+" --wait --timeout=2m", 2*time.Minute)
	sh(`kubectl get crd -o name | grep '\.crewkube\.com$' | xargs kubectl delete --timeout=2m`, 2*time.Minute)

	By("step 4: nothing is left")
	out := sh(`kubectl get deployments,services,configmaps,serviceaccounts,roles,rolebindings,networkpolicies \
  --all-namespaces -l app.kubernetes.io/managed-by=crewkube -o name
kubectl get crd -o name | grep '\.crewkube\.com$' || true
kubectl get validatingwebhookconfigurations,mutatingwebhookconfigurations,clusterroles,clusterrolebindings -o name | grep crewkube || true`,
		time.Minute)
	Expect(strings.TrimSpace(out)).To(BeEmpty())
}
