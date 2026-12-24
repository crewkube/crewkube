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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// Acceptance row Evaluation (0001 §13, proposal 0004 §3).
var _ = Describe("Evaluation", Ordered, func() {
	BeforeAll(func() {
		deployAgent()
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/evaluation.yaml"))
			return err
		}, "1m", "3s").Should(Succeed())
		kubectl("rollout", "status", "deployment/fakemodel-incident", "--timeout=3m")
		waitAgentReady("classify")
	})
	AfterAll(func() {
		if CurrentSpecReport().Failed() {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "logs", "-l", "crewkube.com/evaluation-job", "--tail=50", "--prefix"))
			_, _ = fmt.Fprintf(GinkgoWriter, "evaluation job logs:\n%s", out)
			out, _ = utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "logs", "deployment/crewkube-controller-manager", "--tail=100"))
			_, _ = fmt.Fprintf(GinkgoWriter, "operator logs:\n%s", out)
		}
		_, _ = utils.Run(exec.Command("kubectl", "delete", "--ignore-not-found", "-f", "test/e2e/testdata/evaluation.yaml"))
		removeAgent()
	})

	phase := func(name string) func() string {
		return func() string {
			return kubectl("get", "agentevaluation", name, "-o", "jsonpath={.status.phase}/{.status.revision}")
		}
	}
	revision := func() string { return kubectl("get", "agent", "classify", "-o", "jsonpath={.status.revision}") }
	field := func(name, path string) string {
		return kubectl("get", "agentevaluation", name, "-o", "jsonpath={"+path+"}")
	}

	It("Evaluation: reports accuracy and confusion, fails unmocked tools, reruns on a new revision, and fails the CLI", func() {
		rev := revision()
		Eventually(phase("classify-quality"), "5m", "3s").Should(Equal("Passed/"+rev), field("classify-quality", ".status"))
		Expect(field("classify-quality", ".status.metrics.accuracy")).To(Equal("1"))
		Expect(field("classify-quality", ".status.confusion.billing.billing")).To(Equal("1"))
		Expect(field("classify-quality", ".status.cases.passed")).To(Equal("2"), "the injection case passes on GuardrailViolation")
		// The Job's log holds each case's payload; the status never does.
		job := field("classify-quality", ".status.job")
		logs := kubectl("logs", "job/"+job)
		Expect(logs).To(ContainSubstring(`"case":"refund"`))
		Expect(field("classify-quality", ".status")).NotTo(ContainSubstring("refund my last invoice"))
		Eventually(func() string { return kubectl("get", "agent", "classify-quality-candidate", "--ignore-not-found", "-o", "name") },
			"1m", "2s").Should(BeEmpty(), "the candidate goes with the run")

		Eventually(phase("classify-unmocked"), "5m", "3s").Should(Equal("Failed/" + rev))
		Expect(field("classify-unmocked", ".status.failed[0].reason")).To(Equal("ToolNotMocked: tool lookup"))
		Expect(kubectl("get", "agent", "classify", "-o", `jsonpath={.status.evaluations[?(@.name=="classify-unmocked")].phase}`)).
			To(Equal("Failed"))

		// The CLI waits for a new run and exits 1 when it fails, for CI and Argo CD hooks.
		_, err := utils.Run(exec.Command("make", "build-plugin"))
		Expect(err).NotTo(HaveOccurred())
		dir, _ := utils.GetProjectDir()
		cmd := exec.Command("kubectl", "crewkube", "eval", "run", "classify-unmocked", "--wait", "-n", agentNS, "--timeout", "5m")
		cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		exit, ok := errors.AsType[*exec.ExitError](err)
		Expect(ok).To(BeTrue(), string(out))
		Expect(exit.ExitCode()).To(Equal(1), string(out))
		Expect(string(out)).To(ContainSubstring("case refund: ToolNotMocked: tool lookup"))
		Expect(strings.Fields(kubectl("get", "jobs", "-l", "crewkube.com/evaluation-job=classify-unmocked", "-o", "name"))).To(HaveLen(2))

		// A model that answers differently: a new revision, a run on its own, and a failed threshold.
		kubectl("patch", "agent", "classify", "--type=merge", "-p", `{"spec":{"model":{"provider":"incident-model"}}}`)
		Eventually(revision, "1m", "2s").ShouldNot(Equal(rev))
		Eventually(phase("classify-quality"), "5m", "3s").Should(Equal("Failed/"+revision()), field("classify-quality", ".status"))
		Expect(field("classify-quality", `.status.conditions[?(@.type=="Passed")].reason`)).To(Equal("ThresholdNotMet"))
		Expect(field("classify-quality", ".status.failed[0].reason")).To(Equal("decision: expected billing, got incident"))
		Expect(field("classify-quality", ".status.confusion.billing.incident")).To(Equal("1"))
		Expect(kubectl("get", "events", "--field-selector", "involvedObject.name=classify,type=Warning", "-o", "jsonpath={.items[*].reason}")).
			To(ContainSubstring("EvaluationFailed"))
		Expect(strings.Fields(kubectl("get", "jobs", "-l", "crewkube.com/evaluation-job=classify-unmocked", "-o", "name"))).
			To(HaveLen(2), "a Manual evaluation does not run on a new revision")
	})
})
