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

package v1beta1

import (
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// Enforcement says what a violated rule does.
// +kubebuilder:validation:Enum=Hard;Soft
type Enforcement string

const (
	// EnforcementHard refuses an Agent change that violates the rule, and suspends an Agent that
	// violates it after a policy change.
	EnforcementHard Enforcement = "Hard"
	// EnforcementSoft only reports a violation.
	EnforcementSoft Enforcement = "Soft"
)

// AgentPolicySpec constrains the Agents of its namespace. It never grants access.
type AgentPolicySpec struct {
	// AgentSelector picks the Agents the policy covers; empty covers every Agent of the namespace.
	// +optional
	AgentSelector metav1.LabelSelector `json:"agentSelector,omitzero"`

	// Models allowed to the Agents. Several matching policies allow what all of them allow.
	// +optional
	Models *ModelRule `json:"models,omitempty"`

	// Limits are ceilings on each Agent's limits. Several matching policies give the lowest.
	// +optional
	Limits *LimitsRule `json:"limits,omitempty"`

	// Sessions bounds the session settings of the Agents' interfaces.
	// +optional
	Sessions *SessionsRule `json:"sessions,omitempty"`

	// Guardrails are required on every interface of the Agents, always applied: input guardrails before
	// the Agent's own, output guardrails after them, tool-result guardrails before them.
	// +optional
	Guardrails *Guardrails `json:"guardrails,omitempty"`

	// Approvals names tools that must declare an approval, by name or by target.
	// +optional
	Approvals *ApprovalsRule `json:"approvals,omitempty"`

	// Memory caps how long the memories the agents use keep records.
	// +optional
	Memory *MemoryRule `json:"memory,omitempty"`

	// Runtime requires the Agents to run under one of these RuntimeClasses, such as a sandbox.
	// +optional
	Runtime *RuntimeRule `json:"runtime,omitempty"`

	// Evaluations gates the Agents' rollouts on their evaluations.
	// +optional
	Evaluations *EvaluationsRule `json:"evaluations,omitempty"`

	// Egress limits the hosts of the ToolProviders outside the cluster the Agents use. Several matching
	// policies allow only the hosts every one of them allows.
	// +optional
	Egress *EgressRule `json:"egress,omitempty"`
}

// EgressRule is an allowlist of hosts for ToolProviders outside the cluster. The operator checks it
// against each covered Agent's tools; the egress gateway checks a Hard rule again at every call.
// Without a rule, any host an outside ToolProvider names is allowed.
type EgressRule struct {
	// +required
	Enforcement Enforcement `json:"enforcement"`

	// AllowedHosts are host names such as api.example.com, or *.example.com for any name under
	// example.com, each optionally with :port; without a port any port matches.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:items:MaxLength=259
	// +kubebuilder:validation:items:Pattern=`^(\*\.)?[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*(:[0-9]{1,5})?$`
	// +listType=set
	AllowedHosts []string `json:"allowedHosts"`
}

// EvaluationsRule holds back a new configuration of an Agent, its first one included, until every
// AgentEvaluation of it with rerun OnRevision passed on that configuration; the previous configuration
// keeps serving meanwhile. An Agent without such an evaluation never rolls out a new configuration.
type EvaluationsRule struct {
	// Required turns the gate on.
	// +required
	Required bool `json:"required"`
}

// RuntimeRule is an allowlist of RuntimeClasses; an Agent without workload.runtimeClassName violates it.
type RuntimeRule struct {
	// +required
	Enforcement Enforcement `json:"enforcement"`

	// RuntimeClassNames the Agents may run under.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:MaxLength=253
	// +listType=set
	RuntimeClassNames []string `json:"runtimeClassNames"`
}

// MemoryRule caps memory retention and size. The gate keeps no record longer than maxRetention and no
// memory fuller than maxRecords, whatever the AgentMemory says; an agent using a memory over either
// violates the rule.
// +kubebuilder:validation:XValidation:rule="has(self.maxRetention) || has(self.maxRecords)",message="name maxRetention, maxRecords, or both"
type MemoryRule struct {
	// +required
	Enforcement Enforcement `json:"enforcement"`

	// MaxRetention is the longest retention.ttl a used memory may have.
	// +optional
	MaxRetention *metav1.Duration `json:"maxRetention,omitempty"`

	// MaxRecords is the highest maxRecords a used memory may have; a memory without maxRecords violates
	// it. The gate keeps no memory fuller than this, whatever the AgentMemory says.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxRecords *int32 `json:"maxRecords,omitempty"`
}

// ModelRule is an allowlist of models.
type ModelRule struct {
	// +required
	Enforcement Enforcement `json:"enforcement"`

	// Allowed models: a ModelProvider of the namespace, and optionally one model name of it. Absent
	// allows every model.
	// +optional
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=64
	Allowed []AllowedModel `json:"allowed,omitempty"`

	// ServerTools are the provider-run tools an Agent may list in model.serverTools; absent or empty
	// allows none.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:Pattern=`^[a-z][a-z0-9_]{0,63}$`
	ServerTools []string `json:"serverTools,omitempty"`
}

// AllowedModel is a ModelProvider, or one model of it.
type AllowedModel struct {
	// Provider is a ModelProvider's name.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Provider string `json:"provider"`

	// Name of the model; empty allows every model of the provider.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name,omitempty"`
}

// LimitsRule sets ceilings on each Agent's budget. The gate also caps budgets sent by callers at them.
type LimitsRule struct {
	// +required
	Enforcement Enforcement `json:"enforcement"`

	// Budget ceilings; an Agent value above one is a violation, an unset one becomes the ceiling.
	// +optional
	Budget Budget `json:"budget,omitzero"`

	// MaxArtifactBytes is the ceiling on limits.maxArtifactBytes, the default 100Mi included.
	// +optional
	MaxArtifactBytes *resource.Quantity `json:"maxArtifactBytes,omitempty"`
}

// ApprovalsRule requires `approval` on the Agents' tools it matches: by tool name, or by the peer Agent,
// Service, or ToolProvider the tool calls.
// +kubebuilder:validation:XValidation:rule="[has(self.tools), has(self.agents), has(self.services), has(self.toolProviders)].exists(x, x)",message="name at least one tool, agent, service, or toolProvider"
type ApprovalsRule struct {
	// +required
	Enforcement Enforcement `json:"enforcement"`

	// +optional
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	Tools []string `json:"tools,omitempty"`
	// +optional
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	Agents []string `json:"agents,omitempty"`
	// +optional
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	Services []string `json:"services,omitempty"`
	// +optional
	// +listType=set
	// +kubebuilder:validation:MinItems=1
	ToolProviders []string `json:"toolProviders,omitempty"`
}

// SessionsRule bounds the session settings of an Agent's interfaces.
type SessionsRule struct {
	// +required
	Enforcement Enforcement `json:"enforcement"`

	// MaxTTL is the longest session ttl an interface may set.
	// +required
	MaxTTL metav1.Duration `json:"maxTtl"`
}

// AgentPolicyStatus reports the Agents the policy covers.
type AgentPolicyStatus struct {
	// ObservedGeneration is the generation the status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// MatchedAgents is how many Agents the policy covers.
	// +optional
	MatchedAgents int32 `json:"matchedAgents"`

	// Violations of this policy by the Agents it covers.
	// +optional
	// +listType=atomic
	Violations []PolicyViolation `json:"violations,omitempty"`
}

// PolicyViolation is one rule an Agent violates.
type PolicyViolation struct {
	// Agent that violates the rule.
	Agent string `json:"agent"`
	// Rule is the violated rule's field of the policy spec, such as models, limits, or egress.
	Rule string `json:"rule"`
	// Field of the Agent, such as spec.model.
	Field string `json:"field"`
	// Enforcement of the rule.
	Enforcement Enforcement `json:"enforcement"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Agents",type=integer,JSONPath=`.status.matchedAgents`
// +kubebuilder:printcolumn:name="Violations",type=string,JSONPath=`.status.violations[*].agent`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// AgentPolicy governs the Agents of its namespace: allowed models, limit ceilings, session bounds,
// and required guardrails. The operator evaluates it; the gate enforces it.
type AgentPolicy struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec AgentPolicySpec `json:"spec"`

	// +optional
	Status AgentPolicyStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AgentPolicyList contains a list of AgentPolicy.
type AgentPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []AgentPolicy `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &AgentPolicy{}, &AgentPolicyList{})
		return nil
	})
}
