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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// discoveryInterval is how often the gate rereads the tool lists of its MCP servers.
const discoveryInterval = 30 * time.Second

// mcpServer is one MCP server the agent has tools on, with the definitions it last listed (0003 §3).
type mcpServer struct {
	provider, url, tokenFile, header string

	mu     sync.Mutex
	listed map[string]*mcp.Tool // nil until the first discovery succeeded
	digest string               // of the granted tools' definitions, recorded with every run
	inputs map[string]*schema.Schema
}

// anyObject is the input schema of an MCP tool the gate has not discovered and the Agent did not pin.
var anyObject = json.RawMessage(`{"type":"object"}`)

func (g *Gate) mcpServers() map[string]*mcpServer {
	servers := map[string]*mcpServer{}
	for _, t := range g.cfg.Tools {
		if t.MCP == nil {
			continue
		}
		if _, ok := servers[t.MCP.Provider]; !ok {
			servers[t.MCP.Provider] = &mcpServer{provider: t.MCP.Provider, url: t.URL, tokenFile: t.TokenFile, header: t.MCP.CredentialHeader}
		}
	}
	return servers
}

// Discover reads the tool lists of the agent's MCP servers and the cards of its A2A agents now and then every discoveryInterval, until ctx ends.
func (g *Gate) Discover(ctx context.Context) {
	for {
		for _, s := range g.servers {
			_ = g.discover(ctx, s)
		}
		for _, s := range g.a2a {
			_ = g.discoverA2A(ctx, s)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(discoveryInterval):
		}
	}
}

// discover lists a server's tools and reports a missing granted tool or an unreachable server for Degraded.
func (g *Gate) discover(ctx context.Context, s *mcpServer) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	listed := map[string]*mcp.Tool{}
	err := s.session(ctx, nil, func(cs *mcp.ClientSession) error {
		for t, err := range cs.Tools(ctx, nil) {
			if err != nil {
				return err
			}
			listed[t.Name] = t
		}
		return nil
	})
	dependency := "toolprovider/" + s.provider
	if err != nil {
		g.cfg.Dependencies.Observe(dependency, "the server did not list its tools: "+err.Error())
		return err
	}
	var missing []string
	granted := map[string]*mcp.Tool{}
	for _, t := range g.tools {
		if t.MCP == nil || t.MCP.Provider != s.provider {
			continue
		}
		if d, ok := listed[t.MCP.Tool]; ok {
			granted[t.MCP.Tool] = d
		} else {
			missing = append(missing, t.MCP.Tool)
		}
	}
	defs, _ := json.Marshal(granted) // map keys are sorted, so the digest is stable
	sum := sha256.Sum256(defs)
	inputs := map[string]*schema.Schema{}
	for name, d := range granted {
		raw, err := json.Marshal(d.InputSchema)
		if err == nil {
			// A schema the gate cannot compile leaves the tool without one; calls to it then fail.
			if in, err := schema.NewCompiler().Compile("mcp/"+s.provider+"/"+name, raw); err == nil {
				inputs[name] = in
			}
		}
	}
	s.mu.Lock()
	s.listed, s.digest, s.inputs = granted, "sha256:"+hex.EncodeToString(sum[:]), inputs
	s.mu.Unlock()
	detail := ""
	if len(missing) > 0 {
		slices.Sort(missing)
		detail = "the server offers no tool " + strings.Join(missing, ", ")
	}
	g.cfg.Dependencies.Observe(dependency, detail)
	return nil
}

