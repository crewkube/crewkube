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
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// AgentSpec declares one agent. Defaults are applied in the operator's effective
// configuration, never written back into the spec, so GitOps tools see no drift.
// +kubebuilder:validation:XValidation:rule="!has(self.interfaces) || !has(self.callers)",message="callers is the shorthand for the default interface; with interfaces, set allowedCallers on each interface"
// +kubebuilder:validation:XValidation:rule="has(self.model) || has(self.profile)",message="an agent needs a model, or a profile that sets one"
// +kubebuilder:validation:XValidation:rule="!has(self.workload) || !has(self.workload.mode) || self.workload.mode != 'Job' || !has(self.interfaces) || self.interfaces.all(i, !has(i.session))",message="a Job agent answers asynchronous runs only: an interface with a session needs mode Deployment or OnDemand"
type AgentSpec struct {
	// Instructions is the system prompt handed to the runner.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=65536
	Instructions string `json:"instructions"`

	// Profile names an AgentProfile of the agent's namespace whose model, runner, limits, and workload are
	// the agent's defaults; the agent's own values win, field by field.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Profile string `json:"profile,omitempty"`

	// Model names a ModelProvider of the agent's namespace and the model to use. Optional with a profile
	// that sets one.
	// +optional
	Model ModelRef `json:"model,omitzero"`

	// Runner sets a custom runner image. Default: the built-in runner nano.
	// +optional
	Runner *Runner `json:"runner,omitempty"`

	// Skills the agent may load, by Skill name in the agent's namespace.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=32
	Skills []SkillRef `json:"skills,omitempty"`

	// Interfaces are the agent's inbound operations. Without interfaces, the agent has the
	// default interface ask/v1: input {prompt: string}, output {text: string}.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +listMapKey=version
	// +kubebuilder:validation:MaxItems=32
	Interfaces []Interface `json:"interfaces,omitempty"`

	// Callers are the allowed callers of the default interface. Refused together with interfaces.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	Callers []Caller `json:"callers,omitempty"`

	// Tools are the outbound operations the agent's model may call, each bound to one target.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=64
	Tools []Tool `json:"tools,omitempty"`

	// ToolSearch, for an agent that declares more tools than its threshold, shows the model only the
	// pinned tools and two tools the gate serves: tools_search finds declared tools by their names and
	// descriptions, tools_call calls one. Nothing undeclared becomes reachable.
	// +optional
	ToolSearch *ToolSearch `json:"toolSearch,omitempty"`

	// Memory names the AgentMemories of the namespace the agent uses. The gate serves each as the tools
	// <name>_search, and with readWrite also <name>_save and <name>_forget. The effective mode is the
	// lower of this one and the memory's access for the agent.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=8
	Memory []MemoryRef `json:"memory,omitempty"`

	// Knowledge names the AgentKnowledges of the namespace the agent searches. The gate serves each as
	// the tool <name>_search; agents never write knowledge.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=8
	Knowledge []KnowledgeRef `json:"knowledge,omitempty"`

	// Limits are the agent's own limits. Default: 60 s per call, 4 calls at once per replica.
	// +optional
	Limits *Limits `json:"limits,omitempty"`

	// Workload sets replicas and compute resources.
	// +optional
	Workload *Workload `json:"workload,omitempty"`

	// ApplicationRef makes the Agent a member of an Application in its namespace. Optional and
	// mutable; the Application only reports, it never changes the Agent.
	// +optional
	ApplicationRef *ApplicationRef `json:"applicationRef,omitempty"`
}

// ApplicationRef names an Application of the same namespace.
type ApplicationRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
}

// ModelRef names the agent's model.
type ModelRef struct {
	// Provider is the name of a ModelProvider in the agent's namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Provider string `json:"provider"`

	// Name is the model's name at the provider, for example qwen3:0.6b or gpt-5.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Name string `json:"name"`

	// ServerTools are the tools the provider runs itself that the agent's model requests may carry,
	// such as web_search or code_execution: the tool type without its version date, mcp for an MCP
	// connector in the request. The gate refuses every other one with ServerToolNotAllowed. They
	// reach the internet for the agent, past the egress boundary and the gate's tool checks.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:items:Pattern=`^[a-z][a-z0-9_]{0,63}$`
	ServerTools []string `json:"serverTools,omitempty"`
}

