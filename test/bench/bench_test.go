//go:build bench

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

// Package bench measures CrewKube on a kind cluster (make bench): the data plane with real agents (cold
// start, the latency the gate and runner add, their CPU and memory), and the control plane with agents
// whose Pods run on KWOK's simulated nodes (time to Ready, reconcile lag, the operator's CPU and memory).
// The report goes to $BENCH_OUT (default /tmp/crewkube-bench.md).
package bench

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crewkube/crewkube/test/utils"
)

const (
	kwokVersion          = "v0.8.0"
	metricsServerVersion = "v0.9.2"
	system               = "crewkube-system"
	curlImage            = "curlimages/curl:8.11.1"
)

// report collects the results as Markdown.
var report strings.Builder

func TestBench(t *testing.T) {
	// utils.Run finds the project from test/e2e only; from here it runs in the working directory.
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	setup(t)
	t.Cleanup(func() {
		out := os.Getenv("BENCH_OUT")
		if out == "" {
			out = "/tmp/crewkube-bench.md"
		}
		if err := os.WriteFile(out, []byte(report.String()), 0o644); err != nil {
			t.Error(err)
		}
		t.Logf("report in %s:\n%s", out, report.String())
	})
	fmt.Fprintf(&report, "# CrewKube benchmark, %s\n\n", time.Now().UTC().Format(time.DateOnly))
	for _, n := range counts(t, "BENCH_REAL", "10,100") {
		t.Run(fmt.Sprintf("real-%d", n), func(t *testing.T) { dataPlane(t, n) })
	}
	for _, n := range counts(t, "BENCH_SIMULATED", "1000") {
		t.Run(fmt.Sprintf("simulated-%d", n), func(t *testing.T) { controlPlane(t, n) })
	}
}

func counts(t *testing.T, env, def string) []int {
	v := os.Getenv(env)
	if v == "" {
		v = def
	}
	var out []int
	for f := range strings.SplitSeq(v, ",") {
		if f = strings.TrimSpace(f); f == "" || f == "0" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil {
			t.Fatalf("%s: %v", env, err)
		}
		out = append(out, n)
	}
	return out
}

func run(t *testing.T, args ...string) string {
	t.Helper()
	out, err := utils.Run(exec.Command(args[0], args[1:]...))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

func kubectl(t *testing.T, args ...string) string {
	t.Helper()
	return run(t, append([]string{"kubectl"}, args...)...)
}

func apply(t *testing.T, yaml string) {
	t.Helper()
	cmd := exec.Command("kubectl", "apply", "--server-side", "-f", "-")
	cmd.Stdin = strings.NewReader(yaml)
	if out, err := utils.Run(cmd); err != nil {
		t.Fatal(out, err)
	}
}

// eventually polls f until it answers true, or fails after timeout.
func eventually(t *testing.T, timeout time.Duration, what string, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); !f(); time.Sleep(2 * time.Second) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s", what, timeout)
		}
	}
}

// setup loads the images, installs the chart, metrics-server (for CPU and memory), and KWOK.
func setup(t *testing.T) {
	for _, name := range []string{"operator", "gate", "runner-nano", "fakemodel"} {
		if err := utils.LoadImageToKindClusterWithName("ghcr.io/crewkube/" + name + ":dev"); err != nil {
			t.Fatal(err)
		}
	}
	kubectl(t, "create", "ns", system)
	run(t, "make", "deploy")
	kubectl(t, "apply", "-f", "https://github.com/kubernetes-sigs/metrics-server/releases/download/"+metricsServerVersion+"/components.yaml")
	// kind's kubelets serve self-signed certificates.
	kubectl(t, "-n", "kube-system", "patch", "deployment", "metrics-server", "--type=json",
		"-p", `[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]`)
	base := "https://github.com/kubernetes-sigs/kwok/releases/download/" + kwokVersion
	kubectl(t, "apply", "-f", base+"/kwok.yaml")
	kubectl(t, "apply", "-f", base+"/stage-fast.yaml")
	kubectl(t, "-n", "kube-system", "rollout", "status", "deployment/metrics-server", "--timeout=5m")
	kubectl(t, "-n", "kube-system", "rollout", "status", "deployment/kwok-controller", "--timeout=5m")
}

