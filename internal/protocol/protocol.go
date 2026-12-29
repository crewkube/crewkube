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

// Package protocol holds what the gate and a runner exchange: the runner
// protocol's payloads and the problem details both of them return.
package protocol

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Error codes with fixed HTTP statuses (0001 §3).
const (
	InvalidInput = "InvalidInput"
	// UserContextRequired: the interface needs a user context and the call had none.
	UserContextRequired = "UserContextRequired"
	Unauthenticated     = "Unauthenticated"
	Forbidden           = "Forbidden"
	NotFound            = "NotFound"
	PayloadTooLarge     = "PayloadTooLarge"
	RateLimited         = "RateLimited"
	Internal            = "Internal"
	BudgetExceeded      = "BudgetExceeded"
	CallCycle           = "CallCycle"
	InvalidOutput       = "InvalidOutput"
	Overloaded          = "Overloaded"
	ToolFailed          = "ToolFailed"
	ModelUnavailable    = "ModelUnavailable"
	DeadlineExceeded    = "DeadlineExceeded"
	// GuardrailViolation (422): an input guardrail blocked the call.
	GuardrailViolation = "GuardrailViolation"
	// OutputBlocked (502): an output guardrail blocked the result.
	OutputBlocked = "OutputBlocked"
	// PolicyViolation (503, not retryable): the agent is suspended because it violates a Hard AgentPolicy rule.
	PolicyViolation = "PolicyViolation"
	// SyncNotSupported (405): a Job agent answers asynchronous runs only (0001 §9).
	SyncNotSupported = "SyncNotSupported"
	// ServerToolNotAllowed (400): a model request carries a tool the provider runs itself, which the
	// Agent does not list in model.serverTools (0002 §4.2, from 0.5).
	ServerToolNotAllowed = "ServerToolNotAllowed"
)

// ContractVersion is the runtime contract version (0002) this code implements.
const ContractVersion = "1.0"

// ownMinor is ContractVersion's minor version.
var ownMinor, _ = minorOf(ContractVersion)

// minorOf returns the minor version of v when v is a version of ContractVersion's major version.
func minorOf(v string) (int, bool) {
	major, minor, ok := strings.Cut(v, ".")
	ownMajor, _, _ := strings.Cut(ContractVersion, ".")
	m, err := strconv.Atoi(minor)
	return m, ok && err == nil && major == ownMajor
}

// CompatibleConfig reports whether a runner of ContractVersion accepts a configuration of version v:
// the same major version and its own or the next minor version (0002 §2).
func CompatibleConfig(v string) bool {
	m, ok := minorOf(v)
	return ok && (m == ownMinor || m == ownMinor+1)
}

// RunsRunner reports whether a gate of ContractVersion runs a runner of contract v: the same major
// version and its own or the previous minor version (0002 §6).
func RunsRunner(v string) bool {
	m, ok := minorOf(v)
	return ok && (m == ownMinor || m == ownMinor-1)
}

// Model protocols a runner can speak to the gate (0002 §5).
const (
	OpenAIChat        = "openai-chat"
	AnthropicMessages = "anthropic-messages"
	// OpenAIResponses is the OpenAI Responses API, which a runner may speak instead of openai-chat to
	// the same OpenAI-compatible providers: the agent configuration still names openai-chat (0002 §5).
	OpenAIResponses = "openai-responses"
)

// ResponsesRoute is the Responses API's route under an openai-chat provider's passthrough.
const ResponsesRoute = "responses"

// Speaks says whether a runner that declares protocols can talk to a provider of protocol proto.
func Speaks(protocols []string, proto string) bool {
	return slices.Contains(protocols, proto) || proto == OpenAIChat && slices.Contains(protocols, OpenAIResponses)
}

// Runner capabilities (0002 §6).
const (
	// TokenProbabilities: the runner sets decision confidence from token probabilities.
	TokenProbabilities = "tokenProbabilities"
	// History: the runner takes session history and state (0002 §3.1).
	History = "history"
	// Streaming: the runner serves POST /v1/execute/stream (0002 §3.5).
	Streaming = "streaming"
	// NativeTools: the runner has local tools and gets the user context (0002 §3.1).
	NativeTools = "nativeTools"
	// Checkpoints: the runner saves checkpoints and serves POST /v1/executions/resume (0002 §3.6).
	Checkpoints = "checkpoints"
)

// ApprovalRejected is the tool error code of a rejected or timed-out approval (0002 §4.3).
const ApprovalRejected = "ApprovalRejected"

// ApprovalNotPending answers an approval for a call that waits for none of the approver (409).
const ApprovalNotPending = "ApprovalNotPending"