// SkillRef names a Skill the agent may load.
type SkillRef struct {
	// Name of a Skill in the agent's namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	Name string `json:"name"`

	// IgnoreScripts loads only the instructions and files of a skill with scripts, for runners
	// that cannot execute code, such as the built-in runner.
	// +optional
	IgnoreScripts bool `json:"ignoreScripts,omitempty"`
}

// Runner is a custom runner: an image that implements the runtime contract.
type Runner struct {
	// Image of the runner, in place of the built-in runner nano.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=512
	Image string `json:"image"`
}

// Interface is one version of an inbound operation.
// +kubebuilder:validation:XValidation:rule="has(self.contract) != has(self.inputSchema)",message="an interface has exactly one of contract or inputSchema"
// +kubebuilder:validation:XValidation:rule="has(self.contract) || has(self.outputSchema) != has(self.decision)",message="an interface has exactly one of outputSchema or decision"
// +kubebuilder:validation:XValidation:rule="!has(self.contract) || !(has(self.outputSchema) || has(self.decision) || has(self.description))",message="with contract, the description and schemas come from the InterfaceContract"
type Interface struct {
	// Name of the interface, part of its route /v1/interfaces/{name}/{version}.
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9-]{0,62}$`
	Name string `json:"name"`

	// Version of the interface, such as v1.
	// +kubebuilder:validation:Pattern=`^v[0-9]{1,4}$`
	Version string `json:"version"`

	// Description says what the interface does; discovery and OpenAPI show it.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Description string `json:"description,omitempty"`

	// Instructions are added to the agent's instructions for this interface.
	// +optional
	// +kubebuilder:validation:MaxLength=16384
	Instructions string `json:"instructions,omitempty"`

	// Contract names an InterfaceContract of the namespace; its version named like this interface's
	// gives the description and schemas. Not with inputSchema, outputSchema, decision, or description.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Contract string `json:"contract,omitempty"`

	// InputSchema is the JSON Schema 2020-12 of the request body. Required without contract.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	InputSchema apiextensionsv1.JSON `json:"inputSchema,omitzero"`

	// OutputSchema is the JSON Schema 2020-12 of the response body. Not with decision.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	OutputSchema *apiextensionsv1.JSON `json:"outputSchema,omitempty"`

	// Decision makes the interface answer with one option from a fixed set; the operator
	// generates the output schema. Not with outputSchema.
	// +optional
	Decision *Decision `json:"decision,omitempty"`

	// Guardrails check the input before the runner sees it and the output before the caller does.
	// The gate enforces them, for every runner.
	// +optional
	Guardrails *Guardrails `json:"guardrails,omitempty"`

	// AllowedCallers may call this interface. Without callers, nobody can.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	AllowedCallers []Caller `json:"allowedCallers,omitempty"`

	// RequireUserContext rejects calls without a user context (Crewkube-User) with UserContextRequired.
	// +optional
	RequireUserContext bool `json:"requireUserContext,omitempty"`

	// RequireVerifiedUser rejects calls without a user token (Crewkube-User-Token) that the gate verified
	// against an issuer the cluster trusts, with UserContextRequired.
	// +optional
	RequireVerifiedUser bool `json:"requireVerifiedUser,omitempty"`

	// Session makes the interface conversational: the gate keeps each session's turns in the namespace's
	// StateStore serving sessions and gives the runner the earlier turns with every new one.
	// +optional
	Session *Session `json:"session,omitempty"`
}

// SessionOwner decides whose a session is.
// +kubebuilder:validation:Enum=user;caller
type SessionOwner string

// Session owners.
const (
	// SessionOwnerUser is the user context's issuer and username, or without one the caller.
	SessionOwnerUser SessionOwner = "user"
	// SessionOwnerCaller is always the caller, for group conversations through a trusted front end.
	SessionOwnerCaller SessionOwner = "caller"
)

// Session configures the sessions of one interface version.
type Session struct {
	// TTL is how long a session lives after its last turn. Default 24h.
	// +optional
	TTL *metav1.Duration `json:"ttl,omitempty"`

	// MaxTurns is how many turns the history keeps; older ones drop out. Default 50.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1000
	MaxTurns *int32 `json:"maxTurns,omitempty"`

	// MaxHistoryTokens bounds the history sent with a turn, estimated at four bytes a token; the oldest
	// turns are left out first. Default: no bound beyond maxTurns.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxHistoryTokens *int32 `json:"maxHistoryTokens,omitempty"`

	// Owner is user (default) or caller.
	// +optional
	Owner SessionOwner `json:"owner,omitempty"`

	// StateSchema is the JSON Schema of state the agent carries from turn to turn, at most 8 KiB; the
	// caller never sees it in responses.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	StateSchema *apiextensionsv1.JSON `json:"stateSchema,omitempty"`
}

// Decision is the output of a decision interface: one of its options.
// +kubebuilder:validation:XValidation:rule="has(self.minConfidence) == has(self.whenUnsure)",message="minConfidence and whenUnsure go together"
// +kubebuilder:validation:XValidation:rule="!has(self.whenUnsure) || self.whenUnsure in self.options",message="whenUnsure must be one of the options"
type Decision struct {
	// Options maps each option's name to its description. Adding or renaming an option needs a new version.
	// +kubebuilder:validation:MinProperties=2
	// +kubebuilder:validation:MaxProperties=50
	Options map[string]string `json:"options"`

	// Reason adds a short reason to the output.
	// +optional
	Reason bool `json:"reason,omitempty"`

	// Examples of inputs and their decisions, given to the model.
	// +optional
	// +kubebuilder:validation:MaxItems=20
	Examples []DecisionExample `json:"examples,omitempty"`

	// MinConfidence is the lowest confidence (the probability of the chosen option, from the model's
	// token probabilities) a decision may have; below it, or without a confidence, the decision is
	// whenUnsure with unsure true. Needs a provider with token probabilities (ConfidenceUnsupported).
	// +optional
	// +kubebuilder:validation:ExclusiveMinimum=true
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1
	MinConfidence *float64 `json:"minConfidence,omitempty"`

	// WhenUnsure is the option an unsure decision gets. Required with minConfidence.
	// +optional
	WhenUnsure string `json:"whenUnsure,omitempty"`
}

// DecisionExample is one input and the option it should get.
type DecisionExample struct {
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Input apiextensionsv1.JSON `json:"input"`

	// +kubebuilder:validation:MinLength=1
	Decision string `json:"decision"`
}

// Guardrails of one interface, run in order at each point.
type Guardrails struct {
	// Input guardrails run after input schema validation; a block answers GuardrailViolation (422).
	// +optional
	// +kubebuilder:validation:MaxItems=16
	Input []Guardrail `json:"input,omitempty"`
	// Output guardrails run after output schema validation; a block answers OutputBlocked (502).
	// +optional
	// +kubebuilder:validation:MaxItems=16
	Output []Guardrail `json:"output,omitempty"`
	// ToolResults guardrails run on every tool and peer result before the runner sees it, where prompt
	// injection enters; a block answers the runner with a GuardrailViolation tool error.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	ToolResults []Guardrail `json:"toolResults,omitempty"`
}

// Guardrail is one check: a built-in check, a CEL rule, or a guard agent.
// +kubebuilder:validation:XValidation:rule="[has(self.check), has(self.cel), has(self.agent)].exists_one(x, x)",message="a guardrail is exactly one of check, cel, or agent"
// +kubebuilder:validation:XValidation:rule="has(self.agent) || (!has(self.interface) && !has(self.version))",message="interface and version are for a guard agent"
// +kubebuilder:validation:XValidation:rule="!has(self.action) || self.action != 'redact' || (has(self.check) && self.check != 'size')",message="redact works only with the secrets, pii, and denylist checks"
// +kubebuilder:validation:XValidation:rule="!has(self.types) || (has(self.check) && self.check == 'pii')",message="types is for the pii check"
// +kubebuilder:validation:XValidation:rule="(!has(self.maxBytes) && !has(self.maxLength)) || (has(self.check) && self.check == 'size')",message="maxBytes and maxLength are for the size check"
// +kubebuilder:validation:XValidation:rule="!has(self.check) || self.check != 'size' || has(self.maxBytes) || has(self.maxLength)",message="the size check needs maxBytes or maxLength"
// +kubebuilder:validation:XValidation:rule="(!has(self.words) && !has(self.patterns)) || (has(self.check) && self.check == 'denylist')",message="words and patterns are for the denylist check"
// +kubebuilder:validation:XValidation:rule="!has(self.check) || self.check != 'denylist' || has(self.words) || has(self.patterns)",message="the denylist check needs words or patterns"
type Guardrail struct {
	// Check is a built-in check of every string in the JSON: secrets (private keys, cloud, Git host,
	// and model provider tokens, JWTs), pii (see types), size, or denylist.
	// +optional
	// +kubebuilder:validation:Enum=secrets;pii;size;denylist
	Check string `json:"check,omitempty"`

	// CEL is a rule on the JSON value, named self, that must be true, such as "self.refund.amount <= 500".
	// A rule that cannot be evaluated, for example on a missing field, fails.
	// +optional
	// +kubebuilder:validation:MaxLength=2048
	CEL string `json:"cel,omitempty"`

	// Agent is a guard: an Agent of the namespace whose interface answers {"allow": bool, "reason": string}
	// for the JSON value it gets as input. It must allow this agent as a caller. A guard that does not
	// answer counts as a block. Its calls are not charged to the run's budget.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Agent string `json:"agent,omitempty"`

	// Interface of the guard agent. Default: check.
	// +optional
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9-]{0,62}$`
	Interface string `json:"interface,omitempty"`

	// Version of the guard agent's interface. Default: v1.
	// +optional
	// +kubebuilder:validation:Pattern=`^v[0-9]{1,4}$`
	Version string `json:"version,omitempty"`

	// Action on a match: block (default), redact (replace each match with [REDACTED:<type>]; built-in
	// checks but size), or flag (only record it).
	// +optional
	// +kubebuilder:validation:Enum=block;redact;flag
	Action string `json:"action,omitempty"`

	// Types limits the pii check: email, phone, iban, card, ip. Default: all.
	// +optional
	// +listType=set
	// +kubebuilder:validation:items:Enum=email;phone;iban;card;ip
	Types []string `json:"types,omitempty"`

	// MaxBytes bounds the whole JSON value (size check).
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxBytes *int32 `json:"maxBytes,omitempty"`

	// MaxLength bounds every string, in characters (size check).
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxLength *int32 `json:"maxLength,omitempty"`

	// Words the denylist check matches as whole words, ignoring case.
	// +optional
	// +kubebuilder:validation:MaxItems=256
	// +listType=set
	Words []string `json:"words,omitempty"`

	// Patterns the denylist check matches, as RE2 regular expressions.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	// +listType=set
	Patterns []string `json:"patterns,omitempty"`
}

