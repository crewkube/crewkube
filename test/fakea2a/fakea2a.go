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

// Package fakea2a is an A2A agent for tests, served by the A2A Go SDK's own server: its JSON-RPC
// endpoint at /a2a and its card at /.well-known/agent-card.json. Each message's data part decides
// the task: {"fail": true} fails, {"ask": true} asks for input, {"text": true} answers in text; any
// other data completes with the data part {"echo": <data>}. A hanging server never ends a task
// until it is cancelled. GET /calls lists what it received.
package fakea2a

import (
	"context"
	"encoding/json"
	"iter"
	"net/http"
	"sync"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
)

// Call is one message the agent received; Canceled marks a cancelled task.
type Call struct {
	Data          any    `json:"data,omitempty"`
	Authorization string `json:"authorization,omitempty"`
	Credential    string `json:"credential,omitempty"`
	CallChain     string `json:"callChain,omitempty"`
	Version       string `json:"version,omitempty"`
	Canceled      bool   `json:"canceled,omitempty"`
}

// Server is the fake agent.
type Server struct {
	hang             bool
	credentialHeader string
	mux              *http.ServeMux

	mu    sync.Mutex
	calls []Call
}

// New serves an agent card with the skills; credentialHeader, when set, is recorded as the credential.
func New(skills []string, hang bool, credentialHeader string) *Server {
	s := &Server{hang: hang, credentialHeader: credentialHeader, mux: http.NewServeMux()}
	card := &a2a.AgentCard{Name: "fake", Description: "An A2A agent for tests.",
		// The interface URL is deliberately unreachable: clients must use the address they were given.
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface("http://127.0.0.1:1/a2a", a2a.TransportProtocolJSONRPC),
		},
		DefaultInputModes:  []string{"application/json"},
		DefaultOutputModes: []string{"application/json"},
	}
	for _, id := range skills {
		card.Skills = append(card.Skills,
			a2a.AgentSkill{ID: id, Name: id, Description: "A skill for tests.", Tags: []string{"test"}})
	}
	s.mux.Handle("/a2a", a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(s)))
	s.mux.Handle(a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(card))
	s.mux.HandleFunc("GET /calls", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Calls())
	})
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Calls returns what the agent received so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

func (s *Server) record(c Call) {
	s.mu.Lock()
	s.calls = append(s.calls, c)
	s.mu.Unlock()
}

func param(ec *a2asrv.ExecutorContext, key string) string {
	if ec.ServiceParams == nil {
		return ""
	}
	if v, ok := ec.ServiceParams.Get(key); ok && len(v) > 0 {
		return v[0]
	}
	return ""
}

// Execute implements a2asrv.AgentExecutor.
func (s *Server) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		var data any
		for _, p := range ec.Message.Parts {
			if d := p.Data(); d != nil {
				data = d
			}
		}
		c := Call{Data: data, Authorization: param(ec, "authorization"), CallChain: param(ec, "crewkube-call-chain"),
			Version: param(ec, "a2a-version")}
		if s.credentialHeader != "" {
			c.Credential = param(ec, s.credentialHeader)
		}
		s.record(c)
		if !yield(a2a.NewSubmittedTask(ec, ec.Message), nil) ||
			!yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateWorking, nil), nil) {
			return
		}
		flags, _ := data.(map[string]any)
		switch {
		case s.hang:
			<-ctx.Done()
		case flags["fail"] == true:
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateFailed,
				a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("no such order"))), nil)
		case flags["ask"] == true:
			yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateInputRequired,
				a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewTextPart("which order?"))), nil)
		case flags["text"] == true:
			if yield(a2a.NewArtifactEvent(ec, a2a.NewTextPart("order 4711 shipped")), nil) {
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil), nil)
			}
		default:
			if yield(a2a.NewArtifactEvent(ec, a2a.NewDataPart(map[string]any{"echo": data})), nil) {
				yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCompleted, nil), nil)
			}
		}
	}
}

// Cancel implements a2asrv.AgentExecutor and records the cancellation.
func (s *Server) Cancel(_ context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
	s.record(Call{Canceled: true})
	return func(yield func(a2a.Event, error) bool) {
		yield(a2a.NewStatusUpdateEvent(ec, a2a.TaskStateCanceled, nil), nil)
	}
}
