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
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// callChainHeader carries the agents (namespace/name) a call has passed through (0001 §6.4, No cycles).
const callChainHeader = "Crewkube-Call-Chain"

// The user context headers (0001 §7.3).
const (
	userHeader       = "Crewkube-User"
	userIssuerHeader = "Crewkube-User-Issuer"
)

// setUser passes the run's user context unchanged to a tool call.
func (r *run) setUser(h http.Header) {
	if r.user != "" {
		h.Set(userHeader, r.user)
	}
	if r.userIssuer != "" {
		h.Set(userIssuerHeader, r.userIssuer)
	}
}

// connectTimeout bounds connecting to a tool's target. A Service without ready endpoints may drop
// connection attempts instead of refusing them; the model should learn of an unavailable peer while
// the call's deadline still leaves it time to adapt (0001 §13, Peer unavailable).
const connectTimeout = 5 * time.Second

// toolTransport is the transport of every tool call.
var toolTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext
	return t
}()

// maxChain bounds the incoming call chain; a longer one is cut, which can only miss a cycle beyond it.
const maxChain = 64

// tool is a configured tool with its compiled schemas.
type tool struct {
	Tool
	input, output *schema.Schema
}

func (g *Gate) compileTools(compiler *schema.Compiler) error {
	g.tools = map[string]*tool{}
	for _, t := range g.cfg.Tools {
		if _, dup := g.tools[t.Name]; dup {
			return fmt.Errorf("gate: tool %s is configured twice", t.Name)
		}
		c := &tool{Tool: t}
		var err error
		// An MCP tool without a pinned schema is validated against the schema its server lists.
		if t.MCP == nil || len(t.InputSchema) > 0 {
			if c.input, err = compiler.Compile("tool/"+t.Name+"/input", t.InputSchema); err != nil {
				return fmt.Errorf("gate: %w", err)
			}
		}
		if len(t.OutputSchema) > 0 {
			if c.output, err = compiler.Compile("tool/"+t.Name+"/output", t.OutputSchema); err != nil {
				return fmt.Errorf("gate: %w", err)
			}
		}
		g.tools[t.Name] = c
	}
	return nil
}

// callChain appends this agent to the incoming chain and reports whether it was already in it.
func (g *Gate) callChain(incoming string) (string, bool) {
	self := g.cfg.Agent.Agent.Namespace + "/" + g.cfg.Agent.Agent.Name
	var chain []string
	for a := range strings.SplitSeq(incoming, ",") {
		if a = strings.TrimSpace(a); a != "" && len(chain) < maxChain {
			chain = append(chain, a)
		}
	}
	return strings.Join(append(chain, self), ","), slices.Contains(chain, self)
}

// listTools lists the tools the model may see (0002 §4.3): every declared tool, or with tool search
// the pinned ones and the two search tools.
func (g *Gate) listTools(w http.ResponseWriter, r *http.Request) {
	current := g.liveRun(w, r)
	if current == nil {
		return
	}
	protocol.WriteJSON(w, http.StatusOK, protocol.ToolList{Tools: g.toolDefinitions(r.Context(), current)})
}

// toolDefinitions are the tools the model may see in a run, in a stable order.
func (g *Gate) toolDefinitions(ctx context.Context, current *run) []protocol.ToolDefinition {
	defs := []protocol.ToolDefinition{}
	for _, t := range g.cfg.Tools {
		if g.shown(t.Name) {
			defs = append(defs, g.modelTool(ctx, current, t))
		}
	}
	if g.cfg.ToolSearch != nil {
		defs = append(defs, searchToolDefinitions...)
	}
	return append(append(defs, g.memoryToolDefinitions()...), g.knowledgeToolDefinitions()...)
}