// Caller is one identity allowed to call: a ServiceAccount, another Agent, Agents by label, an
// AgentTrigger, or a Flow, of the same namespace, or users outside the cluster with a token of an issuer.
// +kubebuilder:validation:XValidation:rule="[has(self.serviceAccount), has(self.agent), has(self.trigger), has(self.agentSelector), has(self.flow), has(self.issuer)].exists_one(x, x)",message="a caller names exactly one of serviceAccount, agent, agentSelector, trigger, flow, or issuer"
// +kubebuilder:validation:XValidation:rule="!has(self.issuer) || !has(self.assertsUser) || !self.assertsUser",message="an issuer's token is the user itself: it asserts no other"
// +kubebuilder:validation:XValidation:rule="!has(self.trigger) || !has(self.assertsUser) || !self.assertsUser",message="a trigger sends no user context"
// +kubebuilder:validation:XValidation:rule="!has(self.agentSelector) || !has(self.assertsUser) || !self.assertsUser",message="agents chosen by label cannot assert a user context"
type Caller struct {
	// ServiceAccount of the agent's namespace.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	ServiceAccount string `json:"serviceAccount,omitempty"`

	// Agent of the agent's namespace; it calls with its own ServiceAccount.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Agent string `json:"agent,omitempty"`

	// Trigger is an AgentTrigger of the agent's namespace; it calls with its own ServiceAccount.
	// +optional
	// +kubebuilder:validation:MaxLength=52
	Trigger string `json:"trigger,omitempty"`

	// Flow of the agent's namespace; its steps call with the Flow's ServiceAccount, flow-<name>.
	// +optional
	// +kubebuilder:validation:MaxLength=58
	Flow string `json:"flow,omitempty"`

	// AgentSelector allows every Agent of the namespace with these labels; empty allows every Agent.
	// One guard agent can so serve all the Agents a policy covers.
	// +optional
	AgentSelector *metav1.LabelSelector `json:"agentSelector,omitempty"`

	// Issuer admits callers outside the cluster with an OAuth bearer token of an issuer the cluster
	// trusts (Helm value userIssuers, by name), issued for the audience crewkube.com/<namespace>/<agent>.
	// The token's user is the caller and a verified user context.
	// +optional
	Issuer *IssuerCaller `json:"issuer,omitempty"`

	// AssertsUser trusts the caller to send a user context; from any other caller, a call with one is refused.
	// +optional
	AssertsUser bool `json:"assertsUser,omitempty"`
}

