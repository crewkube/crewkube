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
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/crewkube/crewkube/internal/protocol"
)

// bearer adds the execution token to every request of an MCP client, as a runner configures it.
type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// connect opens an MCP client session to the gate's tool route with the given token.
func connect(t *testing.T, g *Gate, token string) (*mcp.ClientSession, error) {
	t.Helper()
	srv := httptest.NewServer(g.Internal())
	t.Cleanup(srv.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "runner", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: srv.URL + "/internal/mcp",
		HTTPClient: &http.Client{Transport: bearer{token}}, DisableStandaloneSSE: true}, nil)
	if err == nil {
		t.Cleanup(func() { _ = session.Close() })
	}
	return session, err
}

func TestMCPRouteListsAndCalls(t *testing.T) {
	target := &peer{status: 200, body: `{"status":"shipped"}`}
	srv := httptest.NewServer(target)
	t.Cleanup(srv.Close)
	g := toolGate(t, &protocol.Limits{ToolCalls: 2}, nil, lookupTool(t, srv.URL))
	session, err := connect(t, g, "live")
	if err != nil {
		t.Fatal(err)
	}
	if caps := session.InitializeResult().Capabilities; caps.Tools == nil || caps.Tools.ListChanged ||
		caps.Resources != nil || caps.Prompts != nil {
		t.Errorf("only tools, without listChanged: %+v", caps)
	}
	list, err := session.ListTools(t.Context(), nil)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "lookupOrder" || list.Tools[0].Description != "Look up an order." {
		t.Fatalf("the list of GET /internal/tools: %+v %v", list, err)
	}

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "lookupOrder", Arguments: map[string]any{"orderId": "4711"}})
	if err != nil || res.IsError || !strings.Contains(res.Content[0].(*mcp.TextContent).Text, "shipped") {
		t.Fatalf("result: %+v %v", res, err)
	}
	if s, _ := json.Marshal(res.StructuredContent); !strings.Contains(string(s), `"shipped"`) {
		t.Errorf("an object result is also structured content: %s", s)
	}
	if got := target.seen(); len(got) != 1 || got[0].Header.Get("Authorization") != "Bearer peer-token-value" {
		t.Errorf("the call went through the HTTP route to the target as the agent: %d", len(got))
	}

	// Invalid arguments are a result the model can act on.
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "lookupOrder", Arguments: map[string]any{"orderId": 1}})
	if err != nil || !res.IsError || !strings.HasPrefix(res.Content[0].(*mcp.TextContent).Text, protocol.InvalidInput+": ") {
		t.Errorf("invalid arguments: %+v %v", res, err)
	}
	// The budget is the run's: the third call ends the execution with a protocol error carrying the problem.
	_, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "lookupOrder", Arguments: map[string]any{"orderId": "1"}})
	if err == nil || !strings.Contains(err.Error(), protocol.BudgetExceeded) {
		t.Errorf("over budget: %v", err)
	}
	// An undeclared tool is a protocol error.
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "deleteEverything", Arguments: map[string]any{}}); err == nil {
		t.Error("an undeclared tool must fail")
	}
}

func TestMCPRouteNeedsALiveToken(t *testing.T) {
	g := toolGate(t, nil, nil, lookupTool(t, "http://peer"))
	if _, err := connect(t, g, "stale"); err == nil {
		t.Fatal("a client without a live token connected")
	}
	req := httptest.NewRequest(http.MethodPost, "/internal/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	rec := httptest.NewRecorder()
	g.Internal().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d, want 401", rec.Code)
	}
}

func TestMCPRouteWithToolSearch(t *testing.T) {
	g := searchGate(t, "http://peer", nil)
	session, err := connect(t, g, "live")
	if err != nil {
		t.Fatal(err)
	}
	list, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	// The SDK lists tools by name; the set is that of GET /internal/tools.
	if slices.Sort(names); !slices.Equal(names, []string{"lookupOrder", ToolsCall, ToolsSearch}) {
		t.Errorf("the pinned tool and the two search tools: %v", names)
	}
}
