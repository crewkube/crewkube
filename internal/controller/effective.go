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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// Defaults of 0001 §14.1 decision 13. They live only here, never in the spec.
const (
	defaultTimeout     = 60 * time.Second
	defaultConcurrency = 4
	defaultMaxBody     = 1 << 20
	defaultReplicas    = 1
	defaultHarness     = "nano"
)

// Default interface ask/v1 (decision 7).
var (
	askInput  = json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"],"additionalProperties":false}`)
	askOutput = json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`)
)

// effective is an Agent with every default applied: what the operator renders.
type effective struct {
	namespace, name string
	agent           protocol.AgentConfig
	gate            gate.File
	runnerImage     string
	replicas        int32
	timeout         time.Duration
	gateResources   corev1.ResourceRequirements
	runnerResources corev1.ResourceRequirements
	callerCount     int
	digest          string
}

// invalidSpec is an Agent the operator cannot apply; its message is the condition's message.
type invalidSpec struct{ reason, message string }

func (e *invalidSpec) Error() string { return e.reason + ": " + e.message }

// protocols maps a provider type to the API the runner speaks (0002 §5).
var protocols = map[crewkubev1alpha1.ModelProviderType]string{
	crewkubev1alpha1.ProviderOpenAI:           protocol.OpenAIChat,
	crewkubev1alpha1.ProviderAzureOpenAI:      protocol.OpenAIChat,
	crewkubev1alpha1.ProviderGemini:           protocol.OpenAIChat,
	crewkubev1alpha1.ProviderOpenAICompatible: protocol.OpenAIChat,
	crewkubev1alpha1.ProviderAnthropic:        protocol.AnthropicMessages,
}

// effectiveConfig applies the defaults to an Agent and checks what the API server cannot:
// the schemas, the runner, and the provider. defaultRunnerImage is the operator's nano image.
func effectiveConfig(a *crewkubev1alpha1.Agent, p *crewkubev1alpha1.ModelProvider, defaultRunnerImage string) (*effective, error) {
	spec := a.Spec
	e := &effective{
		namespace: a.Namespace, name: a.Name,
		runnerImage: defaultRunnerImage, replicas: defaultReplicas, timeout: defaultTimeout,
		gateResources:   resources("50m", "64Mi"),
		runnerResources: resources("100m", "128Mi"),
	}

	if r := spec.Runner; r != nil {
		if r.Harness != "" && r.Harness != defaultHarness {
			return nil, &invalidSpec{"UnsupportedRunner", fmt.Sprintf("runner %q: only %s is supported in v0.1", r.Harness, defaultHarness)}
		}
		if r.Image != "" {
			e.runnerImage = r.Image
		}
	}
	// shortcut: only in-cluster openai-compatible providers without a key until the model gateway (step 9).
	if p.Spec.Type != crewkubev1alpha1.ProviderOpenAICompatible {
		return nil, &invalidSpec{"ModelProviderNotSupported",
			fmt.Sprintf("ModelProvider %s has type %s; this version supports openai-compatible only", p.Name, p.Spec.Type)}
	}

	interfaces := spec.Interfaces
	if len(interfaces) == 0 {
		interfaces = []crewkubev1alpha1.Interface{{
			Name: "ask", Version: "v1", AllowedCallers: spec.Callers,
			InputSchema: jsonOf(askInput), OutputSchema: jsonOf(askOutput),
		}}
	}
	compiler := schema.NewCompiler()
	callers := map[string][]string{}
	for _, in := range interfaces {
		id := in.Name + "/" + in.Version
		for _, s := range []struct {
			kind string
			raw  []byte
		}{{"input", in.InputSchema.Raw}, {"output", in.OutputSchema.Raw}} {
			if _, err := compiler.Compile(id+"/"+s.kind, s.raw); err != nil {
				return nil, &invalidSpec{"InvalidSchema", fmt.Sprintf("interface %s: %v", id, err)}
			}
		}
		subjects := []string{}
		for _, c := range in.AllowedCallers {
			sa := c.ServiceAccount
			if c.Agent != "" {
				sa = c.Agent // an agent calls with its own ServiceAccount, named after it
			}
			subjects = append(subjects, "system:serviceaccount:"+a.Namespace+":"+sa)
		}
		callers[id] = subjects
		e.callerCount += len(subjects)
		e.agent.Interfaces = append(e.agent.Interfaces, protocol.InterfaceConfig{
			Name: in.Name, Version: in.Version, Instructions: in.Instructions,
			InputSchema: compact(in.InputSchema.Raw), OutputSchema: compact(in.OutputSchema.Raw),
		})
	}

	e.agent.Contract = protocol.ContractVersion
	e.agent.Agent = protocol.AgentRef{Namespace: a.Namespace, Name: a.Name}
	e.agent.Instructions = spec.Instructions
	e.agent.Model = protocol.ModelConfig{
		Provider: p.Name, Protocol: protocols[p.Spec.Type], Name: spec.Model.Name,
		BaseURL: "http://127.0.0.1:8082/internal/models/" + p.Name,
	}

	concurrency := defaultConcurrency
	e.gate = gate.File{
		Audience: "crewkube.com/" + a.Namespace, Callers: callers, ModelURL: p.Spec.URL,
		MaxBodyBytes: defaultMaxBody,
	}
	if l := spec.Limits; l != nil {
		if l.Concurrency != nil {
			concurrency = int(*l.Concurrency)
		}
		if b := l.Budget; b != nil {
			if b.MaxDuration != nil {
				if b.MaxDuration.Duration < time.Second {
					return nil, &invalidSpec{"InvalidLimits", "limits.budget.maxDuration must be at least 1s"}
				}
				e.timeout = b.MaxDuration.Duration
			}
			if b.MaxModelCalls != nil || b.MaxTokens != nil {
				e.gate.Limits = &protocol.Limits{}
				if b.MaxModelCalls != nil {
					e.gate.Limits.ModelCalls = int(*b.MaxModelCalls)
				}
				if b.MaxTokens != nil {
					e.gate.Limits.Tokens = int(*b.MaxTokens)
				}
			}
		}
	}
	e.gate.Concurrency = concurrency
	e.gate.TimeoutSeconds = int(e.timeout.Round(time.Second) / time.Second)

	if w := spec.Workload; w != nil {
		if w.Replicas != nil {
			e.replicas = *w.Replicas
		}
		if r := w.Resources; r != nil {
			if r.Gate != nil {
				e.gateResources = *r.Gate
			}
			if r.Runner != nil {
				e.runnerResources = *r.Runner
			}
		}
	}

	agentJSON, gateJSON, err := e.files()
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	sum.Write(agentJSON)
	sum.Write(gateJSON)
	sum.Write([]byte(e.runnerImage)) // a new runner image is a new configuration too
	e.digest = hex.EncodeToString(sum.Sum(nil))[:10]
	return e, nil
}

// files renders the two configuration files: the agent's (both containers) and the gate's (gate only).
func (e *effective) files() (agentJSON, gateJSON []byte, err error) {
	agentJSON, err = json.MarshalIndent(e.agent, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	gateJSON, err = json.MarshalIndent(e.gate, "", "  ")
	return agentJSON, gateJSON, err
}

func resources(cpu, memory string) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse(cpu), corev1.ResourceMemory: resource.MustParse(memory)},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(memory)},
	}
}

// compact removes whitespace from a schema, so the digest does not depend on formatting.
func compact(raw []byte) json.RawMessage {
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return raw
	}
	return b.Bytes()
}

func jsonOf(raw json.RawMessage) apiextensionsv1.JSON { return apiextensionsv1.JSON{Raw: raw} }