// IssuerCaller admits the users of a trusted issuer, or only those in some of its groups.
type IssuerCaller struct {
	// Name of the issuer in the Helm value userIssuers.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`
	Name string `json:"name"`

	// Groups admits only users in one of these groups (the issuer's groupsClaim). Default: every user.
	// +optional
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:MaxLength=256
	// +listType=set
	Groups []string `json:"groups,omitempty"`
}

// MemoryRef is one AgentMemory an agent uses.
type MemoryRef struct {
	// Name of an AgentMemory in the agent's namespace; its tools are named after it.
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9]{0,30}$`
	Name string `json:"name"`

	// Mode is read (default) or readWrite.
	// +optional
	// +kubebuilder:default=read
	Mode MemoryMode `json:"mode,omitempty"`
}

// KnowledgeRef is one AgentKnowledge an agent searches.
type KnowledgeRef struct {
	// Name of an AgentKnowledge in the agent's namespace; its search tool is named after it, and no
	// memory of the agent may have the same name.
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9]{0,30}$`
	Name string `json:"name"`
}

// ToolSearch lets the model find tools instead of seeing them all.
type ToolSearch struct {
	// Threshold is the number of declared tools up to which the model sees them all.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=64
	Threshold int32 `json:"threshold"`

	// Pinned names declared tools the model always sees, such as the most frequent ones.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=16
	Pinned []string `json:"pinned,omitempty"`
}

