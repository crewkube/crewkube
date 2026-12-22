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

// Package fakemcp is a scripted MCP server (Streamable HTTP) for tests: it lists the tools it is given,
// answers every call with the tool's name and arguments, and records the tokens it received.
package fakemcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tool is one tool the server lists.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	// Fail makes every call to the tool answer with a tool error.
	Fail bool `json:"fail,omitempty"`
}

// Call is one tool call the server received.
type Call struct {
	Tool      string          `json:"tool"`
	Arguments json.RawMessage `json:"arguments"`
	// Audience is the aud claim of the bearer token (unverified), Credential any other credential header.
	Audience   []string `json:"audience,omitempty"`
	Credential string   `json:"credential,omitempty"`
	CallChain  string   `json:"callChain,omitempty"`
	User       string   `json:"user,omitempty"`
	UserIssuer string   `json:"userIssuer,omitempty"`
}

// Server is the fake MCP server. Serve it at any path; GET /calls on the same handler lists the calls.
type Server struct {
	// CredentialHeader, when set, is recorded as Credential.
	CredentialHeader string

	mu      sync.Mutex
	calls   []Call
	handler http.Handler
}

// New returns a server listing tools. A stateless server needs no session, as protocol version 2026-07-28.
func New(tools []Tool, stateless bool) *Server {
	s := &Server{}
	srv := mcp.NewServer(&mcp.Implementation{Name: "fakemcp", Version: "v1"}, nil)
	for _, t := range tools {
		in := t.InputSchema
		if len(in) == 0 {
			in = json.RawMessage(`{"type":"object"}`)
		}
		srv.AddTool(&mcp.Tool{Name: t.Name, Description: t.Description, InputSchema: in},
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				c := Call{Tool: t.Name, Arguments: req.Params.Arguments}
				if h := req.Extra.Header; h != nil {
					c.Audience, c.CallChain = audience(h.Get("Authorization")), h.Get("Crewkube-Call-Chain")
					c.User, c.UserIssuer = h.Get("Crewkube-User"), h.Get("Crewkube-User-Issuer")
					if s.CredentialHeader != "" {
						c.Credential = h.Get(s.CredentialHeader)
					}
				}
				s.mu.Lock()
				s.calls = append(s.calls, c)
				s.mu.Unlock()
				if t.Fail {
					return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "the tool failed"}}}, nil
				}
				out := map[string]any{"tool": t.Name, "arguments": req.Params.Arguments}
				return &mcp.CallToolResult{StructuredContent: out}, nil
			})
	}
	s.handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: stateless, JSONResponse: true, DisableLocalhostProtection: true})
	return s
}

// Calls returns the calls received so far.
func (s *Server) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/calls") {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Calls())
		return
	}
	s.handler.ServeHTTP(w, r)
}

// audience reads the aud claim of a bearer JWT without verifying it; the test only checks what was sent.
func audience(authorization string) []string {
	parts := strings.Split(strings.TrimPrefix(authorization, "Bearer "), ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims struct {
		Aud json.RawMessage `json:"aud"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	var one string
	if json.Unmarshal(claims.Aud, &one) == nil {
		return []string{one}
	}
	var many []string
	_ = json.Unmarshal(claims.Aud, &many)
	return many
}
