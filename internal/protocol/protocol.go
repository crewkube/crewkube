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
	"net/http"
	"time"
)

// Error codes with fixed HTTP statuses (0001 §3).
const (
	InvalidInput     = "InvalidInput"
	Unauthenticated  = "Unauthenticated"
	Forbidden        = "Forbidden"
	NotFound         = "NotFound"
	PayloadTooLarge  = "PayloadTooLarge"
	Internal         = "Internal"
	BudgetExceeded   = "BudgetExceeded"
	InvalidOutput    = "InvalidOutput"
	ToolFailed       = "ToolFailed"
	ModelUnavailable = "ModelUnavailable"
	DeadlineExceeded = "DeadlineExceeded"
)

// ContractVersion is the runtime contract version (0002) this code implements.
const ContractVersion = "0.1"

// Model protocols a runner can speak to the gate (0002 §5).
const (
	OpenAIChat        = "openai-chat"
	AnthropicMessages = "anthropic-messages"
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
}

// ExecuteResponse is the runner's answer to a successful execution.
type ExecuteResponse struct {
	Output json.RawMessage `json:"output"`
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
