//go:build releaseeval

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

// Package releaseeval runs the release evaluation set (0001 §14.5 B5) in its own kind cluster: make
// release-eval. RELEASE_EVAL_MODEL=local runs it on Ollama with RELEASE_EVAL_LOCAL_MODEL; hosted runs it
// on a provider of type RELEASE_EVAL_PROVIDER (default openai: OpenAI's smallest current model) with model RELEASE_EVAL_MODEL_NAME and key RELEASE_EVAL_API_KEY.
package releaseeval

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/crewkube/crewkube/test/utils"
)

const (
	namespace    = "crewkube-eval"
	baselineFile = "test/releaseeval/baseline.json"
)

// B5: the pass rate a release needs, and how far it may fall below the previous release's.
// The local small model varies by about 7 points between runs of the same code (0.812-0.887).
var (
	minimum = map[string]float64{"local": 0.7, "hosted": 0.9}
	maxDrop = map[string]float64{"local": 0.10, "hosted": 0.05}
)

func TestReleaseEvaluation(t *testing.T) {
	// utils.Run finds the project from test/e2e only; from here it runs in the working directory.
	if err := os.Chdir("../.."); err != nil {
		t.Fatal(err)
	}
	model := env("RELEASE_EVAL_MODEL", "local")
	if _, ok := minimum[model]; !ok {
		t.Fatalf("RELEASE_EVAL_MODEL is %q: local or hosted", model)
	}
	for _, name := range []string{"operator", "gate", "runner-nano"} {
		if err := utils.LoadImageToKindClusterWithName("ghcr.io/crewkube/" + name + ":dev"); err != nil {
			t.Fatal(err)
		}
	}
	kubectl(t, "create", "ns", "crewkube-system")
	// One replica each: high availability is not what this measures.
	if _, err := utils.Run(exec.Command("make", "deploy", "DEPLOY_ARGS=--set operator.replicas=1 --set flowEngine.replicas=1")); err != nil {
		// What kept the control plane from starting, for a run on a machine nobody can look at.
		pods, _ := utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "get", "pods", "-o", "wide"))
		events, _ := utils.Run(exec.Command("kubectl", "-n", "crewkube-system", "get", "events", "--sort-by=.lastTimestamp"))
		t.Fatalf("%v\n%s\n%s", err, pods, events)
	}

	set, err := os.ReadFile("test/releaseeval/set.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var resources, evaluations []string
	for doc := range strings.SplitSeq(string(set), "\n---\n") {
		if strings.Contains(doc, "\nkind: AgentEvaluation\n") {
			evaluations = append(evaluations, doc)
		} else {
			resources = append(resources, doc)
		}
	}
	modelName := provider(t, model, strings.Join(resources[:1], ""))
	apply(t, strings.ReplaceAll(strings.Join(resources, "\n---\n"), "MODEL_NAME", modelName))
	kubectl(t, "-n", namespace, "create", "serviceaccount", "caller")
	for _, agent := range []string{"extract", "orders", "router", "rater"} {
		kubectl(t, "-n", namespace, "wait", "agent/"+agent, "--for=condition=Ready", "--timeout=10m")
	}
	report := fmt.Sprintf("# Release evaluation, %s on %s\n\n| Evaluation | Passed | Cases | Failed cases |\n|---|---|---|---|\n",
		model, modelName)
	passed, total := 0, 0
	// One evaluation at a time: on a local model on CPU, parallel calls only queue in Ollama.
	for _, doc := range evaluations {
		name := between(doc, "\n  name: ", "\n")
		apply(t, doc)
		var phase string
		eventually(t, 2*time.Hour, "evaluation "+name, func() bool {
			phase = kubectl(t, "-n", namespace, "get", "agentevaluation", name, "-o", "jsonpath={.status.phase}")
			return phase == "Passed" || phase == "Failed" || phase == "Error"
		})
		if phase == "Error" {
			t.Fatalf("evaluation %s could not run: %s", name,
				kubectl(t, "-n", namespace, "get", "agentevaluation", name, "-o", "jsonpath={.status.conditions}"))
		}
		var status struct {
			Cases  struct{ Total, Passed int }
			Failed []struct{ Case, Reason string }
		}
		if err := json.Unmarshal([]byte(kubectl(t, "-n", namespace, "get", "agentevaluation", name,
			"-o", "jsonpath={.status}")), &status); err != nil {
			t.Fatal(err)
		}
		var failed []string
		for _, f := range status.Failed {
			failed = append(failed, f.Case+": "+strings.ReplaceAll(f.Reason, "|", "/"))
		}
		report += fmt.Sprintf("| %s | %d | %d | %s |\n", name, status.Cases.Passed, status.Cases.Total, strings.Join(failed, "<br>"))
		passed, total = passed+status.Cases.Passed, total+status.Cases.Total
	}
	rate := float64(passed) / float64(total)
	need := minimum[model]
	baseline := map[string]float64{}
	if data, err := os.ReadFile(baselineFile); err == nil {
		if err := json.Unmarshal(data, &baseline); err != nil {
			t.Fatal(err)
		}
	}
	if previous, ok := baseline[model]; ok {
		need = max(need, previous-maxDrop[model])
	}
	report += fmt.Sprintf("\nPass rate %.3f (%d of %d); a release needs %.3f.\n", rate, passed, total, need)
	out := env("RELEASE_EVAL_OUT", "/tmp/crewkube-release-eval.md")
	if err := os.WriteFile(out, []byte(report), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Log("report in " + out + ":\n" + report)
	if os.Getenv("RELEASE_EVAL_RECORD") == "true" {
		baseline[model] = rate
		data, _ := json.MarshalIndent(baseline, "", "  ")
		if err := os.WriteFile(baselineFile, append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if rate < need {
		t.Fatalf("pass rate %.3f is below %.3f", rate, need)
	}
}

// provider creates ModelProvider release-model, after the namespace (the set's first document), and
// returns the model name.
func provider(t *testing.T, model, namespaceDoc string) string {
	apply(t, namespaceDoc)
	if model == "local" {
		name := env("RELEASE_EVAL_LOCAL_MODEL", "qwen3:1.7b")
		kubectl(t, "apply", "-n", namespace, "-f", "hack/demo/ollama.yaml")
		// Room for a model of a few billion parameters; the demo's limit fits Qwen3 0.6B.
		kubectl(t, "-n", namespace, "set", "resources", "deployment/ollama", "--limits=memory=8Gi", "--requests=cpu=2,memory=4Gi")
		kubectl(t, "-n", namespace, "rollout", "status", "deployment/ollama", "--timeout=15m")
		kubectl(t, "-n", namespace, "exec", "deployment/ollama", "--", "ollama", "pull", name)
		apply(t, `apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: release-model
  namespace: `+namespace+`
spec:
  type: openai-compatible
  url: http://ollama:11434/v1
`)
		return name
	}
	typ, name, key := env("RELEASE_EVAL_PROVIDER", "openai"), os.Getenv("RELEASE_EVAL_MODEL_NAME"), os.Getenv("RELEASE_EVAL_API_KEY")
	if typ == "" || name == "" || key == "" {
		t.Fatal("a hosted run needs RELEASE_EVAL_PROVIDER, RELEASE_EVAL_MODEL_NAME, and RELEASE_EVAL_API_KEY")
	}
	// The key goes in through stdin, never on a command line.
	secret := exec.Command("kubectl", "-n", namespace, "create", "secret", "generic", "release-model-key",
		"--from-file=api-key=/dev/stdin")
	secret.Stdin = strings.NewReader(key)
	if out, err := utils.Run(secret); err != nil {
		t.Fatal(out, err)
	}
	kubectl(t, "-n", namespace, "annotate", "secret", "release-model-key", "crewkube.com/usable-by=modelprovider/release-model")
	apply(t, `apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: release-model
  namespace: `+namespace+`
spec:
  type: `+strconv.Quote(typ)+`
  credentialRef:
    name: release-model-key
    key: api-key
`)
	return name
}

func env(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func between(s, start, end string) string {
	_, after, _ := strings.Cut(s, start)
	v, _, _ := strings.Cut(after, end)
	return strings.TrimSpace(v)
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

// apply retries for a while: right after the operator starts, its admission webhook may not answer yet.
func apply(t *testing.T, yaml string) {
	t.Helper()
	var out string
	eventually(t, 2*time.Minute, "apply", func() bool {
		cmd := exec.Command("kubectl", "apply", "--server-side", "-f", "-")
		cmd.Stdin = strings.NewReader(yaml)
		var err error
		out, err = utils.Run(cmd)
		return err == nil
	})
	_ = out
}

func eventually(t *testing.T, timeout time.Duration, what string, f func() bool) {
	t.Helper()
	for deadline := time.Now().Add(timeout); !f(); time.Sleep(5 * time.Second) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s", what, timeout)
		}
	}
}