// MemoryAccessDenied is the tool error of a memory the run may not use: a user memory in a run without a
// user context, or a caller memory in a run with one (0001 §6.9). As a problem on /v1/memory it is 403.
const MemoryAccessDenied = "MemoryAccessDenied"

// MemoryFull is the tool error of a save into a memory at its maxRecords: nothing is dropped (0001 §6.9).
const MemoryFull = "MemoryFull"

// KnowledgeFull answers an editor's write of a new key into a knowledge at its maxRecords (409, 0001 §6.10).
const KnowledgeFull = "KnowledgeFull"

// Checkpoint problem codes (0002 §3.6).
const (
	CheckpointsUnavailable = "CheckpointsUnavailable"
	ResumeUnsupported      = "ResumeUnsupported"
)

// Capabilities is the runner's capability descriptor, served at GET /v1/capabilities (0002 §6).
type Capabilities struct {
	Contract       string   `json:"contract"`
	Harness        string   `json:"harness"`
	Version        string   `json:"version"`
	Protocols      []string `json:"protocols"`
	Capabilities   []string `json:"capabilities"`
	MaxConcurrency int      `json:"maxConcurrency"`
}

// Limits is the remaining budget of one execution; zero means no limit from the gate.
type Limits struct {
	ModelCalls int `json:"modelCalls,omitempty"`
	ToolCalls  int `json:"toolCalls,omitempty"`
	Tokens     int `json:"tokens,omitempty"`
}

// Interface names one version of an agent interface.
type Interface struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ExecuteRequest is the body of POST /v1/execute, sent by the gate to the runner.
type ExecuteRequest struct {
	RunID          string          `json:"runId"`
	ExecutionToken string          `json:"executionToken"`
	Interface      Interface       `json:"interface"`
	Input          json.RawMessage `json:"input"`
	Deadline       time.Time       `json:"deadline"`
	Limits         *Limits         `json:"limits,omitempty"`
	// History holds a session's earlier turns, oldest first; only for runners with History (0002 §3.1).
	History []Turn `json:"history,omitempty"`
	// State is the session's state, for an interface with a stateSchema.
	State json.RawMessage `json:"state,omitempty"`
	// UserContext is the call's user, only for runners with NativeTools.
	UserContext *UserContext `json:"userContext,omitempty"`
	// Checkpoint is the last value the runner saved, on POST /v1/executions/resume only (0002 §3.6).
	Checkpoint json.RawMessage `json:"checkpoint,omitempty"`
}

// Turn is one earlier turn of a session: its validated input and output.
type Turn struct {
	Input  json.RawMessage `json:"input"`
	Output json.RawMessage `json:"output"`
}

// UserContext is the end user a call acts for (0001 §7.3).
type UserContext struct {
	Username string `json:"username"`
	Issuer   string `json:"issuer,omitempty"`
}

// ExecuteResponse is the runner's answer to a successful execution.
type ExecuteResponse struct {
	Output json.RawMessage `json:"output"`
	// SkillsLoaded names the skills the runner loaded in this execution; the gate's audit line records them.
	SkillsLoaded []string `json:"skillsLoaded,omitempty"`
	// State is the new session state, for an interface with a stateSchema (0002 §3.2).
	State json.RawMessage `json:"state,omitempty"`
}

// ToolDefinition is one tool the model may see in an execution (0002 §4.3).
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ToolList is the answer of GET /internal/tools.
type ToolList struct {
	Tools []ToolDefinition `json:"tools"`
}

// ToolInvocation is the body of POST /internal/tools/{name}/invoke.
type ToolInvocation struct {
	Arguments json.RawMessage `json:"arguments"`
}

// ToolAnswer is a tool call's 200 answer: the tool's result, or an error the model can act on.
type ToolAnswer struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  *ToolError      `json:"error,omitempty"`
}

// ToolError is a failed tool call the runner passes to the model (0002 §4.3).
type ToolError struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// Problem is an RFC 9457 problem details body with the stable code in Code.
type Problem struct {
	Title  string `json:"title"`
	Status int    `json:"status"`
	Detail string `json:"detail,omitempty"`
	Code   string `json:"code"`
}

// WriteProblem writes a problem details response.
func WriteProblem(w http.ResponseWriter, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Problem{Title: code, Status: status, Detail: detail, Code: code})
}

// WriteJSON writes v as a JSON response with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// AgentConfigPath is where the operator mounts the effective agent configuration into both containers (0002 §2).
const AgentConfigPath = "/etc/crewkube/agent/config.json"

