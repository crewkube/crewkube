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
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/oci"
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
	// gateInternalURL is the gate's loopback-only internal port (0002 §4).
	gateInternalURL = "http://127.0.0.1:8082"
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
	replicasSet     bool // unset: the operator leaves the count to an autoscaler or kubectl scale
	timeout         time.Duration
	gateResources   corev1.ResourceRequirements
	runnerResources corev1.ResourceRequirements
	callerCount     int
	digest          string
	viaGateway      bool // the provider is reached through the namespace's model gateway
	// skillData holds the skills' files by ConfigMap key; skillItems mount them under SkillsPath.
	skillData  map[string]string
	skillItems []corev1.KeyToPath
	// ociSkills are fetched by an init container into the runner's skills volume; pullSecrets
	// names the Secrets it mounts for them.
	ociSkills   []oci.FetchItem
	pullSecrets []string
	// toolAudiences maps each token file the gate's tools use to its audience; toolSecrets each
	// credential file to the ToolProvider's Secret key.
	toolAudiences map[string]string
	toolSecrets   map[string]corev1.SecretKeySelector
	// egress are the Pods the agent may connect to, resolved by the reconciler (egress.go).
	egress []networkingv1.NetworkPolicyPeer
	// policy is what the covering AgentPolicies add, outside the revision; nil when none was evaluated.
	policy *policyResult
	// onDemand is set for mode OnDemand.
	onDemand *onDemand
	// jobMode runs each async run in a Job of its own (0001 §9).
	jobMode bool
	// runtimeClass is the RuntimeClass the agent's Pods run under, such as a sandbox.
	runtimeClass string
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
// refs holds the Skills, Agents, and Services the Agent names that exist; nil means none.
func effectiveConfig(a *crewkubev1alpha1.Agent, p *crewkubev1alpha1.ModelProvider,
	refs *references, defaultRunnerImage string) (*effective, error) {
	if refs == nil {
		refs = &references{}
	}
	spec := a.Spec
	e := &effective{
		namespace: a.Namespace, name: a.Name,
		runnerImage: defaultRunnerImage, replicas: defaultReplicas, timeout: defaultTimeout,
		gateResources:   resources("50m", "64Mi"),
		runnerResources: resources("100m", "128Mi"),
	}

	if r := spec.Runner; r != nil {
		if r.Harness != "" && r.Harness != defaultHarness {
			return nil, &invalidSpec{"UnsupportedRunner", fmt.Sprintf("runner %q: the only built-in runner is %s; a custom runner sets runner.image", r.Harness, defaultHarness)}
		}
		if r.Image != "" {
			e.runnerImage = r.Image
		}
	}
	if err := checkProvider(a, p); err != nil {
		return nil, err
	}

	interfaces := interfacesOf(&spec)
	compiler := schema.NewCompiler()
	callers, userCallers, requireUser, requireVerified := map[string][]string{}, map[string][]string{}, []string{}, []string{}
	guardrails := map[string]*crewkubev1alpha1.Guardrails{}
	for _, in := range interfaces {
		ic, err := interfaceConfig(compiler, in)
		if err != nil {
			return nil, err
		}
		key := ic.Name + "/" + ic.Version
		if err := checkIssuers(key, in.AllowedCallers, refs.issuers); err != nil {
			return nil, err
		}
		subjects, asserting := callerSubjects(a, in.AllowedCallers, refs.namespaceAgents)
		if len(asserting) > 0 {
			userCallers[key] = asserting
		}
		callers[key] = subjects
		if in.RequireUserContext || in.RequireVerifiedUser {
			requireUser = append(requireUser, key)
		}
		if in.RequireVerifiedUser {
			requireVerified = append(requireVerified, key)
		}
		e.callerCount += len(subjects)
		e.agent.Interfaces = append(e.agent.Interfaces, ic)
		if err := checkConfidence(ic, p); err != nil {
			return nil, err
		}
		if err := addGuardrails(guardrails, key, in.Guardrails); err != nil {
			return nil, err
		}
	}
	decisions := slices.ContainsFunc(e.agent.Interfaces, func(ic protocol.InterfaceConfig) bool { return ic.Decision != nil })

	e.agent.Contract = protocol.ContractVersion
	e.agent.GateURL = gateInternalURL
	e.agent.Agent = protocol.AgentRef{Namespace: a.Namespace, Name: a.Name}
	e.agent.Instructions = spec.Instructions
	e.agent.Model = protocol.ModelConfig{
		Provider: p.Name, Type: string(p.Spec.Type), Protocol: protocols[p.Spec.Type], Name: spec.Model.Name,
		BaseURL: gateInternalURL + "/internal/models/" + p.Name, TokenProbabilities: decisions && tokenProbabilities(p),
		Settings: modelSettings(p, spec.Model.Name), ServerTools: spec.Model.ServerTools,
	}

	concurrency := defaultConcurrency
	e.gate = gate.File{
		Audience: "crewkube.com/" + a.Namespace, Callers: callers, ModelURL: providerURL(p),
		UserCallers: userCallers, RequireUser: requireUser, RequireVerifiedUser: requireVerified, Guardrails: guardrails,
		MaxBodyBytes: defaultMaxBody, Pricing: modelPricing(p, spec.Model.Name),
	}
	if e.viaGateway = viaGateway(p); e.viaGateway {
		e.gate.ModelURL = gatewayURL(a.Namespace, p.Name)
		e.gate.ModelTokenFile = serviceAccountDir + gatewayTokenFile
	}
	if l := spec.Limits; l != nil {
		if l.Concurrency != nil {
			concurrency = int(*l.Concurrency)
		}
		if err := e.applyLimits(l); err != nil {
			return nil, err
		}
	}
	e.gate.Concurrency = concurrency
	e.gate.TimeoutSeconds = int(e.timeout.Round(time.Second) / time.Second)

	e.applyWorkload(spec.Workload)

	if err := e.addTools(a, refs); err != nil {
		return nil, err
	}
	if err := e.addGuards(a, refs); err != nil {
		return nil, err
	}
	if err := e.addStores(a, refs); err != nil {
		return nil, err
	}
	if err := e.addMemories(a, refs); err != nil {
		return nil, err
	}
	if err := e.addSkills(a, refs.skills); err != nil {
		return nil, err
	}
	agentJSON, gateJSON, err := e.files()
	if err != nil {
		return nil, err
	}
	size := len(agentJSON) + len(gateJSON)
	for _, v := range e.skillData {
		size += len(v)
	}
	if size > maxConfigMap {
		return nil, &invalidSpec{"SkillsTooLarge", fmt.Sprintf(
			"the agent's configuration and skills have %d bytes; at most %d fit into its ConfigMap", size, maxConfigMap)}
	}
	sum := sha256.New()
	sum.Write(agentJSON)
	sum.Write(gateJSON)
	sum.Write([]byte(e.runnerImage)) // a new runner image is a new configuration too
	e.digest = hex.EncodeToString(sum.Sum(nil))[:10]
	e.gate.Revision = e.digest // after the digest, which it cannot be part of
	return e, nil
}