// Tool is one outbound operation of the agent. The gate validates its arguments, calls the target with
// the agent's identity, and counts the call; the model sees only the name, description, and input schema.
// +kubebuilder:validation:XValidation:rule="!(self.name in ['load_skill', 'tools_search', 'tools_call'])",message="load_skill, tools_search, and tools_call are reserved tool names"
// +kubebuilder:validation:XValidation:rule="!has(self.budgetShare) || has(self.target.agent)",message="budgetShare applies only to agent targets"
type Tool struct {
	// Name the model calls the tool by.
	// +kubebuilder:validation:Pattern=`^[a-zA-Z][a-zA-Z0-9_-]{0,63}$`
	Name string `json:"name"`

	// Description tells the model what the tool does and when to use it.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	Description string `json:"description"`

	// Target is what the gate calls.
	Target ToolTarget `json:"target"`

	// BudgetShare is the percent of the remaining budget a call to this peer agent gets. Without it, each
	// call gets an equal share of what remains among the calls in flight and the caller.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	BudgetShare *int32 `json:"budgetShare,omitempty"`

	// Approval holds each call of the tool until an approver approves it (async runs only).
	// +optional
	Approval *ToolApproval `json:"approval,omitempty"`
}

// ToolApproval names who may approve a tool's calls and how long a call waits.
type ToolApproval struct {
	// Approvers may approve or reject a waiting call, in the form of allowedCallers. They see the call's
	// arguments, which are user data.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	Approvers []Caller `json:"approvers"`

	// Timeout is how long a call waits; a call not answered by then is rejected. Default and maximum:
	// the run's remaining deadline.
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`
}

// ToolTarget is exactly one of a peer Agent's interface, an HTTP operation of a Service, or one tool of a ToolProvider.
// +kubebuilder:validation:XValidation:rule="[has(self.agent), has(self.service), has(self.toolProvider)].exists_one(x, x)",message="a tool target names exactly one of agent, service, or toolProvider"
type ToolTarget struct {
	// Agent is an interface of another Agent of the namespace. Its input schema is the tool's.
	// The peer must list this agent in the interface's allowedCallers.
	// +optional
	Agent *AgentTarget `json:"agent,omitempty"`

	// Service is one HTTP operation of a Service of the namespace; the arguments are its JSON body.
	// +optional
	Service *ServiceTarget `json:"service,omitempty"`

	// ToolProvider is one tool of a ToolProvider of the namespace. The model sees the description from
	// this Agent, never the server's.
	// +optional
	ToolProvider *ToolProviderTarget `json:"toolProvider,omitempty"`
}

// ToolProviderTarget picks one tool of a ToolProvider.
type ToolProviderTarget struct {
	// Name of the ToolProvider.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// Tool is the server's tool name.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	Tool string `json:"tool"`

	// InputSchema pins the tool's input schema: the gate refuses calls while the server's differs.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	InputSchema *apiextensionsv1.JSON `json:"inputSchema,omitempty"`

	// OutputSchema is what the tool's results must match.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	OutputSchema *apiextensionsv1.JSON `json:"outputSchema,omitempty"`
}

// AgentTarget names one version of a peer Agent's interface.
type AgentTarget struct {
	// Name of the Agent.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// Interface of the Agent. Default ask, the default interface.
	// +optional
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9-]{0,62}$`
	Interface string `json:"interface,omitempty"`

	// Version of the interface. Default v1.
	// +optional
	// +kubebuilder:validation:Pattern=`^v[0-9]{1,4}$`
	Version string `json:"version,omitempty"`
}

