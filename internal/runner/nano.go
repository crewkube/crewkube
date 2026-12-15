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

// Package runner is nano, CrewKube's built-in runner. It serves the runner
// protocol on loopback and calls its model only through the gate.
package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/crewkube/crewkube/internal/protocol"
)

// Version is nano's own version, reported in its capability descriptor.
var Version = "0.0.0-dev"

// Config is nano's configuration for one agent.
type Config struct {
	// ModelsURL is the gate's model passthrough for the agent's provider,
	// e.g. http://127.0.0.1:8082/internal/models/default.
	ModelsURL    string
	Model        string
	Instructions string
}

// Nano serves the runner protocol.
type Nano struct {
	cfg    Config
	client *http.Client
}

// New returns a nano runner.
func New(cfg Config) *Nano {
	return &Nano{cfg: cfg, client: &http.Client{}}
}

// Handler returns the runner protocol's four mandatory routes.
func (n *Nano) Handler() http.Handler {
	mux := http.NewServeMux()
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	mux.HandleFunc("GET /health/live", ok)
	mux.HandleFunc("GET /health/ready", ok)
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.Capabilities{
			Contract: protocol.ContractVersion, Harness: "nano", Version: Version,
			Protocols: []string{protocol.OpenAIChat}, Capabilities: []string{}, MaxConcurrency: 4,
		})
	})
	mux.HandleFunc("POST /v1/execute", n.execute)
	return mux
}

func (n *Nano) execute(w http.ResponseWriter, r *http.Request) {
	var req protocol.ExecuteRequest
	var input struct {
		Prompt string `json:"prompt"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil || json.Unmarshal(req.Input, &input) != nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "not an execute request")
		return
	}

	// shortcut: one model call with a plain text answer; structured output, repair, and limits come in step 4.
	body, _ := json.Marshal(map[string]any{
		"model": n.cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": n.cfg.Instructions},
			{"role": "user", "content": input.Prompt},
		},
	})
	text, err := n.chat(r, req.ExecutionToken, body)
	if err != nil {
		if r.Context().Err() != nil {
			return // the gate closed the connection: the call is cancelled
		}
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.ModelUnavailable, err.Error())
		return
	}
	out, _ := json.Marshal(map[string]string{"text": text})
	protocol.WriteJSON(w, http.StatusOK, protocol.ExecuteResponse{Output: out})
}

// chat sends one OpenAI-compatible chat completion through the gate and returns the answer's text.
func (n *Nano) chat(r *http.Request, execToken string, body []byte) (string, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, n.cfg.ModelsURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+execToken)
	resp, err := n.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("the model answered " + resp.Status)
	}
	var completion struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&completion); err != nil || len(completion.Choices) == 0 {
		return "", errors.New("the model's answer has no choices")
	}
	return completion.Choices[0].Message.Content, nil
}