// namespaceYAML is a namespace with the fake model, its ModelProvider, the caller, and a curl Pod.
func namespaceYAML(ns string, model bool) string {
	y := fmt.Sprintf(`apiVersion: v1
kind: Namespace
metadata:
  name: %[1]s
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: caller
  namespace: %[1]s
---
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: local
  namespace: %[1]s
spec:
  type: openai-compatible
  url: http://fakemodel/v1
`, ns)
	if model {
		y += fmt.Sprintf(`---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: fakemodel
  namespace: %[1]s
spec:
  selector:
    matchLabels: {app: fakemodel}
  template:
    metadata:
      labels: {app: fakemodel}
    spec:
      containers:
        - name: fakemodel
          image: ghcr.io/crewkube/fakemodel:dev
          ports: [{containerPort: 8080}]
---
apiVersion: v1
kind: Service
metadata:
  name: fakemodel
  namespace: %[1]s
spec:
  selector: {app: fakemodel}
  ports: [{port: 80, targetPort: 8080}]
---
apiVersion: v1
kind: Pod
metadata:
  name: load
  namespace: %[1]s
spec:
  terminationGracePeriodSeconds: 0
  containers:
    - name: curl
      image: %[2]s
      command: [sleep, "86400"]
`, ns, curlImage)
	}
	return y
}

// agentsYAML are n Agents with small requests: the gate needs about 10 MiB, nano about as much.
func agentsYAML(ns string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `---
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: a-%04d
  namespace: %s
spec:
  instructions: Answer in one sentence.
  model: {provider: local, name: bench}
  callers: [{serviceAccount: caller}]
  workload:
    resources:
      gate: {requests: {cpu: 5m, memory: 16Mi}}
      runner: {requests: {cpu: 5m, memory: 16Mi}}
`, i, ns)
	}
	return b.String()
}

// readyAgents counts the Agents whose Ready condition is True.
func readyAgents(t *testing.T, ns string) int {
	out := kubectl(t, "-n", ns, "get", "agents", "-o",
		`jsonpath={range .items[*]}{.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}`)
	return strings.Count(out, "True")
}

// timesToReady are, per Agent, the seconds from its creation to its Ready condition.
func timesToReady(t *testing.T, ns string) []float64 {
	out := kubectl(t, "-n", ns, "get", "agents", "-o",
		`jsonpath={range .items[*]}{.metadata.creationTimestamp} {.status.conditions[?(@.type=="Ready")].lastTransitionTime}{"\n"}{end}`)
	var s []float64
	for _, line := range utils.GetNonEmptyLines(out) {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		created, err1 := time.Parse(time.RFC3339, f[0])
		ready, err2 := time.Parse(time.RFC3339, f[1])
		if err1 == nil && err2 == nil {
			s = append(s, ready.Sub(created).Seconds())
		}
	}
	return s
}

// percentiles of s, sorted in place.
func percentiles(s []float64) (p50, p95, p99, maximum float64) {
	if len(s) == 0 {
		return
	}
	slices.Sort(s)
	at := func(p float64) float64 { return s[min(len(s)-1, int(p*float64(len(s))))] }
	return at(.50), at(.95), at(.99), s[len(s)-1]
}

// usage reads `kubectl top` per container: millicores and MiB for each container name, once there
// are at least pods Pods (metrics-server reports a new Pod after a scrape or two).
func usage(t *testing.T, ns, selector string, pods int) map[string][][2]float64 {
	var out string
	eventually(t, 5*time.Minute, "metrics for "+ns, func() bool {
		args := []string{"kubectl", "top", "pod", "-n", ns, "--containers", "--no-headers"}
		if selector != "" {
			args = append(args, "-l", selector)
		}
		o, err := utils.Run(exec.Command(args[0], args[1:]...))
		out = o
		seen := map[string]bool{}
		for _, line := range utils.GetNonEmptyLines(o) {
			if f := strings.Fields(line); len(f) == 4 {
				seen[f[0]] = true
			}
		}
		return err == nil && len(seen) >= pods
	})
	m := map[string][][2]float64{}
	for _, line := range utils.GetNonEmptyLines(out) {
		f := strings.Fields(line) // POD NAME CPU MEMORY
		if len(f) != 4 {
			continue
		}
		cpu, _ := strconv.ParseFloat(strings.TrimSuffix(f[2], "m"), 64)
		mem, _ := strconv.ParseFloat(strings.TrimSuffix(f[3], "Mi"), 64)
		m[f[1]] = append(m[f[1]], [2]float64{cpu, mem})
	}
	return m
}

func usageRows(m map[string][][2]float64, names ...string) string {
	var b strings.Builder
	for _, name := range names {
		var cpu, mem []float64
		for _, v := range m[name] {
			cpu, mem = append(cpu, v[0]), append(mem, v[1])
		}
		c50, _, _, cmax := percentiles(cpu)
		m50, _, _, mmax := percentiles(mem)
		fmt.Fprintf(&b, "| %s | %d | %.0f m / %.0f m | %.0f MiB / %.0f MiB |\n", name, len(cpu), c50, cmax, m50, mmax)
	}
	return b.String()
}

