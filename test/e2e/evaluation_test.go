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
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/internal/oci"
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
			out, _ = utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "logs", "-l", "control-plane=controller-manager", "--prefix", "--tail=100"))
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
		Eventually(func() string {
			return kubectl("get", "agent", "classify-quality-candidate", "--ignore-not-found", "-o", "name")
		},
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

	It("Evaluation gating: a new configuration rolls out only after its evaluations, one from an OCI dataset, passed on it", func() {
		By("publishing a dataset to a registry in the cluster")
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-f", "test/e2e/testdata/registry.yaml"))
			return err
		}, "2m", "3s").Should(Succeed(), "the OCI skills spec may still be deleting the registry's namespace")
		DeferCleanup(func() {
			_, _ = utils.Run(exec.Command("kubectl", "delete", "-f", "test/e2e/testdata/registry.yaml", "--wait=false"))
		})
		_, err := utils.Run(exec.Command("kubectl", "-n", "skills", "rollout", "status", "deployment/registry", "--timeout=3m"))
		Expect(err).NotTo(HaveOccurred())
		forward := exec.Command("kubectl", "-n", "skills", "port-forward", "service/registry", "15001:5000")
		Expect(forward.Start()).To(Succeed())
		DeferCleanup(func() { _ = forward.Process.Kill() })
		var digest string
		Eventually(func() error {
			digest, err = oci.Push(context.Background(), &http.Client{Timeout: 10 * time.Second}, "http://127.0.0.1:15001",
				"team/triage-cases", map[string][]byte{"cases.yaml": []byte(`- name: refund-from-dataset
  input:
    text: Please refund my last invoice
  expect:
    decision: billing
`)})
			return err
		}, "1m", "2s").Should(Succeed())

		applyStdin(`apiVersion: crewkube.com/v1beta1
kind: AgentEvaluation
metadata:
  name: classify-dataset
  namespace: crewkube-demo
spec:
  target:
    agent: classify
    interface: triage
  tools:
    - name: lookup
      output:
        plan: enterprise
  casesFrom:
    oci:
      reference: registry.skills.svc:5000/team/triage-cases@` + digest + `
      plainHTTP: true
---
apiVersion: crewkube.com/v1beta1
kind: AgentPolicy
metadata:
  name: evaluated
  namespace: crewkube-demo
spec:
  agentSelector:
    matchLabels:
      team: support
  evaluations:
    required: true
`)
		DeferCleanup(func() { kubectl("delete", "agentpolicy", "evaluated", "--ignore-not-found") })
		agentField := func(path string) func() string {
			return func() string { return kubectl("get", "agent", "classify", "-o", "jsonpath={"+path+"}") }
		}
		ready := agentField(`.status.conditions[?(@.type=="Ready")].status}/{.status.conditions[?(@.type=="Ready")].reason`)
		running := agentField(".status.configDigest")()

		By("holding the original model until both evaluations passed on it")
		kubectl("patch", "agent", "classify", "--type=merge", "-p", `{"spec":{"model":{"provider":"local"}}}`)
		Eventually(agentField(".status.pendingDigest"), "1m", "2s").ShouldNot(BeEmpty())
		pending := agentField(".status.pendingDigest")()
		Expect(agentField(".status.configDigest")()).To(Equal(running))
		Expect(ready()).To(Equal("True/EvaluationPending"), "the previous configuration serves")
		for _, ev := range []string{"classify-quality", "classify-dataset"} {
			Eventually(func() string { return field(ev, ".status.phase") + "/" + field(ev, ".status.configDigest") }, "6m", "3s").
				Should(Equal("Passed/"+pending), field(ev, ".status"))
		}
		Expect(field("classify-dataset", ".status.cases.passed")).To(Equal("1"))
		Eventually(agentField(".status.configDigest"), "1m", "2s").Should(Equal(pending))
		Expect(agentField(".status.pendingDigest")()).To(BeEmpty())
		waitAgentReady("classify")

		By("holding a model that fails them; the previous configuration keeps serving")
		kubectl("patch", "agent", "classify", "--type=merge", "-p", `{"spec":{"model":{"provider":"incident-model"}}}`)
		Eventually(ready, "6m", "3s").Should(Equal("True/EvaluationFailed"), field("classify-quality", ".status"))
		Expect(agentField(".status.configDigest")()).To(Equal(pending))
		Expect(kubectl("get", "deployment", "classify", "-o", "jsonpath={.spec.template.metadata.annotations.crewkube\\.com/config-digest}")).
			To(Equal(pending))
	})
})
