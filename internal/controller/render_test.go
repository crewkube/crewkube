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

package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func testProvider() *crewkubev1beta1.ModelProvider {
	return &crewkubev1beta1.ModelProvider{
		Name: "local", Namespace: "shop",
		Spec: crewkubev1beta1.ModelProviderSpec{Type: crewkubev1beta1.ProviderOpenAICompatible, URL: "http://ollama:11434/v1"},
	}
}

func testAgent() *crewkubev1beta1.Agent {
	return &crewkubev1beta1.Agent{
		Name: "helper", Namespace: "shop",
		Spec: crewkubev1beta1.AgentSpec{
			Instructions: "Answer briefly.",
			Model:        crewkubev1beta1.ModelRef{Provider: "local", Name: "qwen3:0.6b"},
			Callers:      []crewkubev1beta1.Caller{{ServiceAccount: "frontend"}, {Agent: "planner"}},
		},
	}
}

var testCluster = cluster{
	gateImage:         "ghcr.io/crewkube/gate:test",
	apiServer:         []apiAddress{{ip: "10.96.0.1", port: 443}, {ip: "172.18.0.2", port: 6443}},
	metricsNamespaces: []string{"monitoring"},
}

// TestRenderDefaultAgent pins everything generated for a minimal Agent; run with -update after intended changes.
func TestRenderDefaultAgent(t *testing.T) {
	e, err := effectiveConfig(testAgent(), testProvider(), nil, "ghcr.io/crewkube/runner-nano:test")
	if err != nil {
		t.Fatal(err)
	}
	objs, err := render(e, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	for _, o := range objs {
		b, err := yaml.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		got.WriteString("---\n")
		got.Write(b)
	}
	golden := filepath.Join("testdata", "default-agent.yaml")
	if *update {
		if err := os.WriteFile(golden, got.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n")), got.Bytes()) {
		t.Errorf("rendering differs from %s; run go test ./internal/controller -run TestRenderDefaultAgent -update and review the diff", golden)
	}
}

func TestEffectiveDefaultsAndOverrides(t *testing.T) {
	e, err := effectiveConfig(testAgent(), testProvider(), nil, "runner:1")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.agent.Interfaces) != 1 || e.agent.Interfaces[0].Name != "ask" || e.agent.Interfaces[0].Version != "v1" {
		t.Errorf("default interface: %+v", e.agent.Interfaces)
	}
	if got := e.gate.Callers["ask/v1"]; strings.Join(got, ",") != "system:serviceaccount:shop:frontend,system:serviceaccount:shop:planner" {
		t.Errorf("callers: %v", got)
	}
	if e.gate.TimeoutSeconds != 60 || e.gate.Concurrency != 4 || e.replicas != 1 || e.gate.Limits != nil {
		t.Errorf("defaults: %+v replicas %d", e.gate, e.replicas)
	}
	if e.agent.Model.BaseURL != "http://127.0.0.1:8082/internal/models/local" || e.gate.ModelURL != "http://ollama:11434/v1" {
		t.Errorf("model: %+v %s", e.agent.Model, e.gate.ModelURL)
	}

	a := testAgent()
	a.Spec.Limits = &crewkubev1beta1.Limits{Concurrency: new(int32(9)), Budget: &crewkubev1beta1.Budget{
		MaxDuration: &metav1.Duration{Duration: 90 * time.Second}, MaxModelCalls: new(int32(3)), MaxTokens: new(int64(5000)),
	}}
	a.Spec.Workload = &crewkubev1beta1.Workload{Replicas: new(int32(3))}
	a.Spec.Runner = &crewkubev1beta1.Runner{Image: "my/runner:2"}
	o, err := effectiveConfig(a, testProvider(), nil, "runner:1")
	if err != nil {
		t.Fatal(err)
	}
	if o.gate.TimeoutSeconds != 90 || o.gate.Concurrency != 9 || o.replicas != 3 || o.runnerImage != "my/runner:2" ||
		o.gate.Limits == nil || o.gate.Limits.ModelCalls != 3 || o.gate.Limits.Tokens != 5000 {
		t.Errorf("overrides: %+v replicas %d image %s", o.gate, o.replicas, o.runnerImage)
	}
	if o.digest == e.digest {
		t.Error("a different configuration kept the digest")
	}
	if again, _ := effectiveConfig(testAgent(), testProvider(), nil, "runner:1"); again.digest != e.digest {
		t.Error("the digest is not stable")
	}
}

func TestEffectiveInterfacesAndSchemaFormatting(t *testing.T) {
	a := testAgent()
	a.Spec.Callers = nil
	a.Spec.Interfaces = []crewkubev1beta1.Interface{{
		Name: "classify", Version: "v2", Instructions: "Pick one.",
		InputSchema:        apiextensionsv1.JSON{Raw: []byte(`{"type": "object"}`)},
		OutputSchema:       &apiextensionsv1.JSON{Raw: []byte(`{"type":"object"}`)},
		AllowedCallers:     []crewkubev1beta1.Caller{{ServiceAccount: "x"}, {Agent: "front", AssertsUser: true}},
		RequireUserContext: true,
	}}
	e, err := effectiveConfig(a, testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	in := e.agent.Interfaces[0]
	if in.Name != "classify" || string(in.InputSchema) != `{"type":"object"}` || in.Instructions != "Pick one." {
		t.Errorf("interface: %+v", in)
	}
	if len(e.gate.Callers["classify/v2"]) != 2 || e.callerCount != 2 {
		t.Errorf("callers: %v", e.gate.Callers)
	}
	if got := e.gate.UserCallers["classify/v2"]; len(got) != 1 || got[0] != "system:serviceaccount:"+a.Namespace+":front" ||
		len(e.gate.RequireUser) != 1 || e.gate.RequireUser[0] != "classify/v2" {
		t.Errorf("user context: %v %v", e.gate.UserCallers, e.gate.RequireUser)
	}
}

func TestEffectiveRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*crewkubev1beta1.Agent, *crewkubev1beta1.ModelProvider)
		reason string
	}{
		"provider access": {func(a *crewkubev1beta1.Agent, p *crewkubev1beta1.ModelProvider) {
			a.Labels = map[string]string{"team": "sales"}
			p.Spec.Access = []crewkubev1beta1.ProviderAccess{{AgentSelector: metav1.LabelSelector{
				MatchLabels: map[string]string{"team": "support"}}}}
		}, "ModelProviderAccessDenied"},
		"invalid schema": {func(a *crewkubev1beta1.Agent, _ *crewkubev1beta1.ModelProvider) {
			a.Spec.Callers = nil
			a.Spec.Interfaces = []crewkubev1beta1.Interface{{Name: "x", Version: "v1",
				InputSchema:  apiextensionsv1.JSON{Raw: []byte(`{"type":"nope"}`)},
				OutputSchema: &apiextensionsv1.JSON{Raw: []byte(`{}`)}}}
		}, "InvalidSchema"},
		"confidence without token probabilities": {func(a *crewkubev1beta1.Agent, _ *crewkubev1beta1.ModelProvider) {
			*a = *decisionAgent()
			a.Spec.Interfaces[0].Decision.MinConfidence, a.Spec.Interfaces[0].Decision.WhenUnsure = new(0.8), "escalate"
		}, "ConfidenceUnsupported"},
		"tiny deadline": {func(a *crewkubev1beta1.Agent, _ *crewkubev1beta1.ModelProvider) {
			a.Spec.Limits = &crewkubev1beta1.Limits{Budget: &crewkubev1beta1.Budget{MaxDuration: &metav1.Duration{Duration: time.Millisecond}}}
		}, "InvalidLimits"},
	} {
		t.Run(name, func(t *testing.T) {
			a, p := testAgent(), testProvider()
			tc.change(a, p)
			_, err := effectiveConfig(a, p, nil, "r")
			var invalid *invalidSpec
			if !errors.As(err, &invalid) || invalid.reason != tc.reason {
				t.Errorf("got %v, want reason %s", err, tc.reason)
			}
		})
	}
}