// peakMemory samples the operator's memory every 15 s until stop is called, which answers the peak
// in MiB across its replicas.
func peakMemory() (stop func() float64) {
	done, result := make(chan struct{}), make(chan float64)
	go func() {
		peak := 0.0
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			out, _ := exec.Command("kubectl", "top", "pod", "-n", system, "-l", "control-plane=controller-manager",
				"--containers", "--no-headers").Output()
			for _, line := range utils.GetNonEmptyLines(string(out)) {
				if f := strings.Fields(line); len(f) == 4 {
					mem, _ := strconv.ParseFloat(strings.TrimSuffix(f[3], "Mi"), 64)
					peak = max(peak, mem)
				}
			}
			select {
			case <-done:
				result <- peak
				return
			case <-tick.C:
			}
		}
	}()
	return func() float64 { close(done); return <-result }
}

// latencies runs `parallel` loops of `calls` sequential requests from the load Pod and answers the
// seconds each successful one took; every request must succeed.
func latencies(t *testing.T, ns string, parallel, calls int, curlArgs func(loop int) string) []float64 {
	var script strings.Builder
	for p := range parallel {
		fmt.Fprintf(&script, "(for i in $(seq %d); do curl -s -o /dev/null -w '%%{http_code} %%{time_total}\\n' %s; done) & ",
			calls, curlArgs(p))
	}
	script.WriteString("wait")
	out := kubectl(t, "-n", ns, "exec", "load", "--", "sh", "-c", script.String())
	var s []float64
	failed := 0
	for _, line := range utils.GetNonEmptyLines(out) {
		f := strings.Fields(line)
		if len(f) != 2 || f[0] != "200" {
			failed++
			continue
		}
		v, _ := strconv.ParseFloat(f[1], 64)
		s = append(s, v*1000)
	}
	if failed > 0 || len(s) != parallel*calls {
		t.Errorf("%d of %d calls failed", parallel*calls-len(s), parallel*calls)
	}
	return s
}

func latencyRow(name string, s []float64) string {
	p50, p95, p99, maximum := percentiles(s)
	return fmt.Sprintf("| %s | %d | %.1f | %.1f | %.1f | %.1f |\n", name, len(s), p50, p95, p99, maximum)
}

// dataPlane deploys n real agents and measures cold start, latency, and the containers' usage.
func dataPlane(t *testing.T, n int) {
	ns := fmt.Sprintf("bench-real-%d", n)
	apply(t, namespaceYAML(ns, true))
	t.Cleanup(func() { _, _ = utils.Run(exec.Command("kubectl", "delete", "ns", ns, "--wait", "--timeout=10m")) })
	kubectl(t, "-n", ns, "rollout", "status", "deployment/fakemodel", "--timeout=3m")
	kubectl(t, "-n", ns, "wait", "pod/load", "--for=condition=Ready", "--timeout=3m")

	start := time.Now()
	apply(t, agentsYAML(ns, n))
	eventually(t, 30*time.Minute, fmt.Sprintf("%d agents Ready", n), func() bool { return readyAgents(t, ns) == n })
	all := time.Since(start)
	p50, p95, _, maximum := percentiles(timesToReady(t, ns))

	token := kubectl(t, "-n", ns, "create", "token", "caller", "--audience", "crewkube.com/"+ns)
	model := func(int) string {
		return `-H 'Content-Type: application/json' -d '{"model":"bench","messages":[{"role":"user","content":"hi"}]}' ` +
			`http://fakemodel/v1/chat/completions`
	}
	agent := func(loop int) string {
		return fmt.Sprintf(`-H 'Authorization: Bearer %s' -H 'Content-Type: application/json' -d '{"prompt":"hi"}' `+
			`http://a-%04d/v1/interfaces/ask/v1`, token, loop%n)
	}
	latencies(t, ns, 1, 20, agent) // warm up connections and the token cache
	parallel := min(8, n)

	fmt.Fprintf(&report, "## %d real agents\n\n", n)
	fmt.Fprintf(&report, "All Ready %.0f s after the apply; per agent from creation to Ready: p50 %.0f s, p95 %.0f s, max %.0f s.\n\n",
		all.Seconds(), p50, p95, maximum)
	report.WriteString("| Calls (ms) | n | p50 | p95 | p99 | max |\n|---|---|---|---|---|---|\n")
	report.WriteString(latencyRow("model directly, 1 at a time", latencies(t, ns, 1, 200, model)))
	report.WriteString(latencyRow("agent, 1 at a time", latencies(t, ns, 1, 200, agent)))
	report.WriteString(latencyRow(fmt.Sprintf("model directly, %d at a time", parallel), latencies(t, ns, parallel, 100, model)))
	report.WriteString(latencyRow(fmt.Sprintf("agents, %d at a time", parallel), latencies(t, ns, parallel, 100, agent)))
	report.WriteString("\n| Container | Pods | CPU p50 / max | Memory p50 / max |\n|---|---|---|---|\n")
	report.WriteString(usageRows(usage(t, ns, "app.kubernetes.io/name=crewkube-agent", n), "crewkube-gate", "runner"))
	report.WriteString(usageRows(usage(t, system, "control-plane=controller-manager", 2), "manager"))
	report.WriteString("\n")
}