// applyWorkload applies the replicas and compute resources the Agent sets.
func (e *effective) applyWorkload(w *crewkubev1alpha1.Workload) {
	if w == nil {
		return
	}
	if w.Replicas != nil {
		e.replicas, e.replicasSet = *w.Replicas, true
	}
	e.applyOnDemand(w)
	e.jobMode = w.Mode == crewkubev1alpha1.ModeJob
	e.runtimeClass = w.RuntimeClassName
	if r := w.Resources; r != nil {
		if r.Gate != nil {
			e.gateResources = *r.Gate
		}
		if r.Runner != nil {
			e.runnerResources = *r.Runner
		}
	}
}

// applyBudget applies limits.budget: the deadline, and the limits the gate sends to the runner.
// applyLimits applies limits.budget and limits.maxArtifactBytes.
func (e *effective) applyLimits(l *crewkubev1alpha1.Limits) error {
	if m := l.MaxArtifactBytes; m != nil {
		if m.Sign() <= 0 {
			return &invalidSpec{"InvalidLimits", "limits.maxArtifactBytes must be positive"}
		}
		e.gate.MaxArtifactBytes = m.Value()
	}
	return e.applyBudget(l.Budget)
}

func (e *effective) applyBudget(b *crewkubev1alpha1.Budget) error {
	if b == nil {
		return nil
	}
	if b.MaxDuration != nil {
		if b.MaxDuration.Duration < time.Second {
			return &invalidSpec{"InvalidLimits", "limits.budget.maxDuration must be at least 1s"}
		}
		e.timeout = b.MaxDuration.Duration
	}
	if b.MaxDelegationDepth != nil {
		d := int(*b.MaxDelegationDepth)
		e.gate.MaxDelegationDepth = &d
	}
	if b.MaxAgentInvocations != nil {
		e.gate.MaxAgentInvocations = int(*b.MaxAgentInvocations)
	}
	e.gate.MaxCost, _ = protocol.ParseAmount(b.MaxCost) // empty is unlimited; the CRD's pattern admits only amounts
	if b.MaxModelCalls == nil && b.MaxTokens == nil && b.MaxToolCalls == nil {
		return nil
	}
	e.gate.Limits = &protocol.Limits{}
	if b.MaxModelCalls != nil {
		e.gate.Limits.ModelCalls = int(*b.MaxModelCalls)
	}
	if b.MaxTokens != nil {
		e.gate.Limits.Tokens = int(*b.MaxTokens)
	}
	if b.MaxToolCalls != nil {
		e.gate.Limits.ToolCalls = int(*b.MaxToolCalls)
	}
	return nil
}