// ServiceTarget is one HTTP operation of a Service: the gate sends the tool's arguments as the JSON
// body and returns the JSON response to the model.
// +kubebuilder:validation:XValidation:rule="has(self.contract) != has(self.inputSchema)",message="a service target has exactly one of contract or inputSchema"
// +kubebuilder:validation:XValidation:rule="!has(self.contract) || !has(self.outputSchema)",message="with contract, the schemas come from the InterfaceContract"
type ServiceTarget struct {
	// ServiceRef names the Service and its port.
	ServiceRef ServiceRef `json:"serviceRef"`

	// Method of the operation. Default POST. With GET the arguments are the query string, one parameter per
	// property (strings, numbers, booleans, or arrays of those), and there is no body.
	// +optional
	// +kubebuilder:validation:Enum=GET;POST;PUT;PATCH
	Method string `json:"method,omitempty"`

	// Path of the operation, such as /orders/lookup.
	// +kubebuilder:validation:Pattern=`^/[A-Za-z0-9._~!$&'()*+,;=:@/%-]*$`
	// +kubebuilder:validation:MaxLength=1024
	Path string `json:"path"`

	// Contract names an InterfaceContract version the operation implements; it gives the input and output
	// schemas. Not with inputSchema or outputSchema.
	// +optional
	Contract *ContractRef `json:"contract,omitempty"`

	// InputSchema is the JSON Schema 2020-12 of the tool's arguments, the request body. Required without contract.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	InputSchema apiextensionsv1.JSON `json:"inputSchema,omitzero"`

	// OutputSchema is the JSON Schema 2020-12 the response must match; a response that does not is a failed call.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	OutputSchema *apiextensionsv1.JSON `json:"outputSchema,omitempty"`
}

// ContractRef names one version of an InterfaceContract of the agent's namespace.
type ContractRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// +kubebuilder:validation:Pattern=`^v[0-9]{1,4}$`
	Version string `json:"version"`
}