// controlPlane runs n agents whose Pods KWOK simulates, and measures the operator.
func controlPlane(t *testing.T, n int) {
	nodes := max(1, n/200)
	var y strings.Builder
	for i := range nodes {
		// No taint: the scheduler places the agents' Pods here once the real node is cordoned.
		fmt.Fprintf(&y, `---
apiVersion: v1
kind: Node
metadata:
  name: kwok-%d
  annotations: {kwok.x-k8s.io/node: fake}
  labels: {type: kwok, kubernetes.io/role: agent}
status:
  allocatable: {cpu: "1000", memory: 1Ti, pods: "300"}
  capacity: {cpu: "1000", memory: 1Ti, pods: "300"}
`, i)
	}
	apply(t, y.String())
	real := kubectl(t, "get", "nodes", "-l", "type!=kwok", "-o", "jsonpath={.items[0].metadata.name}")
	kubectl(t, "cordon", real)
	ns := fmt.Sprintf("bench-simulated-%d", n)
	t.Cleanup(func() {
		_, _ = utils.Run(exec.Command("kubectl", "delete", "ns", ns, "--wait", "--timeout=15m"))
		_, _ = utils.Run(exec.Command("kubectl", "uncordon", real))
		_, _ = utils.Run(exec.Command("kubectl", "delete", "nodes", "-l", "type=kwok"))
	})
	apply(t, namespaceYAML(ns, false))
	before := usage(t, system, "control-plane=controller-manager", 2)

	stopSampling := peakMemory()
	start := time.Now()
	apply(t, agentsYAML(ns, n))
	applied := time.Since(start)
	eventually(t, 60*time.Minute, fmt.Sprintf("%d agents Ready", n), func() bool { return readyAgents(t, ns) == n })
	all := time.Since(start)
	p50, p95, _, maximum := percentiles(timesToReady(t, ns))
	during := usage(t, system, "control-plane=controller-manager", 2)

	// One change among n agents: until its new configuration is in its status.
	digest := func() string {
		return kubectl(t, "-n", ns, "get", "agent", "a-0000", "-o", "jsonpath={.status.configDigest}")
	}
	old := digest()
	changed := time.Now()
	kubectl(t, "-n", ns, "patch", "agent", "a-0000", "--type=merge", "-p", `{"spec":{"instructions":"Answer in two sentences."}}`)
	eventually(t, 5*time.Minute, "the change reconciled", func() bool { return digest() != old })
	lag := time.Since(changed)
	peak := stopSampling()

	objects := 0
	for _, kind := range []string{"deployments", "services", "configmaps", "networkpolicies", "serviceaccounts", "controllerrevisions",
		"poddisruptionbudgets"} {
		objects += len(utils.GetNonEmptyLines(kubectl(t, "-n", ns, "get", kind, "-o", "name")))
	}
	restarts := kubectl(t, "-n", system, "get", "pods", "-l", "control-plane=controller-manager",
		"-o", "jsonpath={range .items[*]}{.status.containerStatuses[0].restartCount} {end}")

	fmt.Fprintf(&report, "## %d agents on %d simulated nodes\n\n", n, nodes)
	fmt.Fprintf(&report, "Applied in %.0f s; all Ready %.0f s after the apply; per agent from creation to Ready: p50 %.0f s, "+
		"p95 %.0f s, max %.0f s. One change reconciled in %.1f s. Generated objects: %d. Operator restarts: %s; "+
		"its peak memory, sampled every 15 s: %.0f MiB.\n\n",
		applied.Seconds(), all.Seconds(), p50, p95, maximum, lag.Seconds(), objects, restarts, peak)
	report.WriteString("| Operator | Pods | CPU p50 / max | Memory p50 / max |\n|---|---|---|---|\n")
	report.WriteString(strings.Replace(usageRows(before, "manager"), "| manager |", "| idle |", 1))
	report.WriteString(strings.Replace(usageRows(during, "manager"), "| manager |", fmt.Sprintf("| %d agents |", n), 1))
	report.WriteString("\n")
}