// tokenProbabilities reports whether a provider's models return token probabilities (0001 §3):
// openai and azure-openai by type, an openai-compatible provider only when it declares them.
func tokenProbabilities(p *crewkubev1alpha1.ModelProvider) bool {
	switch p.Spec.Type {
	case crewkubev1alpha1.ProviderOpenAI, crewkubev1alpha1.ProviderAzureOpenAI:
		return true
	case crewkubev1alpha1.ProviderOpenAICompatible:
		return slices.Contains(p.Spec.Capabilities, crewkubev1alpha1.ModelTokenProbabilities)
	}
	return false
}

// addGuardrails checks an interface's guardrails and hands them to the gate, which enforces them.
func addGuardrails(all map[string]*crewkubev1alpha1.Guardrails, key string, g *crewkubev1alpha1.Guardrails) error {
	if g == nil || len(g.Input)+len(g.Output)+len(g.ToolResults) == 0 {
		return nil
	}
	if err := gate.CheckGuardrails(g); err != nil {
		return &invalidSpec{reasonInvalidGuardrail, fmt.Sprintf("interface %s: %v", key, err)}
	}
	all[key] = g
	return nil
}

// checkConfidence refuses minConfidence on a provider without token probabilities (0001 §3).
func checkConfidence(ic protocol.InterfaceConfig, p *crewkubev1alpha1.ModelProvider) error {
	if ic.Decision == nil || ic.Decision.MinConfidence == nil || tokenProbabilities(p) {
		return nil
	}
	return &invalidSpec{"ConfidenceUnsupported", fmt.Sprintf("interface %s/%s sets minConfidence, but ModelProvider %s "+
		"has no token probabilities (openai and azure-openai have them; an openai-compatible provider declares "+
		"capabilities: [tokenProbabilities])", ic.Name, ic.Version, p.Name)}
}

// checkProvider refuses a provider the Agent cannot use.
func checkProvider(a *crewkubev1alpha1.Agent, p *crewkubev1alpha1.ModelProvider) error {
	if admitted, err := gate.ProviderAdmits(p, a.Labels); err != nil || !admitted {
		return &invalidSpec{"ModelProviderAccessDenied",
			fmt.Sprintf("ModelProvider %s does not admit this Agent: no entry of its access matches the Agent's labels", p.Name)}
	}
	return nil
}

