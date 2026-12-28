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

package gate

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/telemetry"
)

// FilePath is where the operator mounts the gate-only configuration; the runner never sees it.
const FilePath = "/etc/crewkube/gate/config.json"

// File is the gate-only configuration file. Missing values get the defaults of 0001 §14.1 decision 13.
type File struct {
	Audience string `json:"audience"`
	// Callers maps "name/version" of each interface to the token subjects allowed to call it.
	Callers map[string][]string `json:"callers"`
	// UserCallers maps "name/version" to the subjects that may assert a user context (assertsUser).
	UserCallers map[string][]string `json:"userCallers,omitempty"`
	// RequireUser lists the "name/version" of interfaces that reject calls without a user context.
	RequireUser []string `json:"requireUserContext,omitempty"`
	// RequireVerifiedUser lists the "name/version" of interfaces that need a verified user token.
	RequireVerifiedUser []string `json:"requireVerifiedUser,omitempty"`
	// Guardrails by "name/version" of the interface (0001 §3).
	Guardrails map[string]*crewkubev1alpha1.Guardrails `json:"guardrails,omitempty"`
	// Guards are the guard agents the guardrails name, by GuardKey.
	Guards   map[string]Guard `json:"guards,omitempty"`
	ModelURL string           `json:"modelURL"`
	// ModelTokenFile holds the gate's token for the namespace's model gateway; empty when the
	// provider is called directly.
	ModelTokenFile string `json:"modelTokenFile,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	MaxBodyBytes   int64  `json:"maxBodyBytes"`
	Concurrency    int    `json:"concurrency"`
	// Limits are sent to the runner with every execution (0002 §3.1).
	Limits *protocol.Limits `json:"limits,omitempty"`
	// MaxDelegationDepth and MaxAgentInvocations bound the call tree below the agent; unset is unlimited.
	MaxDelegationDepth  *int `json:"maxDelegationDepth,omitempty"`
	MaxAgentInvocations int  `json:"maxAgentInvocations,omitempty"`
	// MaxCost bounds each call's cost across its call tree, in millionths of Currency; 0 is unlimited.
	MaxCost int64 `json:"maxCostMicros,omitempty"`
	// Pricing is the agent's model's price, for cost budgets; without it the gate counts only reported cost.
	Pricing *Pricing `json:"pricing,omitempty"`
	// Currency names the cluster's currency in the audit line, set when the agent counts cost (0001 §6.4).
	Currency string `json:"currency,omitempty"`
	// Revision is the digest of the agent's effective configuration, for the audit line.
	Revision string `json:"revision,omitempty"`
	// Tools are the agent's tools with their resolved targets (0001 §3, Tools).
	Tools []Tool `json:"tools,omitempty"`
	// ToolSearch, when set, shows the model only the pinned tools and the search tools (0001 §3, Tool search).
	ToolSearch *ToolSearch `json:"toolSearch,omitempty"`
	// Sessions by "name/version" of each session-enabled interface (0001 §6.8).
	Sessions map[string]*SessionConfig `json:"sessions,omitempty"`
	// SessionStore is the namespace's StateStore serving sessions; set with Sessions.
	SessionStore *StoreConfig `json:"sessionStore,omitempty"`
	// RunStore is the namespace's PostgreSQL StateStore serving runs; without it, runs are AgentRun objects.
	RunStore *StoreConfig `json:"runStore,omitempty"`
	// Memories are the AgentMemories the agent uses, served as tools (0001 §6.9).
	Memories []Memory `json:"memories,omitempty"`
	// Knowledge are the AgentKnowledges the agent searches, served as tools (0001 §6.10).
	Knowledge []Knowledge `json:"knowledge,omitempty"`
	// MemoryStore is the namespace's PostgreSQL StateStore serving memory; set with Memories or Knowledge.
	MemoryStore *StoreConfig `json:"memoryStore,omitempty"`
	// ArtifactStore is the namespace's s3 StateStore serving artifacts; PresignArtifacts its presignedURLs.
	ArtifactStore    *StoreConfig `json:"artifactStore,omitempty"`
	PresignArtifacts bool         `json:"presignArtifacts,omitempty"`
	// MaxArtifactBytes is the Agent's limits.maxArtifactBytes; 0 means the default. Policies cap it.
	MaxArtifactBytes int64 `json:"maxArtifactBytes,omitempty"`

	modelURL *url.URL
}

// Pricing is a model's price in millionths of the currency per token, which is the same number as the
// price per million tokens.
type Pricing struct {
	Input  float64 `json:"input"`
	Output float64 `json:"output"`
}

// SessionConfig is one interface's session settings.
type SessionConfig struct {
	TTLSeconds       int    `json:"ttlSeconds"`
	MaxTurns         int    `json:"maxTurns"`
	MaxHistoryTokens int    `json:"maxHistoryTokens,omitempty"`
	Owner            string `json:"owner"` // user or caller
}

// StoreConfig is a Redis connection; the password is read from PasswordFile.
type StoreConfig struct {
	URL          string `json:"url"`
	Username     string `json:"username,omitempty"`
	PasswordFile string `json:"passwordFile"`
	// password, when set, is used instead of the file: the operator's own checks.
	password string
}

// Tool is one tool the gate offers the runner and calls for it.
// Guard is a guard agent's interface route and the gate's token for it.
type Guard struct {
	URL       string `json:"url"`
	TokenFile string `json:"tokenFile"`
}

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	// OutputSchema, when set, is what the target's response must match.
	OutputSchema json.RawMessage `json:"outputSchema,omitempty"`
	// URL and Method are the target's operation; a peer agent's is its interface route, an MCP server's its endpoint.
	URL    string `json:"url"`
	Method string `json:"method,omitempty"`
	// TokenFile holds the gate's projected token for the target's audience, or the ToolProvider's credential.
	TokenFile string `json:"tokenFile"`
	// MCP, when set, makes the target one tool of an MCP server (0003 §3).
	MCP *MCPTool `json:"mcp,omitempty"`
	// A2A, when set, makes the target one skill of an A2A agent, URL its JSON-RPC endpoint (0001 §3).
	A2A *A2ATool `json:"a2a,omitempty"`
	// Peer marks a peer agent: its call gets a carved-out budget and reports its usage (0001 §6.4).
	Peer bool `json:"peer,omitempty"`
	// BudgetShare is the percent of the remaining budget a peer call gets; 0 means an equal share.
	BudgetShare int `json:"budgetShare,omitempty"`
	// Approval, when set, holds each call until an approver answers (0001 §3, Tools).
	Approval *ToolApproval `json:"approval,omitempty"`
}

// ToolApproval names the token subjects that may answer a held call, and how long it waits at most;
// 0 means until the run's deadline.
type ToolApproval struct {
	Approvers      []string `json:"approvers"`
	TimeoutSeconds int      `json:"timeoutSeconds,omitempty"`
}

// MCPTool is one granted tool of an MCP server. InputSchema of the Tool, when set, is the pinned schema.
type MCPTool struct {
	// Provider is the ToolProvider's name, for Degraded reports.
	Provider string `json:"provider"`
	// Tool is the server's tool name.
	Tool string `json:"tool"`
	// CredentialHeader, when set, carries the credential in TokenFile unchanged instead of as a bearer token.
	CredentialHeader string `json:"credentialHeader,omitempty"`
}

// A2ATool is one skill of an A2A agent CrewKube does not run.
type A2ATool struct {
	// Provider is the ToolProvider's name, for Degraded reports.
	Provider string `json:"provider"`
	// Skill is the ID of the skill in the agent card.
	Skill string `json:"skill"`
	// CardURL is where the gate reads the agent card; the card's own URLs are never followed.
	CardURL string `json:"cardURL"`
	// CredentialHeader, when set, carries the credential in TokenFile unchanged instead of as a bearer token.
	CredentialHeader string `json:"credentialHeader,omitempty"`
}

// ReadFile reads and checks the gate-only configuration.
func ReadFile(path string) (*File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	f := File{TimeoutSeconds: 60, MaxBodyBytes: 1 << 20, Concurrency: 4}
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	u, err := url.Parse(f.ModelURL)
	switch {
	case f.Audience == "":
		return nil, fmt.Errorf("%s: audience is required", path)
	case err != nil || u.Scheme == "" || u.Host == "":
		return nil, fmt.Errorf("%s: modelURL must be an absolute URL", path)
	case f.TimeoutSeconds < 1 || f.MaxBodyBytes < 1 || f.Concurrency < 1:
		return nil, fmt.Errorf("%s: timeoutSeconds, maxBodyBytes, and concurrency must be positive", path)
	}
	for _, t := range f.Tools {
		if u, err := url.Parse(t.URL); err != nil || u.Scheme == "" || u.Host == "" || t.Name == "" || (t.Method == "" && t.MCP == nil && t.A2A == nil) {
			return nil, fmt.Errorf("%s: tool %q needs a name, a method or an MCP or A2A tool, and an absolute URL", path, t.Name)
		}
	}
	f.modelURL = u
	return &f, nil
}

// Config combines the file with the agent configuration into the gate's Config.
func (f *File) Config(agent *protocol.AgentConfig, runnerURL string) Config {
	callers, userCallers, requireUser := map[protocol.Interface][]string{}, map[protocol.Interface][]string{}, map[protocol.Interface]bool{}
	for key, subjects := range f.Callers {
		callers[interfaceOf(key)] = subjects
	}
	for key, subjects := range f.UserCallers {
		userCallers[interfaceOf(key)] = subjects
	}
	for _, key := range f.RequireUser {
		requireUser[interfaceOf(key)] = true
	}
	requireVerified := map[protocol.Interface]bool{}
	for _, key := range f.RequireVerifiedUser {
		requireVerified[interfaceOf(key)] = true
	}
	sessions := map[protocol.Interface]*SessionConfig{}
	for key, s := range f.Sessions {
		sessions[interfaceOf(key)] = s
	}
	guardrails := map[protocol.Interface]*crewkubev1alpha1.Guardrails{}
	for key, g := range f.Guardrails {
		guardrails[interfaceOf(key)] = g
	}
	return Config{
		Agent:               agent,
		Callers:             callers,
		UserCallers:         userCallers,
		RequireUser:         requireUser,
		RequireVerifiedUser: requireVerified,
		Guardrails:          guardrails,
		Guards:              f.Guards,
		Limits:              f.Limits,
		MaxDelegationDepth:  f.MaxDelegationDepth,
		MaxAgentInvocations: f.MaxAgentInvocations,
		MaxCost:             f.MaxCost,
		Pricing:             f.Pricing,
		Currency:            f.Currency,
		Memories:            f.Memories,
		Knowledge:           f.Knowledge,
		MaxArtifactBytes:    f.MaxArtifactBytes,
		PresignArtifacts:    f.PresignArtifacts,
		RunnerURL:           runnerURL,
		ModelURL:            f.modelURL,
		ModelToken:          f.ModelTokenFile,
		Timeout:             time.Duration(f.TimeoutSeconds) * time.Second,
		MaxBody:             f.MaxBodyBytes,
		Concurrency:         f.Concurrency,
		Revision:            f.Revision,
		Tools:               f.Tools,
		ToolSearch:          f.ToolSearch,
		SessionConfigs:      sessions,
		TracesURL:           telemetry.TracesURL(),
	}
}

// interfaceOf parses "name/version".
func interfaceOf(key string) protocol.Interface {
	name, version, _ := strings.Cut(key, "/")
	return protocol.Interface{Name: name, Version: version}
}
