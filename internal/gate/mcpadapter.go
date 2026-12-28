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
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/crewkube/crewkube/internal/protocol"
)

// protectedResourcePath is where the gate serves its OAuth protected resource metadata (RFC 9728).
const protectedResourcePath = "/.well-known/oauth-protected-resource"

// callSelf sends one request to the gate's own public routes in process, with the headers of the
// request it answers, so an adapter call is checked exactly as the HTTP call it maps to.
func callSelf(ctx context.Context, self http.Handler, headers http.Header, method, path string, body []byte,
	extra http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(ctx, method, path, bytes.NewReader(body))
	for k, v := range headers {
		if k != "Content-Length" && k != "Content-Type" && k != "Accept" && k != "Prefer" {
			req.Header[k] = v
		}
	}
	maps.Copy(req.Header, extra)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	self.ServeHTTP(rec, req)
	return rec
}

// mcpAdapter serves the agent's interfaces as MCP tools at /mcp (0001 §4.2, D6): MCP 2026-07-28,
// stateless, one tool <name>_<version> per interface version the caller may call, with the interface's
// schemas. A tool call is the synchronous HTTP call. Interfaces with a session, or whose input is not
// a JSON object, are not offered: MCP is stateless and its tools take objects.
func (g *Gate) mcpAdapter(self http.Handler) http.Handler {
	agent := g.cfg.Agent.Agent
	h := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: agent.Namespace + "/" + agent.Name, Version: configVersion(g.cfg.Agent)},
			&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
		subject, _ := g.authenticate(r)
		headers := r.Header.Clone()
		for _, ic := range g.callable(r, subject) {
			if ic.Session != nil || schemaType(ic.InputSchema) != "object" {
				continue
			}
			t := &mcp.Tool{Name: ic.Name + "_" + ic.Version, Description: ic.Description, InputSchema: ic.InputSchema}
			if schemaType(ic.OutputSchema) == "object" {
				t.OutputSchema = ic.OutputSchema
			}
			path := "/v1/interfaces/" + ic.Name + "/" + ic.Version
			s.AddTool(t, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				args := []byte(req.Params.Arguments)
				if len(args) == 0 {
					args = []byte(`{}`)
				}
				rec := callSelf(ctx, self, headers, http.MethodPost, path, args, nil)
				g.metrics.adapters.WithLabelValues("mcp", strconv.Itoa(rec.Code)).Inc()
				return mcpResult(rec), nil
			})
		}
		return s
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, refused := g.authenticate(r); refused != "" {
			if len(g.callerIssuers()) > 0 { // MCP authorization: tell the client where to get a token
				w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+schemeOf(r)+"://"+r.Host+protectedResourcePath+`"`)
			}
			protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, g.cfg.MaxBody+a2aEnvelope)
		h.ServeHTTP(w, r)
	})
}

// mcpResult maps the HTTP answer of a tool call: the output as JSON text, and as structured content
// when it is an object; a refusal or failure as isError with the problem, which the client can act on.
func mcpResult(rec *httptest.ResponseRecorder) *mcp.CallToolResult {
	body := rec.Body.Bytes()
	res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(body)}}, IsError: rec.Code != http.StatusOK}
	var out map[string]any
	if !res.IsError && json.Unmarshal(body, &out) == nil {
		res.StructuredContent = out
	}
	return res
}

func schemaType(schema json.RawMessage) string {
	var s struct {
		Type any `json:"type"`
	}
	_ = json.Unmarshal(schema, &s)
	t, _ := s.Type.(string)
	return t
}

const schemeHTTP, schemeHTTPS = "http", "https"

// schemeOf is the scheme the client used: https behind a proxy that says so, else http.
func schemeOf(r *http.Request) string {
	if r.Header.Get("X-Forwarded-Proto") == schemeHTTPS || r.TLS != nil {
		return schemeHTTPS
	}
	return schemeHTTP
}

// protectedResource serves the OAuth protected resource metadata (RFC 9728) for callers outside the
// cluster (0001 §7.3, V7): the audience their token needs and the issuers the agent admits callers of.
func (g *Gate) protectedResource(w http.ResponseWriter, _ *http.Request) {
	names := g.callerIssuers()
	if len(names) == 0 || g.cfg.UserIssuers == nil {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "the agent admits no callers with tokens of an issuer")
		return
	}
	agent := g.cfg.Agent.Agent
	protocol.WriteJSON(w, http.StatusOK, map[string]any{
		"resource":                 CallerAudience(agent.Namespace, agent.Name),
		"authorization_servers":    g.cfg.UserIssuers.issuerURLs(names),
		"bearer_methods_supported": []string{"header"},
	})
}