// AgentConfig is the effective agent configuration both containers read (0002 §2).
// Unknown fields are ignored, so the operator can add fields within a contract minor version.
type AgentConfig struct {
	Contract string `json:"contract"`
	// GateURL is the base URL of the gate's internal endpoints, such as the tool route (0002 §4.3).
	GateURL      string            `json:"gateURL,omitempty"`
	Agent        AgentRef          `json:"agent"`
	Instructions string            `json:"instructions"`
	Model        ModelConfig       `json:"model"`
	Interfaces   []InterfaceConfig `json:"interfaces"`
	Skills       []SkillConfig     `json:"skills,omitempty"`
}

// WorkspacePath is the runner's only writable directory, an emptyDir of at most 1 GiB that lives as long
// as its Pod (0002 §1): a Job mode run starts with an empty one.
const WorkspacePath = "/workspace"

// SkillsPath is where the operator mounts the skills, read-only, into the runner container only.
const SkillsPath = "/etc/crewkube/skills"

// SkillConfig is one skill the agent may load: SKILL.md and its files are under Path.
type SkillConfig struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Path        string   `json:"path"`
	Files       []string `json:"files"` // relative to Path, SKILL.md first
	Digest      string   `json:"digest"`
}

// AgentRef names the agent.
type AgentRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// ModelConfig is the agent's model: its ModelProvider, the protocol the runner speaks, and the
// base URL the runner gives its provider SDK (the gate's passthrough).
type ModelConfig struct {
	Provider string `json:"provider"`
	// Type is the ModelProvider's type (anthropic, openai, ...), for telemetry; runners must not branch on it.
	Type     string `json:"type,omitempty"`
	Protocol string `json:"protocol"`
	Name     string `json:"name"`
	BaseURL  string `json:"baseURL"`
	// TokenProbabilities: the provider returns token probabilities, so a runner with that capability
	// asks for them in decisions (0002 §2). Set only for agents with a decision interface.
	TokenProbabilities bool `json:"tokenProbabilities,omitempty"`
	// Settings are the ModelProvider's settings for this model name (0002 §2).
	Settings *ModelSettings `json:"settings,omitempty"`
	// ServerTools are the provider-run tools the Agent allows in its model requests (0002 §4.2, from 0.5).
	ServerTools []string `json:"serverTools,omitempty"`
}

// ModelSettings are sent with every model request; absent fields keep the provider's defaults.
type ModelSettings struct {
	Temperature     *float64 `json:"temperature,omitempty"`
	MaxOutputTokens int      `json:"maxOutputTokens,omitempty"`
}

// Session marks an interface with a session; StateSchema is its optional session state (0002 §2).
type Session struct {
	StateSchema json.RawMessage `json:"stateSchema,omitempty"`
}

// InterfaceConfig is one interface version with its schemas. For a decision interface the
// operator generates OutputSchema from Decision (0001 §3, Decision interfaces).
type InterfaceConfig struct {
	Name         string          `json:"name"`
	Version      string          `json:"version"`
	Description  string          `json:"description,omitempty"`
	Instructions string          `json:"instructions,omitempty"`
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema"`
	Decision     *Decision       `json:"decision,omitempty"`
	Session      *Session        `json:"session,omitempty"`
}

// Decision is a decision interface's options (sorted by name), reason flag, and examples.
type Decision struct {
	Options  []DecisionOption  `json:"options"`
	Reason   bool              `json:"reason,omitempty"`
	Examples []DecisionExample `json:"examples,omitempty"`
	// MinConfidence and WhenUnsure are applied by the gate, never by the runner.
	MinConfidence *float64 `json:"minConfidence,omitempty"`
	WhenUnsure    string   `json:"whenUnsure,omitempty"`
}

// DecisionOption is one option and what it means.
type DecisionOption struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// DecisionExample is one input and the option it should get.
type DecisionExample struct {
	Input    json.RawMessage `json:"input"`
	Decision string          `json:"decision"`
}

// ReadAgentConfig reads and checks the agent configuration file.
func ReadAgentConfig(path string) (*AgentConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c AgentConfig
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case !CompatibleConfig(c.Contract):
		return nil, fmt.Errorf("%s: contract %q, this build implements %q", path, c.Contract, ContractVersion)
	case c.GateURL == "":
		return nil, fmt.Errorf("%s: gateURL is required", path)
	case c.Model.Provider == "" || (c.Model.Protocol != OpenAIChat && c.Model.Protocol != AnthropicMessages):
		return nil, fmt.Errorf("%s: model needs a provider and a protocol (%s or %s)", path, OpenAIChat, AnthropicMessages)
	case len(c.Interfaces) == 0:
		return nil, fmt.Errorf("%s: no interfaces", path)
	}
	return &c, nil
}
