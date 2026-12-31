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
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

const orderedYAML = `apiVersion: crewkube.com/v1beta1
kind: Skill
metadata:
  name: greeting
  namespace: crewkube-demo
spec:
  description: Greet the user. Use for every answer.
  instructions: Start every answer with a greeting.
---
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: ordered
  namespace: crewkube-demo
spec:
  instructions: Answer in one sentence.
  model:
    provider: local
    name: qwen3:0.6b
  skills:
    - name: greeting
  callers:
    - serviceAccount: caller
  applicationRef:
    name: ordered
---
apiVersion: crewkube.com/v1beta1
kind: Application
metadata:
  name: ordered
  namespace: crewkube-demo
`

// catalogYAML is a third Agent for the catalog, with two interfaces; it never needs to be Ready.
const catalogYAML = `apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: cataloged
  namespace: crewkube-demo
spec:
  instructions: Answer in one sentence.
  model:
    provider: local
    name: qwen3:0.6b
  interfaces:
    - name: first
      version: v1
      inputSchema: {type: object}
      outputSchema: {type: object}
      allowedCallers:
        - serviceAccount: caller
    - name: second
      version: v1
      inputSchema: {type: object}
      outputSchema: {type: object}
      allowedCallers:
        - serviceAccount: caller
`

// applyYAML applies one document of orderedYAML: index 0 is the Skill, 1 the Agent, 2 the Application.
func applyYAML(doc int) {
	cmd := exec.Command("kubectl", "apply", "-f", "-")
	cmd.Stdin = strings.NewReader(strings.Split(orderedYAML, "---\n")[doc])
	_, err := utils.Run(cmd)
	Expect(err).NotTo(HaveOccurred())
}

func callerToken() string { return token("caller", "crewkube.com/"+agentNS) }