// modelTool is one declared tool as the model sees it. The description is always the Agent's: a server
// cannot instruct the model through it (0001 §3). An MCP tool's schema is the one its server listed.
func (g *Gate) modelTool(ctx context.Context, current *run, t Tool) protocol.ToolDefinition {
	in := t.InputSchema
	if t.MCP != nil {
		in = g.mcpInputSchema(ctx, g.tools[t.Name])
		s := g.servers[t.MCP.Provider]
		s.mu.Lock()
		current.recordTools(s.provider, s.digest)
		s.mu.Unlock()
	}
	if t.A2A != nil {
		s := g.a2a[t.A2A.Provider]
		s.mu.Lock()
		current.recordTools(s.provider, s.digest)
		s.mu.Unlock()
	}
	return protocol.ToolDefinition{Name: t.Name, Description: t.Description, InputSchema: in}
}

// invokeTool validates, counts, and forwards one tool call (0002 §4.3). What the model can adapt to is a
// 200 answer with an error; what ends the execution is a problem.
// servedTool answers the tools the gate serves itself (tool search, memories, knowledge); tools_call may leave
// the declared tool it names, with its arguments, for invokeTool to call.
func (g *Gate) servedTool(w http.ResponseWriter, r *http.Request, current *run, name *string,
	inv *protocol.ToolInvocation, decoded *bool, answer func(code, detail string)) bool {
	if g.cfg.ToolSearch != nil && (*name == ToolsSearch || *name == ToolsCall) {
		var answered bool
		if *name, answered = g.searchCall(w, r, current, *name, inv, *decoded, answer); answered {
			return true
		}
		*decoded = len(inv.Arguments) > 0
	}
	if m, op := g.memoryTool(*name); m != nil {
		g.memoryCall(w, r, current, m, op, *inv, *decoded, answer)
		return true
	}
	if k := g.knowledgeTool(*name); k != nil {
		g.knowledgeCall(w, r, current, k, *inv, *decoded, answer)
		return true
	}
	return false
}

