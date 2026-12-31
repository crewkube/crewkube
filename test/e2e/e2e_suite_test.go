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
	"os"
	"os/exec"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// TestE2E runs the e2e test suite to validate the solution in an isolated environment.
// The default setup requires Kind and CertManager.
//
// To enable kubectl kuberc (use custom kubectl configurations), set: KUBECTL_KUBERC=true
// By default, kuberc is disabled to ensure consistent test behavior across different environments.
// To skip CertManager installation, set: CERT_MANAGER_INSTALL_SKIP=true
func TestE2E(t *testing.T) {
	RegisterFailHandler(Fail)
	_, _ = fmt.Fprintf(GinkgoWriter, "Starting crewkube e2e test suite\n")
	RunSpecs(t, "e2e suite")
}

var _ = BeforeSuite(func() {
	configureKubectlKubeRC()

	By("building the operator, gate, runner-nano, and test fake images and loading them into kind")
	_, err := utils.Run(exec.Command("make", "docker-build"))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	for _, name := range []string{"operator", "gate", "runner-nano", "fakemodel", "fakemcp", "checkpointrunner"} {
		ExpectWithOffset(1, utils.LoadImageToKindClusterWithName("ghcr.io/crewkube/"+name+":dev")).To(Succeed())
	}

	By("installing the Helm chart into a namespace with the restricted security policy")
	_, err = utils.Run(exec.Command("kubectl", "create", "ns", namespace))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	_, err = utils.Run(exec.Command("kubectl", "label", "--overwrite", "ns", namespace,
		"pod-security.kubernetes.io/enforce=restricted"))
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	started := time.Now()
	if upgradeFrom != "" {
		err = installPublished() // make upgrade-test: the published release first, the working tree's chart later
	} else {
		_, err = utils.Run(exec.Command("make", "deploy"))
	}
	if err != nil {
		// The cluster is deleted after a failed run: keep why the operator did not become ready.
		for _, args := range [][]string{
			{"-n", "crewkube-system", "describe", "pods"},
			{"-n", "crewkube-system", "logs", "-l", "control-plane=controller-manager", "--prefix", "--all-containers", "--tail=100"},
			{"-n", "crewkube-system", "logs", "-l", "control-plane=controller-manager", "--prefix", "--all-containers", "--previous", "--tail=50"},
			{"get", "events", "-A", "--field-selector=type=Warning"},
		} {
			out, _ := utils.Run(exec.Command("kubectl", args...))
			_, _ = fmt.Fprintf(GinkgoWriter, "kubectl %v:\n%s\n", args, out)
		}
	}
	ExpectWithOffset(1, err).NotTo(HaveOccurred())
	chartInstall = time.Since(started)

	By("preparing the Pod Security check of generated Pods")
	setupPodSecurityCheck()
})

// chartInstall is how long the Helm install took, until the operator was ready (acceptance row First agent).
var chartInstall time.Duration

var _ = AfterSuite(func() {
	_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", podSecurityNS))
	uninstallLikeTheGuide()
})

// Disable kubectl kuberc by default for test isolation.
// This prevents local kubectl configurations from affecting test behavior.
// To enable kuberc, set: KUBECTL_KUBERC=true
func configureKubectlKubeRC() {
	if os.Getenv("KUBECTL_KUBERC") != "true" {
		By("disabling kubectl kuberc for test isolation")
		err := os.Setenv("KUBECTL_KUBERC", "false")
		ExpectWithOffset(1, err).NotTo(HaveOccurred(), "Failed to disable kubectl kuberc")
		_, _ = fmt.Fprintf(GinkgoWriter,
			"kubectl kuberc disabled for consistent test behavior (override with KUBECTL_KUBERC=true)\n")
	} else {
		_, _ = fmt.Fprintf(GinkgoWriter, "kubectl kuberc enabled (KUBECTL_KUBERC=true)\n")
	}
}