func decisionAgent() *crewkubev1beta1.Agent {
	a := testAgent()
	a.Spec.Callers = nil
	a.Spec.Interfaces = []crewkubev1beta1.Interface{{
		Name: "decide", Version: "v1", Description: "Pick a route.",
		InputSchema: apiextensionsv1.JSON{Raw: []byte(`{"type":"object","properties":{"title":{"type":"string"}},"required":["title"]}`)},
		Decision: &crewkubev1beta1.Decision{
			Options:  map[string]string{"escalate": "A person must look now", "ignore": "Noise", "auto-resolve": "Known fix"},
			Reason:   true,
			Examples: []crewkubev1beta1.DecisionExample{{Input: apiextensionsv1.JSON{Raw: []byte(`{"title":"Disk full"}`)}, Decision: "escalate"}},
		},
		AllowedCallers: []crewkubev1beta1.Caller{{ServiceAccount: "x"}},
	}}
	return a
}

func TestEffectiveDecision(t *testing.T) {
	e, err := effectiveConfig(decisionAgent(), testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	ic := e.agent.Interfaces[0]
	if ic.Description != "Pick a route." || ic.Decision == nil || len(ic.Decision.Options) != 3 || ic.Decision.Options[0].Name != "auto-resolve" {
		t.Fatalf("decision (options sorted): %+v", ic.Decision)
	}
	want := `{"additionalProperties":false,"properties":{"confidence":{"maximum":1,"minimum":0,"type":"number"},` +
		`"decision":{"enum":["auto-resolve","escalate","ignore"]},"reason":{"type":"string"},"unsure":{"type":"boolean"}},` +
		`"required":["decision","unsure","reason"],"type":"object"}`
	if string(ic.OutputSchema) != want {
		t.Errorf("generated output schema:\n%s\nwant\n%s", ic.OutputSchema, want)
	}

	for name, change := range map[string]func(*crewkubev1beta1.Decision){
		"example with an unknown option": func(d *crewkubev1beta1.Decision) { d.Examples[0].Decision = "panic" },
		"example input not matching":     func(d *crewkubev1beta1.Decision) { d.Examples[0].Input.Raw = []byte(`{"title":3}`) },
	} {
		a := decisionAgent()
		change(a.Spec.Interfaces[0].Decision)
		var invalid *invalidSpec
		if _, err := effectiveConfig(a, testProvider(), nil, "r"); !errors.As(err, &invalid) || invalid.reason != "InvalidSchema" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRenderTelemetry(t *testing.T) {
	e, err := effectiveConfig(testAgent(), testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	env := func(c cluster) map[string][]corev1.EnvVar {
		objs, err := render(e, c)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string][]corev1.EnvVar{}
		for _, o := range objs {
			if d, ok := o.(*appsv1.Deployment); ok {
				for _, ctr := range d.Spec.Template.Spec.Containers {
					// POD_NAME is always there, for the gate's dependency reports.
					out[ctr.Name] = slices.DeleteFunc(slices.Clone(ctr.Env), func(v corev1.EnvVar) bool { return v.Name == "POD_NAME" })
				}
			}
		}
		return out
	}
	if got := env(testCluster); len(got["crewkube-gate"]) != 0 || len(got["runner"]) != 0 {
		t.Errorf("no collector, no variables: %v", got)
	}
	c := testCluster
	c.otlpEndpoint = "http://collector.monitoring:4318"
	got := env(c)
	if g := got["crewkube-gate"]; len(g) != 1 || g[0].Name != "OTEL_EXPORTER_OTLP_ENDPOINT" || g[0].Value != c.otlpEndpoint {
		t.Errorf("gate: %v", g)
	}
	if r := got["runner"]; len(r) != 1 || r[0].Value != "http://127.0.0.1:8082/internal/otlp/v1/traces" {
		t.Errorf("the runner sends its spans through the gate: %v", r)
	}
}

func TestDecisionConfidenceSettings(t *testing.T) {
	a, p := decisionAgent(), testProvider()
	a.Spec.Interfaces[0].Decision.MinConfidence, a.Spec.Interfaces[0].Decision.WhenUnsure = new(0.8), "escalate"
	p.Spec.Capabilities = []crewkubev1beta1.ModelCapability{crewkubev1beta1.ModelTokenProbabilities}
	e, err := effectiveConfig(a, p, nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	d := e.agent.Interfaces[0].Decision
	if !e.agent.Model.TokenProbabilities || d.MinConfidence == nil || *d.MinConfidence != 0.8 || d.WhenUnsure != "escalate" {
		t.Errorf("the runner asks for token probabilities, the gate gets the threshold: %v %+v", e.agent.Model, d)
	}
	plain, err := effectiveConfig(testAgent(), p, nil, "r")
	if err != nil || plain.agent.Model.TokenProbabilities {
		t.Errorf("an agent without decisions asks for no token probabilities, so its digest stays: %v", err)
	}
}

// The provider's settings for the agent's model name reach the runner; other names get none (0001 §5).
func TestModelSettings(t *testing.T) {
	a, p := testAgent(), testProvider()
	p.Spec.Models = []crewkubev1beta1.ModelSettings{
		{Name: "other", Temperature: new(1.0)},
		{Name: a.Spec.Model.Name, Temperature: new(0.2), MaxOutputTokens: new(int32(512)),
			Pricing: &crewkubev1beta1.ModelPricing{Input: "3", Output: "0.15"}},
	}
	a.Spec.Limits = &crewkubev1beta1.Limits{Budget: &crewkubev1beta1.Budget{MaxCost: "0.25"}}
	e, err := effectiveConfig(a, p, nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	if s := e.agent.Model.Settings; s == nil || *s.Temperature != 0.2 || s.MaxOutputTokens != 512 {
		t.Errorf("settings %+v", s)
	}
	// The price reaches only the gate, per token in millionths; the runner never sees it.
	if pr := e.gate.Pricing; pr == nil || pr.Input != 3 || pr.Output != 0.15 || e.gate.MaxCost != 250_000 {
		t.Errorf("pricing %+v, maxCost %d", pr, e.gate.MaxCost)
	}
	if b, _ := json.Marshal(e.agent); strings.Contains(string(b), "pricing") {
		t.Errorf("agent.json has the price: %s", b)
	}
	p.Spec.Models = p.Spec.Models[:1]
	if e, _ := effectiveConfig(a, p, nil, "r"); e.agent.Model.Settings != nil {
		t.Errorf("a model not listed keeps the provider's defaults: %+v", e.agent.Model.Settings)
	}
}

func TestGuardrailsReachTheGate(t *testing.T) {
	a := decisionAgent()
	a.Spec.Interfaces[0].Guardrails = &crewkubev1beta1.Guardrails{
		Input: []crewkubev1beta1.Guardrail{{Check: "pii", Action: "redact"}}}
	e, err := effectiveConfig(a, testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	if g := e.gate.Guardrails["decide/v1"]; g == nil || g.Input[0].Check != "pii" {
		t.Errorf("the gate gets the guardrails: %v", e.gate.Guardrails)
	}
	plain, _ := effectiveConfig(testAgent(), testProvider(), nil, "r")
	if b, _ := json.Marshal(plain.gate); strings.Contains(string(b), "guardrails") {
		t.Error("without guardrails gate.json is unchanged, so the digest stays")
	}

	a.Spec.Interfaces[0].Guardrails.Output = []crewkubev1beta1.Guardrail{{CEL: "self.("}}
	var invalid *invalidSpec
	if _, err := effectiveConfig(a, testProvider(), nil, "r"); !errors.As(err, &invalid) || invalid.reason != "InvalidGuardrail" {
		t.Errorf("an invalid rule is refused: %v", err)
	}
}

// Replicas spread softly over nodes; in Job mode only the serving replicas count, not the runs' Jobs.
func TestDeploymentSpreadsOverNodes(t *testing.T) {
	e, err := effectiveConfig(testAgent(), testProvider(), nil, "ghcr.io/crewkube/runner-nano:test")
	if err != nil {
		t.Fatal(err)
	}
	for _, job := range []bool{false, true} {
		e.jobMode = job
		spread := deployment(e, testCluster).Spec.Template.Spec.TopologySpreadConstraints
		if len(spread) != 1 || spread[0].WhenUnsatisfiable != corev1.ScheduleAnyway || spread[0].TopologyKey != corev1.LabelHostname {
			t.Fatalf("job mode %v: spread %+v", job, spread)
		}
		if got, want := spread[0].LabelSelector.MatchLabels, serviceSelector(e); !maps.Equal(got, want) {
			t.Errorf("job mode %v: spread counts %v, want the Service's Pods %v", job, got, want)
		}
	}
}