// serviceAccountDir is where the gate's projected tokens are mounted.
const serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount/"

// maxConfigMap leaves room below Kubernetes' 1 MiB object limit for keys and metadata.
const maxConfigMap = 900 << 10

// addSkills checks the Agent's skills (0001 §5): each exists and is valid, the Agent declares the
// tools it requires, and a skill with scripts is used with ignoreScripts, because nano cannot run code.
func (e *effective) addSkills(a *crewkubev1alpha1.Agent, skills map[string]*crewkubev1alpha1.Skill) error {
	e.skillData = map[string]string{}
	for i, ref := range a.Spec.Skills {
		s, ok := skills[ref.Name]
		if !ok {
			return &invalidSpec{"SkillNotFound", fmt.Sprintf("Skill %s does not exist in namespace %s", ref.Name, a.Namespace)}
		}
		if s.Spec.Source == nil {
			if problem := checkSkill(s.Name, &s.Spec); problem != "" {
				return &invalidSpec{"SkillNotReady", fmt.Sprintf("Skill %s is invalid: %s", s.Name, problem)}
			}
		} else if c := meta.FindStatusCondition(s.Status.Conditions, condReady); c == nil ||
			c.Status != metav1.ConditionTrue || s.Status.ObservedGeneration != s.Generation {
			why := "it has not been fetched yet"
			if c != nil && c.Status == metav1.ConditionFalse {
				why = c.Message
			}
			return &invalidSpec{"SkillNotReady", fmt.Sprintf("Skill %s is not ready: %s", s.Name, why)}
		}
		if s.Spec.Requires != nil {
			for _, tool := range s.Spec.Requires.Tools {
				if !slices.ContainsFunc(a.Spec.Tools, func(t crewkubev1alpha1.Tool) bool { return t.Name == tool }) {
					return &invalidSpec{"SkillToolMissing", fmt.Sprintf(
						"Skill %s requires the tool %s, which the agent does not declare", s.Name, tool)}
				}
			}
		}
		if (hasScripts(&s.Spec) || s.Status.Scripts && s.Spec.Source != nil) && !ref.IgnoreScripts {
			return &invalidSpec{"UnsupportedCapability", fmt.Sprintf(
				"Skill %s has scripts, which the built-in runner cannot run; set ignoreScripts: true on the reference to load only its instructions and files", s.Name)}
		}
		if s.Spec.Source != nil {
			e.addOCISkill(s, ref.IgnoreScripts)
			continue
		}
		paths, files := skillFiles(s.Name, &s.Spec, ref.IgnoreScripts)
		for j, p := range paths {
			key := fmt.Sprintf("skill-%d-%d", i, j) // ConfigMap keys cannot hold the paths' slashes
			e.skillData[key] = files[p]
			e.skillItems = append(e.skillItems, corev1.KeyToPath{Key: key, Path: s.Name + "/" + p})
		}
		e.agent.Skills = append(e.agent.Skills, protocol.SkillConfig{
			Name: s.Name, Description: s.Spec.Description, Path: protocol.SkillsPath + "/" + s.Name,
			Files: paths, Digest: skillDigest(s.Name, &s.Spec),
		})
	}
	return nil
}

// pullSecretDir is where the init container finds each pull secret, in a folder named after it.
const pullSecretDir = "/etc/crewkube/pull/"