// ServiceRef names a Service of the agent's namespace and one of its ports.
type ServiceRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`

	// Port is the Service port's number or name.
	Port intstr.IntOrString `json:"port"`
}

// Limits are the agent's own limits, enforced by the gate.
type Limits struct {
	// Concurrency is the number of calls one replica serves at once. Default 4.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=1024
	Concurrency *int32 `json:"concurrency,omitempty"`

	// Budget bounds one call.
	// +optional
	Budget *Budget `json:"budget,omitempty"`

	// MaxArtifactBytes bounds one artifact the runner writes. Default 100Mi.
	// +optional
	MaxArtifactBytes *resource.Quantity `json:"maxArtifactBytes,omitempty"`
}

// Budget bounds one call and the whole call tree below it: a caller's remaining budget lowers it, and
// each peer call gets its share.
type Budget struct {
	// MaxDuration is the call's deadline. Default 60s.
	// +optional
	MaxDuration *metav1.Duration `json:"maxDuration,omitempty"`

	// MaxDelegationDepth is how many levels of peer agent calls may follow below this agent; 0 allows none.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=32
	MaxDelegationDepth *int32 `json:"maxDelegationDepth,omitempty"`

	// MaxAgentInvocations is the most peer agent calls the whole call tree below this agent may make.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxAgentInvocations *int32 `json:"maxAgentInvocations,omitempty"`

	// MaxModelCalls is the most model calls one call may make.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxModelCalls *int32 `json:"maxModelCalls,omitempty"`

	// MaxTokens is the most tokens one call may use.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxTokens *int64 `json:"maxTokens,omitempty"`

	// MaxToolCalls is the most tool calls one call may make; the gate counts them.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxToolCalls *int32 `json:"maxToolCalls,omitempty"`

	// MaxCost is the most one call may cost across its call tree, in the cluster's currency, such as
	// "0.50". The gate estimates each model answer's cost from the prices on the ModelProvider, or takes
	// the cost a model gateway reports.
	// +optional
	// +kubebuilder:validation:Pattern=`^[0-9]{1,12}(\.[0-9]{1,6})?$`
	MaxCost string `json:"maxCost,omitempty"`
}

// WorkloadMode says how the agent's Pods run.
// +kubebuilder:validation:Enum=Deployment;OnDemand;Job
type WorkloadMode string

const (
	// ModeDeployment keeps the agent's replicas running.
	ModeDeployment WorkloadMode = "Deployment"
	// ModeOnDemand scales the agent to zero with KEDA and starts it on a call or a queued run.
	ModeOnDemand WorkloadMode = "OnDemand"
	// ModeJob runs each asynchronous run in a Job of its own; synchronous calls are refused.
	ModeJob WorkloadMode = "Job"
)

// Workload sets the mode, replicas, and compute resources.
// +kubebuilder:validation:XValidation:rule="!has(self.mode) || self.mode != 'OnDemand' || !has(self.replicas)",message="an OnDemand agent's replicas are set by KEDA; use onDemand.maxReplicas"
// +kubebuilder:validation:XValidation:rule="!has(self.onDemand) || (has(self.mode) && self.mode == 'OnDemand')",message="onDemand is for mode OnDemand"
type Workload struct {
	// Mode is Deployment (default); OnDemand: scaled to zero by KEDA and its HTTP add-on, which hold
	// a call while the first Pod starts, and queued asynchronous runs start it too (needs KEDA installed);
	// or Job: each asynchronous run gets a Job of its own with the gate and the runner, at most
	// limits.concurrency at a time, deleted an hour after it ended; gates without a runner (replicas)
	// accept the runs and answer synchronous calls 405 SyncNotSupported.
	// +optional
	Mode WorkloadMode `json:"mode,omitempty"`

	// OnDemand settings, for mode OnDemand.
	// +optional
	OnDemand *OnDemand `json:"onDemand,omitempty"`

	// Replicas of the agent. Unset, the agent starts with one replica and the operator leaves the count
	// to a HorizontalPodAutoscaler (or kubectl scale) on its Deployment. In mode Job, the replicas that
	// accept runs.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	Replicas *int32 `json:"replicas,omitempty"`

	// Resources of the gate and the runner containers.
	// +optional
	Resources *WorkloadResources `json:"resources,omitempty"`

	// RuntimeClassName runs the agent's Pods, and in mode Job its runs' Pods, under this RuntimeClass,
	// such as a gVisor or Kata Containers sandbox the cluster provides. CrewKube installs none; an Agent
	// naming a RuntimeClass that does not exist is not rolled out (RuntimeClassNotFound).
	// +optional
	// +kubebuilder:validation:MaxLength=253
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`
	RuntimeClassName string `json:"runtimeClassName,omitempty"`
}