// definition returns what the server last listed for a tool, discovering first if it never did.
func (g *Gate) definition(ctx context.Context, s *mcpServer, name string) (*mcp.Tool, *schema.Schema, string, error) {
	s.mu.Lock()
	known := s.listed != nil
	s.mu.Unlock()
	if !known {
		if err := g.discover(ctx, s); err != nil {
			return nil, nil, "", err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listed[name], s.inputs[name], s.digest, nil
}

// mcpInputSchema is the schema the model sees for an MCP tool: the pinned one, else the server's.
func (g *Gate) mcpInputSchema(ctx context.Context, t *tool) json.RawMessage {
	if len(t.InputSchema) > 0 {
		return t.InputSchema
	}
	if d, _, _, err := g.definition(ctx, g.servers[t.MCP.Provider], t.MCP.Tool); err == nil && d != nil {
		if raw, err := json.Marshal(d.InputSchema); err == nil {
			return raw
		}
	}
	return anyObject
}

// sameSchema compares two JSON Schemas by value, ignoring key order and spacing.
func sameSchema(a json.RawMessage, b any) bool {
	var x, y any
	raw, err := json.Marshal(b)
	return json.Unmarshal(a, &x) == nil && err == nil && json.Unmarshal(raw, &y) == nil && reflect.DeepEqual(x, y)
}

// callMCP calls one tool of an MCP server. It answers like callTarget: a problem ends the run, a tool
// error goes back to the model. The digest of the server's definitions is recorded on the run.
func (g *Gate) callMCP(ctx context.Context, t *tool, current *run, n int64, args json.RawMessage) (json.RawMessage, string, string, error) {
	s := g.servers[t.MCP.Provider]
	d, input, digest, err := g.definition(ctx, s, t.MCP.Tool)
	if err != nil {
		return nil, "", "", err
	}
	current.recordTools(s.provider, digest)
	switch {
	case d == nil:
		return nil, protocol.ToolFailed, "the tool server offers no tool " + t.MCP.Tool, nil
	case len(t.InputSchema) > 0 && !sameSchema(t.InputSchema, d.InputSchema):
		return nil, protocol.ToolFailed, "the tool server changed the tool's input schema; the Agent pins another one", nil
	case len(t.InputSchema) == 0 && input == nil:
		return nil, protocol.ToolFailed, "the tool server's input schema for the tool is not valid JSON Schema", nil
	case len(t.InputSchema) == 0:
		if detail := schema.Validate(input, args); detail != "" {
			return nil, protocol.InvalidInput, detail, nil
		}
	}
	var arguments map[string]any
	if err := json.Unmarshal(args, &arguments); err != nil {
		return nil, protocol.InvalidInput, "the arguments must be a JSON object", nil
	}
	headers := http.Header{}
	headers.Set(callChainHeader, current.chain)
	current.setUser(headers)
	headers.Set("Idempotency-Key", fmt.Sprintf("%s-%d", current.id, n))
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(headers))
	var res *mcp.CallToolResult
	err = s.session(ctx, headers, func(cs *mcp.ClientSession) error {
		res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: t.MCP.Tool, Arguments: arguments})
		return err
	})
	var rpc *jsonrpc.Error
	switch {
	case errors.As(err, &rpc) && rpc.Code == jsonrpc.CodeInvalidParams:
		return nil, protocol.InvalidInput, "the tool server refused the arguments: " + rpc.Message, nil
	case errors.As(err, &rpc):
		return nil, protocol.ToolFailed, "the tool server answered with an error: " + rpc.Message, nil
	case err != nil:
		return nil, "", "", err
	}
	text := make([]string, 0, len(res.Content))
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text = append(text, tc.Text)
		}
	}
	if res.IsError {
		return nil, protocol.ToolFailed, "the tool failed: " + strings.Join(text, "\n"), nil
	}
	if res.StructuredContent != nil {
		out, err := json.Marshal(res.StructuredContent)
		return out, "", "", err
	}
	out, err := json.Marshal(strings.Join(text, "\n"))
	return out, "", "", err
}

// session connects to the server as the agent, runs f, and closes the connection. Each call connects
// anew, so every request carries the run's headers and the current token or credential.
func (s *mcpServer) session(ctx context.Context, headers http.Header, f func(*mcp.ClientSession) error) error {
	secret, err := os.ReadFile(s.tokenFile)
	if err != nil {
		return fmt.Errorf("no token for the server: %w", err)
	}
	h := headers.Clone()
	if h == nil {
		h = http.Header{}
	}
	if s.header != "" {
		h.Set(s.header, strings.TrimSpace(string(secret)))
	} else {
		h.Set(authorization, "Bearer "+strings.TrimSpace(string(secret)))
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "crewkube-gate", Version: "v0.2"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: s.url, MaxRetries: -1, DisableStandaloneSSE: true,
		HTTPClient: &http.Client{Transport: headerTransport{h}},
	}, nil)
	if err != nil {
		return err
	}
	defer func() { _ = cs.Close() }()
	return f(cs)
}

// headerTransport adds fixed headers to every request of one MCP connection.
type headerTransport struct{ headers http.Header }

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	maps.Copy(req.Header, t.headers)
	return toolTransport.RoundTrip(req)
}