// Acceptance rows of 0001 §13 that check the lifecycle of one Agent.
var _ = Describe("Lifecycle", Ordered, func() {
	BeforeAll(deployAgent)
	AfterAll(removeAgent)

	It("Rollout and recovery: an invalid target reports why and leaves the running agent unchanged", func() {
		before := configDigest("hello")()
		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"model":{"provider":"missing"}}}`)
		Eventually(reason("agent", "hello", "ResolvedRefs"), "1m", "2s").Should(Equal("False/ModelProviderNotFound"))
		Expect(message("agent", "hello", "ResolvedRefs")).To(ContainSubstring("ModelProvider missing does not exist"))
		Expect(configDigest("hello")()).To(Equal(before))
		status, body := post("call-recovery", askURL, callerToken())
		Expect(status).To(Equal("200"), body)

		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"model":{"provider":"local"}}}`)
		Eventually(reason("agent", "hello", "ResolvedRefs"), "1m", "2s").Should(Equal("True/Resolved"))
	})

	It("Revisions: every run records its revision; a change creates a new revision", func() {
		revision := func() string { return kubectl("get", "agent", "hello", "-o", "jsonpath={.status.revision}") }
		digest, first := configDigest("hello")(), revision()
		Expect(first).NotTo(BeEmpty())
		kubectl("get", "controllerrevision", "hello-"+digest)
		Eventually(func() string {
			return kubectl("get", "agent", "hello", "-o", "jsonpath={.status.images[*].container}")
		}, "1m", "2s").Should(And(ContainSubstring("crewkube-gate"), ContainSubstring("runner")))

		status, body := post("call-revision", askURL, callerToken())
		Expect(status).To(Equal("200"), body)
		Eventually(func() string { return kubectl("logs", "deployment/hello", "-c", "crewkube-gate") }, "30s", "2s").
			Should(MatchRegexp(`"msg":"audit".*"revision":"` + digest + `"`))

		instructions := kubectl("get", "agent", "hello", "-o", "jsonpath={.spec.instructions}")
		setInstructions := func(text string) {
			patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"instructions": text}})
			kubectl("patch", "agent", "hello", "--type=merge", "-p", string(patch))
		}
		setInstructions(instructions + " Be polite.")
		Eventually(configDigest("hello"), "1m", "2s").ShouldNot(Equal(digest))
		Eventually(revision, "1m", "2s").ShouldNot(Equal(first))
		second := revision()

		By("a configuration that comes back becomes the newest revision again")
		setInstructions(instructions)
		Eventually(configDigest("hello"), "1m", "2s").Should(Equal(digest))
		Eventually(revision, "1m", "2s").ShouldNot(Equal(second))
		Expect(revision()).NotTo(Equal(first))
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		waitReady()
	})

	It("Degraded: a failing model opens the breaker, is reported in Events, and never changes readiness", func() {
		kubectl("scale", "deployment/fakemodel", "--replicas=0")
		DeferCleanup(func() {
			kubectl("scale", "deployment/fakemodel", "--replicas=1")
			kubectl("rollout", "status", "deployment/fakemodel", "--timeout=3m")
		})
		Eventually(func() string {
			return kubectl("get", "pods", "-l", "app=fakemodel", "-o", "name")
		}, "1m", "2s").Should(BeEmpty())
		Eventually(func() string {
			status, _ := post("call-model-down", askURL, callerToken())
			return status
		}, "1m", "3s").Should(Equal("503"))
		By("the breaker opens after three failures in a row; then calls fail fast")
		for range 2 {
			status, body := post("call-model-down", askURL, callerToken())
			Expect(status).To(Equal("503"), body)
		}
		status, body := post("call-model-down", askURL, callerToken())
		Expect(status).To(Equal("503"))
		Expect(body).To(ContainSubstring("fail fast"))
		Eventually(reason("agent", "hello", "Degraded"), "1m", "2s").Should(Equal("True/DependencyFailing"))
		Expect(message("agent", "hello", "Degraded")).To(ContainSubstring("model/local"))
		Expect(reason("agent", "hello", "Ready")()).To(Equal("True/Ready"))
		Expect(kubectl("get", "pods", "-l", "crewkube.com/agent=hello",
			"-o", "jsonpath={.items[*].status.containerStatuses[*].restartCount}")).To(MatchRegexp(`^[0 ]+$`))

		kubectl("scale", "deployment/fakemodel", "--replicas=1")
		kubectl("rollout", "status", "deployment/fakemodel", "--timeout=3m")
		Eventually(func() string {
			status, _ := post("call-model-back", askURL, callerToken())
			return status
		}, "1m", "3s").Should(Equal("200"))
		Eventually(reason("agent", "hello", "Degraded"), "1m", "2s").Should(Equal("False/Healthy"))
	})

	It("Scaling: an autoscaler owns the replica count; every replica serves behind the one Service", func() {
		hpa, err := os.ReadFile("blueprints/hello-agent/autoscaling.yaml")
		Expect(err).NotTo(HaveOccurred())
		cmd := exec.Command("kubectl", "apply", "-f", "-")
		cmd.Stdin = strings.NewReader(strings.ReplaceAll(string(hpa), "namespace: hello-agent", "namespace: "+agentNS))
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { // tolerant: as the last spec of a focused run, AfterAll removed the namespace already
			for _, args := range [][]string{{"delete", "hpa", "hello", "--ignore-not-found"},
				{"scale", "deployment/hello", "--replicas=1"}, {"rollout", "status", "deployment/hello", "--timeout=3m"}} {
				_, _ = utils.Run(exec.Command("kubectl", append([]string{"-n", agentNS}, args...)...))
			}
		})
		// kind has no custom metrics adapter, so the test scales the way the autoscaler would.
		kubectl("scale", "deployment/hello", "--replicas=2")
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")

		By("a change of the Agent rolls out and keeps the autoscaler's count")
		digest := configDigest("hello")()
		instructions := kubectl("get", "agent", "hello", "-o", "jsonpath={.spec.instructions}")
		setInstructions := func(text string) {
			patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"instructions": text}})
			kubectl("patch", "agent", "hello", "--type=merge", "-p", string(patch))
		}
		setInstructions(instructions + " Be brief.")
		DeferCleanup(func() {
			patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"instructions": instructions}})
			_, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "patch", "agent", "hello",
				"--type=merge", "-p", string(patch)))
		})
		Eventually(configDigest("hello"), "1m", "2s").ShouldNot(Equal(digest))
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		Expect(kubectl("get", "deployment", "hello", "-o", "jsonpath={.spec.replicas}")).To(Equal("2"))
		waitReady()
		Eventually(func() string { // old Pods may still be terminating
			return kubectl("get", "endpointslices", "-l", "kubernetes.io/service-name=hello",
				"-o", "jsonpath={.items[*].endpoints[?(@.conditions.ready==true)].addresses[0]}")
		}, "1m", "2s").Should(MatchRegexp(`^\S+ \S+$`))
		for i := range 4 {
			status, body := post(fmt.Sprint("call-scaled-", i), askURL, callerToken())
			Expect(status).To(Equal("200"), body)
		}
	})

	It("Authorization: removing a caller revokes its access, with no change to the caller", func() {
		before := configDigest("hello")()
		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"callers":[{"serviceAccount":"stranger"}]}}`)
		Eventually(configDigest("hello"), "1m", "2s").ShouldNot(Equal(before))
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		Eventually(func() string {
			status, _ := post("call-revoked", askURL, callerToken())
			return status
		}, "2m", "5s").Should(Equal("403"))
		status, body := post("call-new-caller", askURL, token("stranger", "crewkube.com/"+agentNS))
		Expect(status).To(Equal("200"), body)

		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"callers":[{"serviceAccount":"caller"}]}}`)
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		waitReady()
	})

	It("Operator restart and upgrade: the agents' Pods stay as they are", func() {
		// A restarted operator renders every Agent again from scratch; any nondeterminism (map order,
		// a changed default) would roll out every agent in the cluster on each upgrade.
		pods := func() string {
			out, err := utils.Run(exec.Command("kubectl", "get", "pods", "-A", "-l",
				"app.kubernetes.io/name in (crewkube-agent,crewkube-model-gateway,crewkube-egress-gateway)",
				"--sort-by=.metadata.uid", "-o",
				`jsonpath={range .items[*]}{.metadata.uid} {.status.containerStatuses[*].restartCount}{"\n"}{end}`))
			Expect(err).NotTo(HaveOccurred())
			return out
		}
		// Start from a settled state: an earlier spec's cleanup may still be rolling an agent out.
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "get", "deployments,pods", "-A", "-l",
				"app.kubernetes.io/name in (crewkube-agent,crewkube-model-gateway,crewkube-egress-gateway)", "-o",
				`jsonpath={range .items[?(@.kind=="Deployment")]}{.status.replicas}/{.status.updatedReplicas}/`+
					`{.status.availableReplicas} {end}{range .items[?(@.metadata.deletionTimestamp)]}terminating {end}`))
			for _, d := range strings.Fields(out) {
				if n := strings.Split(d, "/"); len(n) != 3 || n[0] != n[1] || n[1] != n[2] {
					return "unsettled: " + out
				}
			}
			return "settled"
		}, "3m", "3s").Should(Equal("settled"))
		before := pods()
		Expect(before).NotTo(BeEmpty())

		By("restarting the operator: new Pods, empty caches, a new leader")
		previous := leader(operatorLease)
		_, err := utils.Run(exec.Command("kubectl", "-n", namespace, "rollout", "restart", "deployment/crewkube-controller-manager"))
		Expect(err).NotTo(HaveOccurred())
		_, err = utils.Run(exec.Command("kubectl", "-n", namespace, "rollout", "status",
			"deployment/crewkube-controller-manager", "--timeout=3m"))
		Expect(err).NotTo(HaveOccurred())
		Eventually(func() bool { l := leader(operatorLease); return l != "" && l != previous }, "2m", "2s").Should(BeTrue())
		Consistently(pods, "45s", "5s").Should(Equal(before))

		By("upgrading the chart with the same values")
		Expect(redeploy()).To(Succeed())
		Consistently(pods, "45s", "5s").Should(Equal(before))
		waitReady()
	})

	It("Operator stopped: deployed agents keep serving synchronous calls and run async work", func() {
		run := func(args ...string) {
			_, err := utils.Run(exec.Command("kubectl", append([]string{"-n", namespace}, args...)...))
			Expect(err).NotTo(HaveOccurred())
		}
		run("scale", "deployment/crewkube-controller-manager", "--replicas=0")
		DeferCleanup(func() {
			run("scale", "deployment/crewkube-controller-manager", "--replicas=2")
			run("rollout", "status", "deployment/crewkube-controller-manager", "--timeout=3m")
		})
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", namespace, "get", "pods", "-l",
				"control-plane=controller-manager", "-o", "name"))
			return out
		}, "2m", "2s").Should(BeEmpty())
		status, body := post("call-no-operator", askURL, callerToken())
		Expect(status).To(Equal("200"), body)
		// Async work needs only the run store (v0.2): a replica accepts and claims it.
		id := startRun("async-no-operator", askURL)
		Eventually(runPhase(id), "1m", "2s").Should(Equal("Succeeded"))
	})

	It("Operator leader stops: the other replica admits changes and reconciles them", func() {
		Eventually(func() []string { return replicas(namespace, "control-plane=controller-manager") }, "2m", "2s").Should(HaveLen(2))
		old := leader(operatorLease)
		Expect(old).NotTo(BeEmpty())
		stopReplica(namespace, old)
		// A ModelProvider change passes the admission webhook, which the other replica serves; until the
		// stopped Pod leaves the webhook Service's endpoints, a request may still reach it.
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "-n", agentNS, "annotate", "modelprovider", "local",
				"crewkube.test/stopped="+old, "--overwrite"))
			return err
		}, "1m", "3s").Should(Succeed())
		before := configDigest("hello")()
		kubectl("patch", "agent", "hello", "--type=merge", "-p",
			`{"spec":{"callers":[{"serviceAccount":"caller"},{"serviceAccount":"stranger"}]}}`)
		Eventually(configDigest("hello"), "1m", "2s").ShouldNot(Equal(before))
		Eventually(func() string { return leader(operatorLease) }, "1m", "2s").ShouldNot(Or(BeEmpty(), Equal(old)))
		kubectl("patch", "agent", "hello", "--type=merge", "-p", `{"spec":{"callers":[{"serviceAccount":"caller"}]}}`)
		kubectl("rollout", "status", "deployment/hello", "--timeout=3m")
		waitReady()
	})

	It("Any order: an Agent, its Skill, and its Application applied in any order converge to the same state", func() {
		By("the Agent first, then its Skill")
		Eventually(func() error { // the webhook may need a moment after the operator came back
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(strings.Split(orderedYAML, "---\n")[1])
			_, err := utils.Run(cmd)
			return err
		}, "1m", "3s").Should(Succeed())
		Eventually(reason("agent", "ordered", "ResolvedRefs"), "1m", "2s").Should(Equal("False/SkillNotFound"))
		applyYAML(0)
		waitAgentReady("ordered")
		agentFirst := configDigest("ordered")()
		applyYAML(2)
		Eventually(reason("application", "ordered", "Ready"), "1m", "2s").Should(Equal("True/AllReady"))

		By("the Application first, then the Skill, then the Agent")
		kubectl("delete", "agent", "ordered", "--wait")
		Eventually(reason("application", "ordered", "Ready"), "1m", "2s").Should(Equal("False/NoMembers"))
		kubectl("delete", "skill", "greeting", "--wait")
		kubectl("delete", "application", "ordered", "--wait")
		applyYAML(2)
		applyYAML(0)
		applyYAML(1)
		waitAgentReady("ordered")
		Expect(configDigest("ordered")()).To(Equal(agentFirst))
		Eventually(reason("application", "ordered", "Ready"), "1m", "2s").Should(Equal("True/AllReady"))
		Expect(kubectl("get", "application", "ordered", "-o", "jsonpath={.status.agents}")).To(Equal(`["ordered"]`))
	})

	It("Interface catalog: one document lists every Agent's interfaces and drops removed ones", func() {
		_, err := utils.Run(exec.Command("make", "build-plugin"))
		Expect(err).NotTo(HaveOccurred())
		dir, _ := utils.GetProjectDir()
		catalog := func(args ...string) func() string {
			return func() string {
				cmd := exec.Command("kubectl", append([]string{"crewkube", "catalog", "-n", agentNS}, args...)...)
				cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
				out, _ := cmd.CombinedOutput() // utils.Run replaces the environment
				return string(out)
			}
		}
		cmd := exec.Command("kubectl", "apply", "-f", "-")
		cmd.Stdin = strings.NewReader(catalogYAML)
		_, err = utils.Run(cmd)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _, _ = utils.Run(exec.Command("kubectl", "-n", agentNS, "delete", "agent", "cataloged")) })

		Eventually(catalog(), "1m", "2s").Should(And(
			ContainSubstring(`"/hello/v1/interfaces/ask/v1"`), ContainSubstring(`"/ordered/v1/interfaces/ask/v1"`),
			ContainSubstring(`"/cataloged/v1/interfaces/first/v1"`), ContainSubstring(`"/cataloged/v1/interfaces/second/v1"`)))
		Expect(catalog("--application", "ordered")()).To(And(
			ContainSubstring(`"/ordered/v1/interfaces/ask/v1"`), Not(ContainSubstring(`"/hello/`))))

		kubectl("patch", "agent", "cataloged", "--type=json", "-p", `[{"op":"remove","path":"/spec/interfaces/1"}]`)
		Eventually(catalog(), "1m", "2s").Should(And(
			ContainSubstring(`"/cataloged/v1/interfaces/first/v1"`),
			Not(ContainSubstring(`"/cataloged/v1/interfaces/second/v1"`))))
	})

	It("Ownership: deleting an Agent removes what the operator generated and nothing else", func() {
		kubectl("create", "service", "clusterip", "orders", "--tcp=80:8080")
		kubectl("delete", "agent", "hello", "--wait")
		Eventually(func() string {
			out, _ := utils.Run(exec.Command("kubectl", "-n", agentNS, "get", "deployment,service,configmap,serviceaccount",
				"-l", "crewkube.com/agent=hello", "-o", "name"))
			return out
		}, "2m", "2s").Should(BeEmpty())
		Expect(strings.TrimSpace(kubectl("get", "service", "orders", "-o", "name"))).To(Equal("service/orders"))
	})
})