func (g *Gate) invokeTool(w http.ResponseWriter, r *http.Request) {
	current := g.liveRun(w, r)
	if current == nil {
		return
	}
	answer := func(code, detail string) {
		protocol.WriteJSON(w, http.StatusOK, protocol.ToolAnswer{Error: &protocol.ToolError{Code: code, Detail: detail}})
	}
	name := r.PathValue("name")
	var inv protocol.ToolInvocation
	decoded := json.NewDecoder(io.LimitReader(r.Body, g.cfg.MaxBody)).Decode(&inv) == nil && len(inv.Arguments) > 0
	if g.servedTool(w, r, current, &name, &inv, &decoded, answer) {
		return
	}
	t, ok := g.tools[name]
	if !ok {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "the agent has no tool "+name)
		return
	}
	n := current.toolCalls.Add(1)
	if err := current.budget.take(dimToolCalls); err != nil {
		current.overBudget(w, err)
		return
	}
	if detail := t.checkArguments(decoded, inv.Arguments); detail != "" {
		answer(protocol.InvalidInput, detail)
		return
	}

	if t.Approval != nil {
		if detail := g.awaitApproval(r.Context(), current, t, n, inv.Arguments); detail != "" {
			answer(protocol.ApprovalRejected, detail)
			return
		}
	}
	ctx, cancel := context.WithDeadline(r.Context(), current.deadline)
	defer cancel()
	if t.MCP != nil || t.A2A != nil {
		call, provider := g.callMCP, ""
		if t.A2A != nil {
			call, provider = g.callA2A, t.A2A.Provider
		} else {
			provider = t.MCP.Provider
		}
		started := time.Now()
		body, code, detail, err := call(ctx, t, current, n, inv.Arguments)
		g.recordToolCall(r.Context(), current, toolEntry(t, current, n, started, map[bool]int32{true: 200, false: 0}[err == nil], ""))
		switch {
		case ctx.Err() != nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded):
			protocol.WriteProblem(w, http.StatusGatewayTimeout, protocol.DeadlineExceeded, "the call's deadline passed during a tool call")
		case err != nil:
			g.cfg.Dependencies.Observe("toolprovider/"+provider, "the server did not answer: "+err.Error())
			answer(protocol.ToolFailed, "the tool server did not answer")
		case code != "":
			answer(code, detail)
		default:
			g.toolResult(w, current, t, body, answer)
		}
		return
	}
	var allot map[string]int64
	if t.Peer {
		if err := current.budget.delegate(); err != nil {
			current.overBudget(w, err)
			return
		}
		allot = current.budget.reserve(int64(t.BudgetShare))
	}
	started := time.Now()
	status, body, header, err := g.callTarget(ctx, t, current, n, inv.Arguments, allot)
	if t.Peer {
		report, reported := parseUsed(header.Get(budgetUsedHeader))
		current.budget.settle(allot, report, reported)
	}
	g.recordToolCall(r.Context(), current, toolEntry(t, current, n, started, int32(status), header.Get("Crewkube-Run-Id")))
	dependency := "tool/" + t.Name
	switch {
	case ctx.Err() != nil && errors.Is(context.Cause(ctx), context.DeadlineExceeded):
		protocol.WriteProblem(w, http.StatusGatewayTimeout, protocol.DeadlineExceeded, "the call's deadline passed during a tool call")
		return
	case err != nil:
		g.cfg.Dependencies.Observe(dependency, "the target did not answer: "+err.Error())
		answer(protocol.ToolFailed, "the tool's target did not answer")
		return
	}
	g.cfg.Dependencies.Observe(dependency, failingStatus(status))
	if status < 200 || status > 299 {
		var p protocol.Problem
		_ = json.Unmarshal(body, &p)
		switch {
		case p.Code == protocol.CallCycle:
			current.cycle.Store(true)
			protocol.WriteProblem(w, http.StatusUnprocessableEntity, protocol.CallCycle, "the tool call led back to an agent already in the call chain")
		case t.Peer && p.Code == protocol.BudgetExceeded:
			// A peer that used up its share ends the whole call tree, as the root budget bounds it.
			current.overBudget(w, fmt.Errorf("%w: a peer agent used up its share", errBudget))
		case status == http.StatusForbidden:
			answer(protocol.Forbidden, "the tool's target does not allow this agent")
		case status == http.StatusBadRequest:
			answer(protocol.InvalidInput, "the tool's target refused the arguments: "+p.Detail)
		default:
			answer(protocol.ToolFailed, fmt.Sprintf("the tool's target answered %d %s", status, p.Code))
		}
		return
	}
	g.toolResult(w, current, t, body, answer)
}

// checkArguments answers why the call's arguments are refused, or "".
func (t *tool) checkArguments(decoded bool, args json.RawMessage) string {
	if !decoded {
		return "the request needs arguments"
	}
	if t.input != nil {
		return schema.Validate(t.input, args)
	}
	return ""
}

// searchCall serves tools_search, and turns tools_call into the declared tool it names, whose name it returns
// with inv holding that tool's arguments, so the call is checked and counted like a direct one (0001 §3).
// answered reports that it already answered.
func (g *Gate) searchCall(w http.ResponseWriter, r *http.Request, current *run, name string, inv *protocol.ToolInvocation,
	decoded bool, answer func(code, detail string)) (target string, answered bool) {
	var args struct {
		Query, Name string
		Arguments   json.RawMessage
	}
	if !decoded || json.Unmarshal(inv.Arguments, &args) != nil {
		answer(protocol.InvalidInput, "the arguments do not match the tool's input schema")
		return "", true
	}
	if name == ToolsSearch {
		defs := []protocol.ToolDefinition{}
		for _, t := range g.matchingTools(args.Query) {
			defs = append(defs, g.modelTool(r.Context(), current, t))
		}
		result, _ := json.Marshal(map[string]any{"tools": defs})
		protocol.WriteJSON(w, http.StatusOK, protocol.ToolAnswer{Result: result})
		return "", true
	}
	if _, ok := g.tools[args.Name]; !ok {
		answer(protocol.InvalidInput, fmt.Sprintf("the agent has no tool %q; find tools with %s", args.Name, ToolsSearch))
		return "", true
	}
	inv.Arguments = args.Arguments
	return args.Name, false
}

