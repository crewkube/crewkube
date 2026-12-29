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
// protocol on loopback and calls its model only through the gate (proposal 0002).
package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// Version is nano's own version, reported in its capability descriptor.
var Version = "0.0.0-dev"

// maxConcurrency is what nano declares: executions share nothing but configuration and connections.
const maxConcurrency = 64

// Nano serves the runner protocol for one agent.
type Nano struct {
	cfg        *protocol.AgentConfig
	interfaces map[protocol.Interface]*iface
	client     *http.Client
	draining   atomic.Bool
	// noResponseFormat is set once the provider refused an output schema as response_format.
	noResponseFormat atomic.Bool
	// noLogprobs and noReasoningWithTools are set once an OpenAI reasoning model refused logprobs, or
	// tools with its default reasoning effort, in Chat Completions; later calls leave out logprobs, and
	// send reasoning_effort none with tools.
	noLogprobs, noReasoningWithTools atomic.Bool

	skills       map[string]string // skill name -> SKILL.md and its files, as load_skill returns them
	skillsPrompt string
	loadSkill    tool
}

const (
	loadSkillTool = "load_skill"
	// functionType is the type of every tool and tool call in the Chat Completions API.
	functionType = "function"
	// additionalProperties is the JSON Schema keyword nano sets to false in the schemas it builds.
	additionalProperties = "additionalProperties"
)

// readSkills reads the mounted skills once, at startup: a missing file keeps the runner from starting.
func (n *Nano) readSkills() error {
	n.skills = map[string]string{}
	if len(n.cfg.Skills) == 0 {
		return nil
	}
	var prompt strings.Builder
	prompt.WriteString("You have skills: know-how for some tasks. Before a task a skill is for, load it with the " +
		loadSkillTool + " tool and follow its instructions.")
	names := make([]string, 0, len(n.cfg.Skills))
	for _, sk := range n.cfg.Skills {
		var content strings.Builder
		for i, f := range sk.Files {
			data, err := os.ReadFile(filepath.Join(sk.Path, filepath.FromSlash(f)))
			if err != nil {
				return fmt.Errorf("nano: skill %s: %w", sk.Name, err)
			}
			if i > 0 {
				fmt.Fprintf(&content, "\n\n--- file %s ---\n", f)
			}
			content.Write(data)
		}
		n.skills[sk.Name] = content.String()
		names = append(names, sk.Name)
		fmt.Fprintf(&prompt, "\n- %s: %s", sk.Name, sk.Description)
	}
	n.skillsPrompt = prompt.String()
	params, _ := json.Marshal(map[string]any{
		"type": "object", "required": []string{"name"}, additionalProperties: false,
		"properties": map[string]any{"name": map[string]any{"type": "string", "enum": names}},
	})
	n.loadSkill = tool{Type: functionType, Function: toolFunction{
		Name: loadSkillTool, Description: "Load a skill: its instructions and reference files.", Parameters: params,
	}}
	return nil
}

// iface is one configured interface, prepared for executions.
type iface struct {
	name         string
	instructions string
	output       *schema.Schema
	outputRaw    json.RawMessage
	text         bool // the output is {text: string}: the model answers in plain text
	decision     *protocol.Decision
	state        bool // the session has state: the model answers {output, state} (0002 §3.2)
}

// stateModelSchema is what the model answers for an interface with session state: the output and the new state.
func stateModelSchema(output, state json.RawMessage) json.RawMessage {
	out, _ := json.Marshal(map[string]any{"type": "object", "required": []string{"output", "state"},
		additionalProperties: false, "properties": map[string]json.RawMessage{"output": output, "state": state}})
	return out
}

// decisionModelSchema is what the model answers for a decision: the option, and the reason if asked for.
func decisionModelSchema(d *protocol.Decision) json.RawMessage {
	names := make([]string, 0, len(d.Options))
	for _, o := range d.Options {
		names = append(names, o.Name)
	}
	props := map[string]any{"decision": map[string]any{"type": "string", "enum": names}}
	required := []string{"decision"}
	if d.Reason {
		props["reason"] = map[string]any{"type": "string"}
		required = append(required, "reason")
	}
	out, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": required, additionalProperties: false})
	return out
}

