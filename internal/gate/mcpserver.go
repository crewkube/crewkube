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
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/crewkube/crewkube/internal/protocol"
)

// codeToolRoute is the JSON-RPC error of a tool route problem that ends the execution (0002 §4.4).
const codeToolRoute = -32000

// mcpRoute serves the tool route as an MCP server at /internal/mcp (0002 §4.4, 0001 §4.2): stateless
// Streamable HTTP with JSON answers, tools only. Every request needs a live execution token; the list is
// that of GET /internal/tools and every call goes through POST /internal/tools/{name}/invoke, so the
// checks, budget, and timeline are the HTTP route's.
func (g *Gate) mcpRoute() http.Handler {
	h := ToolRouteMCP(func(r *http.Request) []protocol.ToolDefinition {
		current := g.liveRun(httptest.NewRecorder(), r)
		if current == nil { // the token ended between the check and now: no tools
			return nil
		}
		return g.toolDefinitions(r.Context(), current)
	}, http.HandlerFunc(g.invokeTool))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if g.liveRun(w, r) != nil {
			h.ServeHTTP(w, r)
		}
	})
}

// ToolRouteMCP serves a tool route as MCP (0002 §4.4): tools lists the request's tools, and invoke is
// the HTTP route's POST /internal/tools/{name}/invoke handler, called with the request's Authorization.
// The contract suite's fake gate serves the same form with it.
func ToolRouteMCP(tools func(*http.Request) []protocol.ToolDefinition, invoke http.Handler) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "crewkube-gate", Version: protocol.ContractVersion},
			&mcp.ServerOptions{Capabilities: &mcp.ServerCapabilities{Tools: &mcp.ToolCapabilities{}}})
		token := r.Header.Get(authorization)
		for _, d := range tools(r) {
			s.AddTool(&mcp.Tool{Name: d.Name, Description: d.Description, InputSchema: d.InputSchema},
				func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return mcpCall(ctx, invoke, token, d.Name, req.Params.Arguments)
				})
		}
		return s
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

// mcpCall makes one tool call through the HTTP route and maps its answer (0002 §4.4): a result as JSON
// text, and as structured content when it is an object; an error the model can act on as isError; a
// problem that ends the execution as a JSON-RPC error carrying the problem.
func mcpCall(ctx context.Context, invoke http.Handler, token, name string, args json.RawMessage) (*mcp.CallToolResult, error) {
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	body, _ := json.Marshal(protocol.ToolInvocation{Arguments: args})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/internal/tools/"+url.PathEscape(name)+"/invoke",
		bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set(authorization, token)
	req.SetPathValue("name", name)
	rec := httptest.NewRecorder() // the HTTP route's own handler, so nothing about a call differs between the forms
	invoke.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		var p protocol.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		return nil, &jsonrpc.Error{Code: codeToolRoute, Message: p.Code + ": " + p.Detail, Data: rec.Body.Bytes()}
	}
	var answer protocol.ToolAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
		return nil, err
	}
	if answer.Error != nil {
		return &mcp.CallToolResult{IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: answer.Error.Code + ": " + answer.Error.Detail}}}, nil
	}
	result := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(answer.Result)}}}
	if bytes.HasPrefix(bytes.TrimSpace(answer.Result), []byte("{")) {
		result.StructuredContent = answer.Result
	}
	return result, nil
}