// OnDemand bounds an OnDemand agent's scaling.
type OnDemand struct {
	// MaxReplicas KEDA may start. Default 10.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	MaxReplicas *int32 `json:"maxReplicas,omitempty"`

	// IdleTimeout after the last call or run before the agent scales to zero. Default 5m.
	// +optional
	IdleTimeout *metav1.Duration `json:"idleTimeout,omitempty"`
}

// WorkloadResources are the compute resources of the two containers.
type WorkloadResources struct {
	// +optional
	Gate *corev1.ResourceRequirements `json:"gate,omitempty"`
	// +optional
	Runner *corev1.ResourceRequirements `json:"runner,omitempty"`
}

// AgentStatus is the observed state of an Agent.
type AgentStatus struct {
	// ObservedGeneration is the generation the status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Endpoint is the agent's in-cluster address.
	// +optional
	Endpoint string `json:"endpoint,omitempty"`

	// ConfigDigest identifies the effective configuration the agent runs.
	// +optional
	ConfigDigest string `json:"configDigest,omitempty"`

	// PendingDigest identifies a new configuration an AgentPolicy holds back until its evaluations
	// passed on it; the agent keeps running ConfigDigest meanwhile.
	// +optional
	PendingDigest string `json:"pendingDigest,omitempty"`

	// Revision is the number of the agent revision (a ControllerRevision named <agent>-<configDigest>) the agent runs.
	// +optional
	Revision int64 `json:"revision,omitempty"`

	// Images are the image digests the running Pods of the current revision report, per container,
	// so a tag that moved is visible.
	// +optional
	Images []ContainerImage `json:"images,omitempty"`

	// Policies are the AgentPolicies that cover the Agent.
	// +optional
	// +listType=set
	Policies []string `json:"policies,omitempty"`

	// EffectiveBudget is the Agent's budget with the policies' ceilings applied.
	// +optional
	EffectiveBudget *Budget `json:"effectiveBudget,omitempty"`

	// Evaluations are the AgentEvaluations of the Agent and the result of each one's last run.
	// +optional
	// +listType=map
	// +listMapKey=name
	Evaluations []AgentEvaluationResult `json:"evaluations,omitempty"`

	// Conditions: ResolvedRefs, WorkloadReady, Ready, Degraded, and PolicyCompliant when a policy covers the Agent.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// AgentEvaluationResult is one AgentEvaluation's last run.
type AgentEvaluationResult struct {
	Name string `json:"name"`
	// Revision the run evaluated.
	// +optional
	Revision int64 `json:"revision,omitempty"`
	// Phase of the run.
	// +optional
	Phase EvaluationPhase `json:"phase,omitempty"`
}

// ContainerImage is the image a container of the agent's Pods runs, by digest.
type ContainerImage struct {
	// Container is the container's name.
	Container string `json:"container"`
	// ImageID is the image with its digest, as the Pod status reports it.
	ImageID string `json:"imageID"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Revision",type=integer,JSONPath=`.status.revision`
// +kubebuilder:printcolumn:name="Endpoint",type=string,JSONPath=`.status.endpoint`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Agent is one task-focused AI agent, deployed as its own workload.
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 58 && self.metadata.name.matches('^[a-z]([-a-z0-9]*[a-z0-9])?$')",message="an Agent name is a DNS label of at most 58 characters that starts with a letter: its Services are named <name> and <name>-pods"
type Agent struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec AgentSpec `json:"spec"`

	// +optional
	Status AgentStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AgentList contains a list of Agent.
type AgentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Agent `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Agent{}, &AgentList{})
		return nil
	})
}