// toolResult checks a target's answer against the tool's output schema and the run's tool-result
// guardrails, and passes it to the runner.
func (g *Gate) toolResult(w http.ResponseWriter, current *run, t *tool, body []byte, answer func(code, detail string)) {
	if !json.Valid(body) {
		answer(protocol.ToolFailed, "the tool's target did not answer with JSON")
		return
	}
	if t.output != nil {
		if detail := schema.Validate(t.output, body); detail != "" {
			answer(protocol.ToolFailed, "the tool's answer does not match its output schema: "+detail)
			return
		}
	}
	body, blocked := g.guard(current, current.iface, "toolResults", current.toolGuards, body)
	if blocked != "" {
		answer(protocol.GuardrailViolation, "the tool result guardrail "+blocked+" blocked the result")
		return
	}
	if t.output != nil {
		if detail := schema.Validate(t.output, body); detail != "" {
			answer(protocol.GuardrailViolation, "the redacted tool result no longer matches its output schema")
			return
		}
	}
	current.seeArtifacts(artifactRefs(body)...)
	protocol.WriteJSON(w, http.StatusOK, protocol.ToolAnswer{Result: body})
}

// callTarget sends the arguments to the tool's target as the agent: with its token for the target's
// audience, the call chain, an idempotency key per tool call, and the trace context.
func (g *Gate) callTarget(ctx context.Context, t *tool, current *run, n int64, args json.RawMessage,
	allot map[string]int64) (int, []byte, http.Header, error) {
	token, err := os.ReadFile(t.TokenFile)
	if err != nil {
		return 0, nil, http.Header{}, fmt.Errorf("no token for the target: %w", err)
	}
	target, reqBody := t.URL, io.Reader(bytes.NewReader(args))
	if t.Method == http.MethodGet { // the arguments are the query, and there is no body
		q, err := protocol.Query(args)
		if err != nil {
			return 0, nil, http.Header{}, err
		}
		target, reqBody = t.URL+"?"+q, http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, t.Method, target, reqBody)
	if err != nil {
		return 0, nil, http.Header{}, err
	}
	if t.Peer {
		req.Header.Set(budgetHeader, current.budget.childHeader(allot, time.Until(current.deadline)))
	}
	if t.Method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(authorization, "Bearer "+strings.TrimSpace(string(token)))
	req.Header.Set(callChainHeader, current.chain)
	current.setUser(req.Header)
	if t.Peer && current.userToken != "" {
		req.Header.Set(userTokenHeader, current.userToken) // a peer's gate verifies it again; other targets never see it
	}
	req.Header.Set("Idempotency-Key", fmt.Sprintf("%s-%d", current.id, n))
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	resp, err := (&http.Client{Transport: toolTransport}).Do(req)
	if err != nil {
		return 0, nil, http.Header{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, g.cfg.MaxBody+1))
	if err != nil {
		return 0, nil, resp.Header, err
	}
	if int64(len(body)) > g.cfg.MaxBody {
		return resp.StatusCode, nil, resp.Header, errors.New("the answer is larger than the agent's body limit")
	}
	return resp.StatusCode, body, resp.Header, nil
}

// failingStatus says whether a target's answer means the target fails, for the Degraded condition.
func failingStatus(status int) string {
	if status >= http.StatusInternalServerError || status == http.StatusTooManyRequests {
		return fmt.Sprintf("the target answered %d", status)
	}
	return ""
}

// toolEntry is a tool call's timeline entry: target, idempotency key, status, and duration, never payloads.
func toolEntry(t *tool, current *run, n int64, started time.Time, status int32, peerRunID string) crewkubev1beta1.TimelineEntry {
	return crewkubev1beta1.TimelineEntry{Tool: t.Name, IdempotencyKey: fmt.Sprintf("%s-%d", current.id, n),
		Status: status, DurationMs: time.Since(started).Milliseconds(), PeerRunID: peerRunID}
}