// New prepares nano for an agent configuration and refuses one it cannot serve.
func New(cfg *protocol.AgentConfig) (*Nano, error) {
	if cfg.Model.Protocol != protocol.OpenAIChat && cfg.Model.Protocol != protocol.AnthropicMessages {
		return nil, fmt.Errorf("nano: model protocol %q is not supported", cfg.Model.Protocol)
	}
	if cfg.Model.BaseURL == "" {
		return nil, errors.New("nano: model.baseURL is required")
	}
	n := &Nano{cfg: cfg, interfaces: map[protocol.Interface]*iface{}, client: &http.Client{}}
	if err := n.readSkills(); err != nil {
		return nil, err
	}
	compiler := schema.NewCompiler()
	for _, ic := range cfg.Interfaces {
		key := protocol.Interface{Name: ic.Name, Version: ic.Version}
		// A decision asks the model only for the option (and reason); nano adds the rest.
		modelSchema := ic.OutputSchema
		if ic.Decision != nil {
			modelSchema = decisionModelSchema(ic.Decision)
		}
		stateful := ic.Session != nil && len(ic.Session.StateSchema) > 0
		if stateful {
			modelSchema = stateModelSchema(modelSchema, ic.Session.StateSchema)
		}
		out, err := compiler.Compile(ic.Name+"/"+ic.Version+"/output", modelSchema)
		if err != nil {
			return nil, fmt.Errorf("nano: %w", err)
		}
		n.interfaces[key] = &iface{
			name: ic.Name + "_" + ic.Version, instructions: ic.Instructions, decision: ic.Decision,
			output: out, outputRaw: modelSchema, state: stateful,
			text: ic.Decision == nil && !stateful && isTextOutput(ic.OutputSchema),
		}
	}
	return n, nil
}

// Drain makes readiness fail, for shutdown (0002 §8). Executions in progress continue.
func (n *Nano) Drain() { n.draining.Store(true) }

// Handler returns the runner protocol's four mandatory routes.
func (n *Nano) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, _ *http.Request) {
		if n.draining.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.Capabilities{
			Contract: protocol.ContractVersion, Harness: "nano", Version: Version,
			Protocols: []string{protocol.OpenAIChat, protocol.AnthropicMessages}, Capabilities: n.capabilities(),
			MaxConcurrency: maxConcurrency,
		})
	})
	mux.HandleFunc("POST /v1/execute", func(w http.ResponseWriter, r *http.Request) { n.execute(w, r, false) })
	mux.HandleFunc("POST /v1/execute/stream", func(w http.ResponseWriter, r *http.Request) { n.execute(w, r, true) })
	return mux
}

// failure is a runner problem (0002 §3.2).
type failure struct {
	status             int
	code, detail       string
	retryAfter         string
	cancelledByTheGate bool
	// adjusted: the provider refused a setting the next call leaves out; make the call again.
	adjusted bool
}

func (f *failure) Error() string { return f.code + ": " + f.detail }

// capabilities are the optional features nano offers for its configuration (0002 §6).
func (n *Nano) capabilities() []string {
	return []string{protocol.TokenProbabilities, protocol.History, protocol.Streaming}
}

// execute serves /v1/execute and, with stream, /v1/execute/stream (0002 §3.5).
func (n *Nano) execute(w http.ResponseWriter, r *http.Request, stream bool) {
	var req protocol.ExecuteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "not an execute request")
		return
	}
	ic, ok := n.interfaces[req.Interface]
	if !ok {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "unknown interface")
		return
	}
	ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header)) // the gate's trace
	if !req.Deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, req.Deadline)
		defer cancel()
	}

	e := &execution{nano: n, iface: ic, token: req.ExecutionToken, limits: req.Limits, loaded: map[string]bool{},
		history: req.History, state: req.State}
	events := &eventStream{w: w}
	if stream {
		e.onDelta = func(text string) { events.event("delta", map[string]string{"text": text}) }
	}
	out, state, err := e.run(ctx, req.Input)
	if err != nil {
		var f *failure
		if !errors.As(err, &f) || f.cancelledByTheGate {
			return // the gate closed the connection: nobody waits for an answer (0002 §3.3)
		}
		events.fail(f)
		return
	}
	res := protocol.ExecuteResponse{Output: out, State: state, SkillsLoaded: slices.Sorted(maps.Keys(e.loaded))}
	if stream {
		events.event("result", res)
		return
	}
	protocol.WriteJSON(w, http.StatusOK, res)
}

// isTextOutput reports whether an output schema is the plain-text shape {text: string}.
func isTextOutput(raw json.RawMessage) bool {
	var s struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(raw, &s) != nil || s.Type != "object" || len(s.Properties) != 1 {
		return false
	}
	var text struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(s.Properties["text"], &text) == nil && text.Type == "string"
}