// addOCISkill records an OCI skill as the Skill's status describes it; the init container fetches
// the files and checks them against the digest.
func (e *effective) addOCISkill(s *crewkubev1alpha1.Skill, ignoreScripts bool) {
	src := s.Spec.Source.OCI
	item := oci.FetchItem{Name: s.Name, Reference: src.Reference, PlainHTTP: src.PlainHTTP, IgnoreScripts: ignoreScripts}
	if src.PullSecretRef != nil {
		item.PullSecret = pullSecretDir + src.PullSecretRef.Name + "/config.json"
		if !slices.Contains(e.pullSecrets, src.PullSecretRef.Name) {
			e.pullSecrets = append(e.pullSecrets, src.PullSecretRef.Name)
		}
	}
	e.ociSkills = append(e.ociSkills, item)
	var files []string
	for _, p := range s.Status.Files {
		if !ignoreScripts || !strings.HasPrefix(p, scriptsDir) {
			files = append(files, p)
		}
	}
	e.agent.Skills = append(e.agent.Skills, protocol.SkillConfig{
		Name: s.Name, Description: s.Status.Description, Path: protocol.SkillsPath + "/" + s.Name,
		Files: files, Digest: s.Status.Digest,
	})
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

// interfaceConfig checks one interface and turns it into its runner configuration;
// for a decision interface it generates the output schema.
func interfaceConfig(compiler *schema.Compiler, in crewkubev1alpha1.Interface) (protocol.InterfaceConfig, error) {
	id := in.Name + "/" + in.Version
	ic := protocol.InterfaceConfig{
		Name: in.Name, Version: in.Version, Description: in.Description, Instructions: in.Instructions,
		InputSchema: compact(in.InputSchema.Raw),
	}
	invalid := func(format string, args ...any) error {
		return &invalidSpec{"InvalidSchema", "interface " + id + ": " + fmt.Sprintf(format, args...)}
	}
	input, err := compiler.Compile(id+"/input", ic.InputSchema)
	if err != nil {
		return ic, invalid("%v", err)
	}
	switch {
	case in.Decision != nil:
		d := in.Decision
		ic.Decision = &protocol.Decision{Reason: d.Reason, MinConfidence: d.MinConfidence, WhenUnsure: d.WhenUnsure}
		for _, name := range slices.Sorted(maps.Keys(d.Options)) {
			if name == "" {
				return ic, invalid("a decision option needs a name")
			}
			ic.Decision.Options = append(ic.Decision.Options, protocol.DecisionOption{Name: name, Description: d.Options[name]})
		}
		for i, ex := range d.Examples {
			if _, ok := d.Options[ex.Decision]; !ok {
				return ic, invalid("example %d decides %q, which is not an option", i+1, ex.Decision)
			}
			if problem := schema.Validate(input, ex.Input.Raw); problem != "" {
				return ic, invalid("example %d's input does not match the input schema: %s", i+1, problem)
			}
			ic.Decision.Examples = append(ic.Decision.Examples, protocol.DecisionExample{Input: compact(ex.Input.Raw), Decision: ex.Decision})
		}
		ic.OutputSchema = decisionSchema(ic.Decision)
	case in.OutputSchema != nil:
		ic.OutputSchema = compact(in.OutputSchema.Raw)
	}
	if _, err := compiler.Compile(id+"/output", ic.OutputSchema); err != nil {
		return ic, invalid("%v", err)
	}
	if s := in.Session; s != nil {
		ic.Session = &protocol.Session{}
		if s.StateSchema != nil {
			ic.Session.StateSchema = compact(s.StateSchema.Raw)
			if len(ic.Session.StateSchema) > maxStateSchema {
				return ic, invalid("stateSchema has %d bytes; at most %d", len(ic.Session.StateSchema), maxStateSchema)
			}
			if _, err := compiler.Compile(id+"/state", ic.Session.StateSchema); err != nil {
				return ic, invalid("stateSchema: %v", err)
			}
		}
	}
	return ic, nil
}

// decisionSchema is the generated output schema of a decision interface (0001 §3).
func decisionSchema(d *protocol.Decision) json.RawMessage {
	names := make([]string, 0, len(d.Options))
	for _, o := range d.Options {
		names = append(names, o.Name)
	}
	props := map[string]any{
		"decision":   map[string]any{"enum": names},
		"confidence": map[string]any{"type": "number", "minimum": 0, "maximum": 1},
		"unsure":     map[string]any{"type": "boolean"},
	}
	required := []string{"decision", "unsure"}
	if d.Reason {
		props["reason"] = map[string]any{"type": "string"}
		required = append(required, "reason")
	}
	out, _ := json.Marshal(map[string]any{
		"type": "object", "properties": props, "required": required, "additionalProperties": false,
	})
	return out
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

// modelSettings are the provider's settings for the agent's model name, or nil (0001 §5, models[]).
func modelSettings(p *crewkubev1alpha1.ModelProvider, model string) *protocol.ModelSettings {
	i := slices.IndexFunc(p.Spec.Models, func(m crewkubev1alpha1.ModelSettings) bool { return m.Name == model })
	if i < 0 {
		return nil
	}
	m := p.Spec.Models[i]
	s := &protocol.ModelSettings{Temperature: m.Temperature}
	if m.MaxOutputTokens != nil {
		s.MaxOutputTokens = int(*m.MaxOutputTokens)
	}
	return s
}

// modelPricing is the provider's price for the agent's model name, for the gate only, or nil (0001 §6.4).
func modelPricing(p *crewkubev1alpha1.ModelProvider, model string) *gate.Pricing {
	i := slices.IndexFunc(p.Spec.Models, func(m crewkubev1alpha1.ModelSettings) bool { return m.Name == model })
	if i < 0 || p.Spec.Models[i].Pricing == nil {
		return nil
	}
	// A price per million tokens is the same number as millionths of the currency per token.
	in, _ := protocol.ParseAmount(p.Spec.Models[i].Pricing.Input)
	out, _ := protocol.ParseAmount(p.Spec.Models[i].Pricing.Output)
	return &gate.Pricing{Input: float64(in) / 1e6, Output: float64(out) / 1e6}
}

// checkIssuers refuses an issuer caller entry that names no issuer the chart trusts.
func checkIssuers(key string, allowed []crewkubev1alpha1.Caller, issuers []string) error {
	for _, c := range allowed {
		if c.Issuer != nil && !slices.Contains(issuers, c.Issuer.Name) {
			return &invalidSpec{"IssuerNotFound", fmt.Sprintf("interface %s: no trusted issuer is named %s (Helm value userIssuers)",
				key, c.Issuer.Name)}
		}
	}
	return nil
}

// callerSubjects maps allowed callers to the token subjects of their ServiceAccounts, and lists those
// trusted to assert a user context. Agents chosen by label come from the namespace's Agents.
func callerSubjects(a *crewkubev1alpha1.Agent, allowed []crewkubev1alpha1.Caller,
	namespaceAgents []crewkubev1alpha1.Agent) (subjects, asserting []string) {
	subjects = []string{}
	for _, c := range allowed {
		if c.AgentSelector != nil {
			for _, other := range namespaceAgents {
				if other.Name != a.Name && selects(c.AgentSelector, other.Labels) {
					subjects = append(subjects, "system:serviceaccount:"+a.Namespace+":"+other.Name)
				}
			}
			continue
		}
		if c.Issuer != nil {
			// The gate admits issuer:<name> for every user, issuer:<name>#<group> for a group's users.
			if len(c.Issuer.Groups) == 0 {
				subjects = append(subjects, "issuer:"+c.Issuer.Name)
			}
			for _, group := range c.Issuer.Groups {
				subjects = append(subjects, "issuer:"+c.Issuer.Name+"#"+group)
			}
			continue
		}
		sa := c.ServiceAccount
		switch {
		case c.Agent != "":
			sa = c.Agent // an agent calls with its own ServiceAccount, named after it
		case c.Trigger != "":
			sa = triggerServiceAccount(c.Trigger)
		case c.Flow != "":
			sa = flowServiceAccount(c.Flow)
		}
		subjects = append(subjects, "system:serviceaccount:"+a.Namespace+":"+sa)
		if c.AssertsUser {
			asserting = append(asserting, subjects[len(subjects)-1])
		}
	}
	return subjects, asserting
}
