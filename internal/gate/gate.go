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

// Package gate is the CrewKube gate: the agent's only way in and out.
// It authenticates callers, validates input and output against the interface
// schemas, runs each call on the runner with a run-scoped execution token, and
// forwards the runner's model calls (proposal 0002).
package gate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// Verifier checks a caller's bearer token. *oidc.IDTokenVerifier implements it.
type Verifier interface {
	Verify(ctx context.Context, rawToken string) (*oidc.IDToken, error)
}

// Config is the gate's configuration for one agent.
type Config struct {
	// Agent is the effective agent configuration shared with the runner (0002 §2).
	Agent *protocol.AgentConfig
	// Callers are the token subjects that may call each interface, e.g. system:serviceaccount:<ns>:<name>.
	Callers map[protocol.Interface][]string
	// UserCallers are the subjects that may send a user context to each interface (assertsUser, 0001 §7.3).
	UserCallers map[protocol.Interface][]string
	// RequireUser marks the interfaces that reject calls without a user context.
	RequireUser map[protocol.Interface]bool
	// Guardrails of each interface's input and output (0001 §3).
	Guardrails map[protocol.Interface]*crewkubev1alpha1.Guardrails
	// Guards are the guard agents the guardrails call, by GuardKey.
	Guards map[string]Guard
	// PolicyPath is the policy file the gate applies and re-reads (0001 §7.4); empty is none.
	PolicyPath string
	// Limits bound each call's model calls, tokens, and tool calls across its call tree (0001 §6.4);
	// the runner gets what remains of them with every execution.
	Limits *protocol.Limits
	// MaxDelegationDepth bounds the peer levels below this agent; nil means unlimited.
	MaxDelegationDepth *int
	// MaxAgentInvocations bounds the peer calls of the whole call tree below this agent; 0 means unlimited.
	MaxAgentInvocations int
	// MaxCost bounds each call's cost across its call tree in millionths of the currency; 0 means unlimited.
	MaxCost int64
	// Pricing estimates each model answer's cost; nil counts only the cost a model gateway reports.
	Pricing *Pricing
	// Currency names the cluster's currency in the audit line.
	Currency string
	// Memories are the AgentMemories the agent uses; MemoryStore keeps their records.
	Memories []Memory
	// Knowledge are the AgentKnowledges the agent searches; their records are in MemoryStore too.
	Knowledge   []Knowledge
	MemoryStore MemoryStore
	// RunnerURL is the runner's base URL on loopback, e.g. http://127.0.0.1:8081.
	RunnerURL string
	// ModelURL is where calls to the agent's model provider are forwarded.
	ModelURL *url.URL
	// ModelToken is the file with the gate's token for the model gateway, sent with every model
	// call and read each time because the kubelet rotates it; empty for a provider called directly.
	ModelToken string
	// Timeout bounds one call, MaxBody the request body in bytes, Concurrency the calls served at once.
	Timeout     time.Duration
	MaxBody     int64
	Concurrency int
	// Revision is the digest of the agent's effective configuration, recorded in every audit line.
	Revision string
	// Audit receives one line per call (0001 §7.2, Audit); nil means slog.Default().
	Audit *slog.Logger
	// Dependencies receives the outcome of each model call for the Degraded condition; nil reports nothing.
	Dependencies *Dependencies
	// TracesURL is the collector's OTLP/HTTP traces URL that runner spans are forwarded to; "" drops them.
	TracesURL string
	// Tools are the agent's tools (0002 §4.3).
	Tools []Tool
	// ToolSearch, when set, shows the model only the pinned tools and the search tools (0001 §3).
	ToolSearch *ToolSearch
	// Runs stores async runs (0001 §6.2); nil serves every call synchronously.
	Runs RunStore
	// RequireVerifiedUser marks the interfaces that need a verified user token (0001 §7.3).
	RequireVerifiedUser map[protocol.Interface]bool
	// UserIssuers verifies user tokens; nil trusts none.
	UserIssuers *UserIssuers
	// SessionConfigs are the session settings of each session-enabled interface (0001 §6.8).
	SessionConfigs map[protocol.Interface]*SessionConfig
	// Sessions is the store of those interfaces' sessions; nil fails their calls with SessionStoreUnavailable.
	Sessions SessionStore
	// Pod is this replica's Pod name, recorded on the runs it claims.
	Pod string
	// AcceptOnly is a Job mode agent's gate without a runner: it accepts asynchronous runs, which Jobs
	// run, and refuses synchronous calls (0001 §9).
	AcceptOnly bool
	// Artifacts keeps the files runs write (0001 §6.5); nil refuses them with ArtifactStoreUnavailable.
	Artifacts ArtifactStore
	// MaxArtifactBytes bounds one artifact; 0 means DefaultMaxArtifactBytes.
	MaxArtifactBytes int64
	// PresignArtifacts answers downloads with a redirect to a presigned URL of the store.
	PresignArtifacts bool
}

// tracer follows the global tracer provider, which cmd/gate sets up (internal/telemetry).
var tracer = otel.Tracer("crewkube.com/gate")

// authorization is the header that carries bearer tokens.
const authorization = "Authorization"

// unknown is the label value for anything a caller could vary, so callers cannot create series.
const unknown = "unknown"

// modelRoutes are the only provider routes the gate forwards, per protocol (0002 §5).
var modelRoutes = map[string]string{
	protocol.OpenAIChat:        "chat/completions",
	protocol.AnthropicMessages: "v1/messages",
}

type schemas struct {
	input, output *schema.Schema
	state         *schema.Schema     // of an interface with session state
	decision      *protocol.Decision // of a decision interface
	guards        *guards
}

// Gate serves the agent's public port and its loopback-only internal port.
type Gate struct {
	cfg        Config
	verifier   Verifier
	client     *http.Client
	interfaces map[protocol.Interface]schemas
	policy     atomic.Pointer[policy]
	tools      map[string]*tool
	memories   map[string]*memory
	knowledge  map[string]*knowledge
	servers    map[string]*mcpServer // by ToolProvider
	a2a        map[string]*a2aAgent  // by ToolProvider
	metrics    *metrics
	breaker    breaker

	inflight      atomic.Int64
	runnerMax     atomic.Int64 // the runner's maxConcurrency, once its descriptor was read
	runnerStreams atomic.Bool  // the runner declares streaming (0002 §3.5)
	runnerResumes atomic.Bool  // the runner declares checkpoints (0002 §3.6)
	draining      atomic.Bool

	mu   sync.Mutex
	runs map[string]*run // live execution token -> its run

	async  map[string]*run // async runs executing here, by run ID
	wakeup chan struct{}
}

// run is what the gate counts for one live run.
type run struct {
	id       string
	deadline time.Time
	chain    string // the incoming Crewkube-Call-Chain with this agent appended, sent with every tool call
	// user and userIssuer are the trusted user context (0001 §7.3), passed unchanged to every tool call;
	// never sent to the runner, so never in the prompt, and never in telemetry or the audit line.
	user, userIssuer string
	// caller is the calling identity, the partition of caller memories; session the session turn's ID.
	caller, session string
	modelCalls      atomic.Int64
	toolCalls       atomic.Int64
	guardCalls      atomic.Int64 // counted apart from the budget, so the cost of guarding is visible
	cost            atomic.Int64 // this agent's own model cost in millionths, for the audit line
	skillsLoaded    []string
	// cycle is set when a peer refused a tool call as a call cycle; the call then fails with CallCycle.
	cycle atomic.Bool
	// exceeded is set when the run or a peer used up its budget; the call then fails with BudgetExceeded.
	exceeded atomic.Value // string: why
	budget   *budget
	// stored is set for an async run: its timeline is written to the run store as it grows.
	stored *asyncRun
	// history and state are a session turn's earlier turns and session state, sent to the runner.
	history []protocol.Turn
	state   json.RawMessage
	// checkpoint, set when an interrupted async run resumes, goes to the runner's resume route (0002 §3.6).
	checkpoint json.RawMessage
	// onDelta, set for a caller's stream, receives the runner's text deltas (0001 §6.8).
	onDelta func(string)
	// userToken is the verified user token of the call, passed on only to peer agents, which verify it.
	userToken string
	// iface and toolGuards are the run's interface and its tool-result guardrails.
	iface      protocol.Interface
	toolGuards []guard

	mu        sync.Mutex
	toolsSeen map[string]string   // ToolProvider -> digest of the definitions the run saw, for the audit line
	served    string              // the model that answered the last model call (0001 §5)
	guarded   []string            // guardrail decisions, "<point>/<check>:<action>", for the audit line
	readable  map[string]Artifact // the artifacts the run wrote or got in its input or tool results, by URI
}

// recordTools records the digest of a server's tool definitions the run saw; an undiscovered server has none.
func (r *run) recordTools(provider, digest string) {
	if digest == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.toolsSeen == nil {
		r.toolsSeen = map[string]string{}
	}
	r.toolsSeen[provider] = digest
}

// New returns a gate. It compiles every interface's schemas and fails on an invalid one.
// The verifier checks the issuer, audience, expiry, and signature of caller tokens.
func New(cfg Config, verifier Verifier) (*Gate, error) {
	if cfg.Agent == nil || cfg.ModelURL == nil || cfg.Concurrency < 1 {
		return nil, errors.New("gate: agent configuration, model URL, and a concurrency of at least 1 are required")
	}
	g := &Gate{
		cfg: cfg, verifier: verifier, client: &http.Client{},
		interfaces: map[protocol.Interface]schemas{}, metrics: newMetrics(), runs: map[string]*run{},
		async: map[string]*run{}, wakeup: make(chan struct{}, 1), breaker: breaker{now: time.Now},
	}
	g.metrics.gate(g)
	var err error
	if g.memories, err = newMemories(cfg.Memories); err != nil {
		return nil, fmt.Errorf("gate: %w", err)
	}
	if g.knowledge, err = newKnowledge(cfg.Knowledge); err != nil {
		return nil, fmt.Errorf("gate: %w", err)
	}
	if len(cfg.Memories)+len(cfg.Knowledge) > 0 && cfg.MemoryStore == nil {
		return nil, errors.New("gate: memories and knowledge need a memory store")
	}
	if g.cfg.Audit == nil {
		g.cfg.Audit = slog.Default()
	}
	if g.cfg.PolicyPath != "" {
		g.reloadPolicy()
	}
	compiler := schema.NewCompiler()
	for _, ic := range cfg.Agent.Interfaces {
		key := protocol.Interface{Name: ic.Name, Version: ic.Version}
		if _, dup := g.interfaces[key]; dup {
			return nil, fmt.Errorf("gate: interface %s/%s is configured twice", ic.Name, ic.Version)
		}
		in, err := compiler.Compile(ic.Name+"/"+ic.Version+"/input", ic.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("gate: %w", err)
		}
		out, err := compiler.Compile(ic.Name+"/"+ic.Version+"/output", ic.OutputSchema)
		if err != nil {
			return nil, fmt.Errorf("gate: %w", err)
		}
		gs, err := compileGuardrails(cfg.Guardrails[key])
		if err != nil {
			return nil, fmt.Errorf("gate: interface %s/%s: %w", ic.Name, ic.Version, err)
		}
		if gs == nil {
			gs = &guards{}
		}
		var state *schema.Schema
		if ic.Session != nil && len(ic.Session.StateSchema) > 0 {
			if state, err = compiler.Compile(ic.Name+"/"+ic.Version+"/state", ic.Session.StateSchema); err != nil {
				return nil, fmt.Errorf("gate: %w", err)
			}
		}
		g.interfaces[key] = schemas{input: in, output: out, state: state, decision: ic.Decision, guards: gs}
	}
	if err := g.compileTools(compiler); err != nil {
		return nil, err
	}
	g.servers, g.a2a = g.mcpServers(), g.a2aAgents()
	return g, nil
}

// Drain makes readiness fail, for shutdown (0002 §8). Calls in progress continue.
func (g *Gate) Drain() { g.draining.Store(true) }

// Public returns the handler for the Service port (8080).
func (g *Gate) Public() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/interfaces/{name}/{version}", g.invoke)
	mux.HandleFunc("GET /v1/runs", g.listRuns)
	mux.HandleFunc("GET /v1/memory/{name}", g.ownMemory)
	mux.HandleFunc("DELETE /v1/memory/{name}", g.ownMemory)
	mux.HandleFunc("GET /v1/knowledge/{name}", g.editKnowledge)
	mux.HandleFunc("PUT /v1/knowledge/{name}/records/{key}", g.editKnowledge)
	mux.HandleFunc("POST /v1/knowledge/{name}/records", g.editKnowledge)
	mux.HandleFunc("DELETE /v1/knowledge/{name}/records/{key}", g.editKnowledge)
	mux.HandleFunc("GET /v1/runs/{id}", g.getRun)
	mux.HandleFunc("GET /v1/runs/{id}/events", g.runEvents)
	mux.HandleFunc("POST /v1/runs/{op}", g.cancelRun)
	mux.HandleFunc("GET /v1/runs/{id}/artifacts/{name}", g.downloadArtifact)
	mux.HandleFunc("GET /v1/sessions/{id}", g.getSession)
	mux.HandleFunc("DELETE /v1/sessions/{id}", g.deleteSession)
	g.discovery(mux)
	a2aAdapter := &a2aServer{g: g, self: mux}
	mux.Handle("POST /a2a", a2aAdapter.handler())
	mux.HandleFunc("GET /.well-known/agent-card.json", a2aAdapter.card)
	mux.Handle("/mcp", g.mcpAdapter(mux))
	mux.HandleFunc("GET "+protectedResourcePath, g.protectedResource)
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /health/ready", g.ready)
	// The kubelet cannot reach the runner's loopback port, so the runner's liveness probe comes through here.
	mux.HandleFunc("GET /health/runner/live", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(statusOf(g.runnerOK(r.Context(), "/health/live") == nil))
	})
	return mux
}

// Internal returns the handler for the loopback-only internal port (8082).
func (g *Gate) Internal() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/models/{provider}/{path...}", g.model)
	mux.HandleFunc("POST /internal/otlp/v1/traces", g.otlp)
	mux.HandleFunc("GET /internal/tools", g.listTools)
	mux.HandleFunc("POST /internal/tools/{name}/invoke", g.invokeTool)
	mux.HandleFunc("PUT /internal/checkpoints/{runId}", g.saveCheckpoint)
	mux.HandleFunc("PUT /internal/artifacts/{name}", g.putArtifact)
	mux.HandleFunc("GET /internal/artifacts", g.getArtifact)
	mux.Handle("/internal/mcp", g.mcpRoute())
	return mux
}

// Metrics returns the handler for the metrics port (9090).
func (g *Gate) Metrics() http.Handler { return g.metrics.handler() }

func (g *Gate) invoke(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	iface := protocol.Interface{Name: r.PathValue("name"), Version: r.PathValue("version")}
	code, answered := "OK", http.StatusOK
	current := &run{}
	reportUsed := func() {
		if current.budget != nil {
			w.Header().Set(budgetUsedHeader, current.budget.usedHeader())
		}
	}
	var stream *callerStream // set for a caller that asks for a stream
	fail := func(s int, c, detail string) {
		code, answered = c, s
		if stream != nil && stream.started {
			stream.fail(s, c, detail) // the response has begun: the error is the stream's last event
			return
		}
		reportUsed()
		protocol.WriteProblem(w, s, c, detail)
	}
	var subject string
	// The invoke_agent span of the OpenTelemetry GenAI conventions; the runner's spans continue its trace.
	traced, span := tracer.Start(otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header)),
		"invoke_agent "+g.cfg.Agent.Agent.Name, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(
			attribute.String("gen_ai.operation.name", "invoke_agent"),
			attribute.String("gen_ai.agent.name", g.cfg.Agent.Agent.Name),
			attribute.String("crewkube.agent.namespace", g.cfg.Agent.Agent.Namespace),
			attribute.String("crewkube.interface", iface.Name+"/"+iface.Version),
			attribute.String("crewkube.revision", g.cfg.Revision)))
	defer func() {
		took := time.Since(start)
		g.metrics.observe(iface, g.known(iface), code, took)
		g.audit(iface, subject, current, answered, code, took)
		span.SetAttributes(attribute.String("crewkube.run_id", current.id), attribute.Int("http.response.status_code", answered),
			attribute.String("gen_ai.request.model", g.cfg.Agent.Model.Name))
		if served := current.servedModel(); served != "" {
			span.SetAttributes(attribute.String("gen_ai.response.model", served))
		}
		if answered >= http.StatusBadRequest {
			span.SetStatus(codes.Error, code)
			span.SetAttributes(attribute.String("error.type", code))
		}
		span.End()
	}()

	// Every route but /health/* needs an authenticated caller, before anything about the agent is revealed.
	subject, refused := g.authenticate(r)
	if refused != "" {
		fail(http.StatusUnauthorized, protocol.Unauthenticated, refused)
		return
	}
	sc, ok := g.interfaces[iface]
	if !ok {
		fail(http.StatusNotFound, protocol.NotFound, "unknown interface or version")
		return
	}
	if !g.allows(r, iface, subject) {
		fail(http.StatusForbidden, protocol.Forbidden, "the caller is not allowed")
		return
	}
	timeout, status, c, detail := g.admit(r, iface, subject, current)
	if c != "" {
		fail(status, c, detail)
		return
	}

	body, status, c, detail := readBody(w, r, g.cfg.MaxBody)
	if c != "" {
		fail(status, c, detail)
		return
	}
	if detail := schema.Validate(sc.input, body); detail != "" {
		fail(http.StatusBadRequest, protocol.InvalidInput, detail)
		return
	}
	// Input guardrails, before anything is stored or reaches the runner.
	session := g.cfg.SessionConfigs[iface]
	if status, c, detail := g.refuseShape(r, session); c != "" {
		fail(status, c, detail)
		return
	}
	var blocked string
	if body, blocked = g.guard(current, iface, "input", g.guardsOf(iface, sc).input, body); blocked != "" {
		fail(http.StatusUnprocessableEntity, protocol.GuardrailViolation, "the input guardrail "+blocked+" blocked the call")
		return
	}
	if detail := schema.Validate(sc.input, body); detail != "" {
		fail(http.StatusUnprocessableEntity, protocol.GuardrailViolation, "the redacted input no longer matches the input schema")
		return
	}
	if status, c, detail := g.checkInputArtifacts(r.Context(), current, body); c != "" {
		fail(status, c, detail)
		return
	}
	if g.cfg.Runs != nil && preferAsync(r) {
		answered, code = g.accept(w, r, iface, subject, current, body)
		return
	}

	if !g.slot() {
		w.Header().Set("Retry-After", "1")
		fail(http.StatusServiceUnavailable, protocol.Overloaded, "the agent is at its concurrency limit")
		return
	}
	defer g.release()

	var t *turn
	if session != nil {
		if g.cfg.Sessions == nil {
			fail(http.StatusServiceUnavailable, SessionStoreUnavailable, "no session store is configured")
			return
		}
		var c, detail string
		var status int
		// The lease outlives the turn's deadline a little, so a crashed gate frees the session soon after.
		if t, status, c, detail = g.beginTurn(r, iface, session, subject, current, timeout+5*time.Second); c != "" {
			fail(status, c, detail)
			return
		}
		defer t.end()
	}

	current.id = randomHex(16)
	w.Header().Set("Crewkube-Run-Id", current.id)
	if t != nil {
		w.Header().Set(sessionHeader, t.id)
	}
	stream = g.openStream(w, r, iface, sc, current)
	res := g.runOnce(traced, current, iface, sc, body, timeout)
	if res.code != "" {
		if res.retryAfter != "" {
			w.Header().Set("Retry-After", res.retryAfter)
		}
		fail(res.status, res.code, res.detail)
		return
	}
	turns := ""
	if t != nil {
		if status, c, detail := t.commit(traced, current, g.cfg.Revision, body, res.output, res.state); c != "" {
			fail(status, c, detail)
			return
		}
		turns = strconv.Itoa(t.rec.Count)
		g.metrics.sessionTurn(iface, t.rec.Count)
	}
	if stream == nil {
		reportUsed()
	}
	answer(w, stream, turns, res.output)
}

// refuseShape refuses a call this agent cannot answer the way it asks, before any guard runs: an async
// session turn or stream, or a synchronous call to a Job mode agent (0001 §9).
func (g *Gate) refuseShape(r *http.Request, session *SessionConfig) (int, string, string) {
	switch async := preferAsync(r); {
	case session != nil && async:
		// shortcut: session turns are synchronous; async turns need the worker to take the turn lock.
		return http.StatusBadRequest, protocol.InvalidInput, "a session turn is synchronous; send it without Prefer: respond-async"
	case wantsStream(r) && async:
		return http.StatusBadRequest, protocol.InvalidInput, "a stream is synchronous; ask for text/event-stream or Prefer: respond-async"
	case g.cfg.AcceptOnly && !async:
		return http.StatusMethodNotAllowed, protocol.SyncNotSupported,
			"the agent runs each call in a Job of its own: send it with Prefer: respond-async"
	}
	return 0, "", ""
}

// answer writes the output: as the stream's output event, whose id is the session's turn count, or as
// the response body, with the turn count as its ETag.
func answer(w http.ResponseWriter, stream *callerStream, turns string, output []byte) {
	if stream != nil {
		stream.event("output", turns, output)
		return
	}
	if turns != "" {
		w.Header().Set("ETag", `"`+turns+`"`)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(output)
}

// slot takes one of the replica's concurrency slots, if one is free; release gives it back.
func (g *Gate) slot() bool {
	if n := g.inflight.Add(1); n > g.limit() {
		g.inflight.Add(-1)
		return false
	}
	g.metrics.inflight.Inc()
	return true
}

// limit is the replica's concurrency: the Agent's, lowered to the runner's maxConcurrency.
func (g *Gate) limit() int64 {
	limit := int64(g.cfg.Concurrency)
	if m := g.runnerMax.Load(); m > 0 && m < limit {
		limit = m
	}
	return limit
}

func (g *Gate) release() {
	g.inflight.Add(-1)
	g.metrics.inflight.Dec()
}

// result is the outcome of one execution: an output, or a problem. broken marks a runner that did not answer.
type result struct {
	status                   int
	code, detail, retryAfter string
	output, state            json.RawMessage
	broken                   bool
	// notStarted marks a runner that could not be reached at all: it never saw the run.
	notStarted bool
}

// runOnce executes one run on the runner within its deadline and checks the output (0002 §3).
func (g *Gate) runOnce(parent context.Context, current *run, iface protocol.Interface, sc schemas, body []byte,
	timeout time.Duration) result {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	execToken := randomHex(32)
	current.deadline, _ = ctx.Deadline()
	current.iface, current.toolGuards = iface, g.guardsOf(iface, sc).toolResults
	current.seeArtifacts(artifactRefs(body)...)
	g.mu.Lock()
	g.runs[execToken] = current
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.runs, execToken)
		g.mu.Unlock()
	}()

	req, _ := json.Marshal(protocol.ExecuteRequest{
		RunID: current.id, ExecutionToken: execToken, Interface: iface, Input: body, Deadline: current.deadline,
		Limits: current.budget.runnerLimits(), History: current.history, State: current.state,
		Checkpoint: current.checkpoint,
	})
	var resp *http.Response
	var out []byte
	var err error
	if current.onDelta != nil && g.runnerStreams.Load() {
		resp, out, err = g.executeStream(ctx, req, current.onDelta)
	} else {
		path := "/v1/execute"
		if current.checkpoint != nil {
			path = "/v1/executions/resume"
		}
		resp, out, err = g.execute(ctx, path, req)
	}
	switch {
	case current.cycle.Load():
		// A peer refused a tool call as a cycle: the whole call fails, whatever the runner made of it.
		return result{status: http.StatusUnprocessableEntity, code: protocol.CallCycle,
			detail: "a tool call led back to an agent already in the call chain"}
	case current.overBudgetDetail() != "":
		return result{status: http.StatusUnprocessableEntity, code: protocol.BudgetExceeded,
			detail: "the call tree used up its budget: " + current.overBudgetDetail()}
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return result{status: http.StatusGatewayTimeout, code: protocol.DeadlineExceeded, detail: "the call took longer than its deadline"}
	case ctx.Err() != nil:
		return result{status: http.StatusInternalServerError, code: protocol.Internal, detail: "the run was stopped", broken: true}
	case err != nil:
		var dial *net.OpError
		return result{status: http.StatusInternalServerError, code: protocol.Internal, detail: "the runner did not answer", broken: true,
			notStarted: errors.As(err, &dial) && dial.Op == "dial"}
	case resp.StatusCode != http.StatusOK:
		status, c, detail := runnerProblem(resp.StatusCode, out)
		res := result{status: status, code: c, detail: detail}
		if c == protocol.ModelUnavailable {
			res.retryAfter = resp.Header.Get("Retry-After")
		}
		return res
	}

	var res protocol.ExecuteResponse
	if json.Unmarshal(out, &res) != nil || len(res.Output) == 0 {
		return result{status: http.StatusBadGateway, code: protocol.InvalidOutput, detail: "the runner returned no output"}
	}
	if detail := schema.Validate(sc.output, res.Output); detail != "" {
		return result{status: http.StatusBadGateway, code: protocol.InvalidOutput, detail: "the output does not match the interface: " + detail}
	}
	current.skillsLoaded = g.knownSkills(res.SkillsLoaded)
	output := res.Output
	if sc.decision != nil {
		output = g.decide(iface, sc.decision, output)
	}
	output, blocked := g.guard(current, iface, "output", g.guardsOf(iface, sc).output, output)
	if blocked != "" {
		return result{status: http.StatusBadGateway, code: protocol.OutputBlocked, detail: "the output guardrail " + blocked + " blocked the output"}
	}
	if detail := schema.Validate(sc.output, output); detail != "" {
		return result{status: http.StatusBadGateway, code: protocol.OutputBlocked, detail: "the redacted output no longer matches the output schema"}
	}
	if detail := g.checkOutputArtifacts(current, output); detail != "" {
		return result{status: http.StatusBadGateway, code: protocol.InvalidOutput, detail: detail}
	}
	if sc.state != nil {
		// The session state is validated like the output and never reaches the caller (0001 §6.8).
		if len(res.State) > maxState {
			return result{status: http.StatusBadGateway, code: protocol.InvalidOutput, detail: "the session state is larger than 8 KiB"}
		}
		if detail := schema.Validate(sc.state, res.State); detail != "" {
			return result{status: http.StatusBadGateway, code: protocol.InvalidOutput, detail: "the session state does not match stateSchema: " + detail}
		}
		return result{output: output, state: res.State}
	}
	return result{output: output}
}

// audit writes the call's audit line: who called what, when, with which result, never the input or output.
// It is not sampled, unlike telemetry. A refused call has no run ID.
func (g *Gate) audit(iface protocol.Interface, subject string, r *run, status int, code string, took time.Duration) {
	g.cfg.Audit.Info("audit",
		"agent", g.cfg.Agent.Agent.Namespace+"/"+g.cfg.Agent.Agent.Name, "revision", g.cfg.Revision,
		"interface", iface.Name, "version", iface.Version, "caller", subject, "runId", r.id,
		"status", status, "code", code, "durationMs", took.Milliseconds(), "modelCalls", r.modelCalls.Load(),
		"toolCalls", r.toolCalls.Load(), "guardCalls", r.guardCalls.Load(), "skillsLoaded", r.skillsLoaded, "toolDefinitions", r.seenTools(),
		"model", g.cfg.Agent.Model.Name, "servedModel", r.servedModel(), "guardrails", r.guardrailDecisions(),
		"policy", g.currentPolicy().digest, "cost", protocol.FormatAmount(r.cost.Load()), "currency", g.cfg.Currency)
}

// maxModelName bounds a served model name from a provider, which ends up in logs, metrics, and run records.
const maxModelName = 128

func (r *run) setServedModel(name string) {
	if name == "" {
		return
	}
	if len(name) > maxModelName {
		name = name[:maxModelName]
	}
	r.mu.Lock()
	r.served = name
	r.mu.Unlock()
}

func (r *run) guardrailDecisions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.guarded)
}

// guard runs one point's guardrails and records their decisions with the run and in the metrics.
func (g *Gate) guard(r *run, iface protocol.Interface, point string, list []guard, value json.RawMessage) (json.RawMessage, string) {
	out, blocked, decisions := apply(list, value, g.askGuard(r))
	for _, d := range decisions {
		check, action, _ := strings.Cut(d, ":")
		g.metrics.guardrails.WithLabelValues(iface.Name, iface.Version, point, check, action).Inc()
		r.mu.Lock()
		r.guarded = append(r.guarded, point+"/"+d)
		r.mu.Unlock()
	}
	return out, blocked
}

func (r *run) servedModel() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.served
}

func (r *run) seenTools() map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.toolsSeen)
}

// knownSkills keeps the names of the agent's own skills, so the runner cannot write anything else into the audit log.
func (g *Gate) knownSkills(names []string) []string {
	known := []string{}
	for _, name := range names {
		if slices.ContainsFunc(g.cfg.Agent.Skills, func(s protocol.SkillConfig) bool { return s.Name == name }) &&
			!slices.Contains(known, name) {
			known = append(known, name)
		}
	}
	return known
}

// known reports whether iface is configured; metrics label only known interfaces.
func (g *Gate) known(iface protocol.Interface) bool {
	_, ok := g.interfaces[iface]
	return ok
}

// execute posts one execution to the runner and returns its response and body.
func (g *Gate) execute(ctx context.Context, path string, body []byte) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.RunnerURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header)) // 0002 §3.1: traceparent
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(resp.Body)
	return resp, buf.Bytes(), err
}

// runnerProblem passes on the runner codes of 0002 §3.2 with their fixed status; anything else is Internal.
func runnerProblem(status int, body []byte) (int, string, string) {
	var p protocol.Problem
	if json.Unmarshal(body, &p) == nil {
		switch p.Code {
		case protocol.InvalidOutput, protocol.ToolFailed, protocol.ServerToolNotAllowed:
			return http.StatusBadGateway, p.Code, p.Detail
		case protocol.ModelUnavailable:
			return http.StatusServiceUnavailable, p.Code, p.Detail
		case protocol.BudgetExceeded, protocol.CallCycle:
			return http.StatusUnprocessableEntity, p.Code, p.Detail
		case protocol.DeadlineExceeded:
			return http.StatusGatewayTimeout, p.Code, p.Detail
		}
	}
	return http.StatusInternalServerError, protocol.Internal, fmt.Sprintf("the runner failed (%d)", status)
}

// ready reports ready when the gate is not draining, the runner is ready, and its descriptor fits (0002 §6, §7).
func (g *Gate) ready(w http.ResponseWriter, r *http.Request) {
	if g.draining.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if g.cfg.AcceptOnly { // no runner: the Jobs run it
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := g.runnerOK(r.Context(), "/health/ready"); err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(statusOf(g.checkDescriptor(r.Context()) == nil))
}

// checkDescriptor reads the runner's capability descriptor and checks it against the agent.
func (g *Gate) checkDescriptor(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, g.cfg.RunnerURL+"/v1/capabilities", nil)
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var d protocol.Capabilities
	if err := json.NewDecoder(resp.Body).Decode(&d); err != nil {
		return err
	}
	switch {
	case d.Contract != protocol.ContractVersion && d.Contract != protocol.PreviousContractVersion:
		return fmt.Errorf("runner implements contract %q, the gate %q or %q",
			d.Contract, protocol.ContractVersion, protocol.PreviousContractVersion)
	case !protocol.Speaks(d.Protocols, g.cfg.Agent.Model.Protocol):
		return fmt.Errorf("runner does not speak %s", g.cfg.Agent.Model.Protocol)
	case d.MaxConcurrency < 1:
		return errors.New("runner declares no concurrency")
	}
	// A capability the Agent needs and the runner lacks keeps the gate not ready (0002 §6), reported on the Agent.
	missing := missingCapabilities(g.cfg.Agent, d.Capabilities)
	g.cfg.Dependencies.Observe("runner", missing)
	if missing != "" {
		return errors.New(missing)
	}
	g.runnerMax.Store(int64(d.MaxConcurrency))
	g.runnerStreams.Store(slices.Contains(d.Capabilities, protocol.Streaming))
	g.runnerResumes.Store(slices.Contains(d.Capabilities, protocol.Checkpoints))
	return nil
}

// missingCapabilities describes the capabilities the agent needs that the runner does not declare (0002 §6):
// history for an interface with a session, tokenProbabilities for minConfidence. Empty when none is missing.
func missingCapabilities(agent *protocol.AgentConfig, have []string) string {
	var missing []string
	for _, iface := range agent.Interfaces {
		need := ""
		switch {
		case iface.Session != nil:
			need = protocol.History
		case iface.Decision != nil && iface.Decision.MinConfidence != nil:
			need = protocol.TokenProbabilities
		}
		if need != "" && !slices.Contains(have, need) {
			missing = append(missing, fmt.Sprintf("%s (interface %s/%s)", need, iface.Name, iface.Version))
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return "UnsupportedCapability: the runner lacks " + strings.Join(missing, ", ")
}

func (g *Gate) runnerOK(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, g.cfg.RunnerURL+path, nil)
	resp, err := g.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("runner %s: %d", path, resp.StatusCode)
	}
	return nil
}

func statusOf(ok bool) int {
	if ok {
		return http.StatusOK
	}
	return http.StatusServiceUnavailable
}

// liveRun returns the run of the request's execution token, or answers Unauthenticated (0002 §4.1).
// The runner's SDK sends the token where it sends its API key.
func (g *Gate) liveRun(w http.ResponseWriter, r *http.Request) *run {
	raw, _ := strings.CutPrefix(r.Header.Get(authorization), "Bearer ")
	if raw == "" {
		raw = r.Header.Get("X-Api-Key")
	}
	g.mu.Lock()
	current, live := g.runs[raw]
	g.mu.Unlock()
	if raw == "" || !live {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, "a live execution token is required")
		return nil
	}
	return current
}

// model forwards a runner's model call unchanged, once its execution token names a live run
// and the route is one the protocol allows (0002 §4.2, §5).
func (g *Gate) model(w http.ResponseWriter, r *http.Request) {
	current := g.liveRun(w, r)
	if current == nil {
		return
	}
	current.modelCalls.Add(1)
	path := r.PathValue("path")
	proto := g.cfg.Agent.Model.Protocol
	responses := proto == protocol.OpenAIChat && path == protocol.ResponsesRoute
	if r.PathValue("provider") != g.cfg.Agent.Model.Provider || r.Method != http.MethodPost ||
		path != modelRoutes[proto] && !responses {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "unknown model provider or route")
		return
	}
	if !g.checkServerTools(w, r) {
		return
	}
	if ok, wait := g.breaker.allow(); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.ModelUnavailable,
			"the model provider keeps failing; calls fail fast until it recovers")
		return
	}
	for _, dim := range []string{dimTokens, dimCost} {
		if err := current.budget.check(dim); err != nil {
			current.overBudget(w, err)
			return
		}
	}
	if err := current.budget.take(dimModelCalls); err != nil {
		current.overBudget(w, err)
		return
	}
	var gatewayToken string
	if g.cfg.ModelToken != "" {
		data, err := os.ReadFile(g.cfg.ModelToken)
		if err != nil {
			slog.Warn("model call failed: no model gateway token", "error", err)
			g.cfg.Dependencies.Observe(g.modelDependency(), "the model gateway token is unavailable")
			protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.ModelUnavailable, "the gate's model gateway token is unavailable")
			return
		}
		gatewayToken = strings.TrimSpace(string(data))
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Path, pr.Out.URL.RawPath = "/"+path, ""
			pr.SetURL(g.cfg.ModelURL)
			// The execution token never leaves the Pod.
			for _, h := range []string{authorization, "X-Api-Key", "Api-Key"} {
				pr.Out.Header.Del(h)
			}
			if gatewayToken != "" {
				pr.Out.Header.Set(authorization, "Bearer "+gatewayToken)
			}
			// Agent identity for a gateway's logs and quotas (0001 §5); the runner's traceparent passes on.
			pr.Out.Header.Set("Crewkube-Agent", g.cfg.Agent.Agent.Namespace+"/"+g.cfg.Agent.Agent.Name)
			pr.Out.Header.Set("Crewkube-Run-Id", current.id)
			if !current.deadline.IsZero() {
				// The remaining deadline, so a gateway with its own retries and fallback never works past it.
				pr.Out.Header.Set(budgetHeader, fmt.Sprintf("duration=%dms", max(time.Until(current.deadline).Milliseconds(), 0)))
			}
			if current.user != "" {
				// A run for a user must not leave its prompts in a provider's or gateway's cache.
				pr.Out.Header.Set("Cache-Control", "no-store")
			}
		},
		Transport:     retry429{base: http.DefaultTransport, deadline: current.deadline, retried: g.metrics.modelRetries.Inc},
		FlushInterval: -1, // pass streamed answers on as they arrive
		ModifyResponse: func(resp *http.Response) error {
			failed := resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests
			g.recordModel(!failed, "the model provider answered "+resp.Status)
			if err := g.countTokens(resp, current); err != nil {
				return err
			}
			if resp.StatusCode == http.StatusOK {
				served := current.servedModel()
				if served == "" {
					served = unknown // a streamed answer: its model is known only once it has passed
				}
				g.metrics.modelAnswers.WithLabelValues(g.cfg.Agent.Model.Name, served).Inc()
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			slog.Warn("model call failed", "url", g.cfg.ModelURL, "error", err)
			if r.Context().Err() == nil { // a run that ended is no fault of the model
				g.recordModel(false, "the model provider did not answer: "+err.Error())
			}
			protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.ModelUnavailable, "the model provider did not answer")
		},
	}
	proxy.ServeHTTP(w, r)
}

// modelDependency names the agent's model in Degraded reports.
func (g *Gate) modelDependency() string { return "model/" + g.cfg.Agent.Model.Provider }

// maxSpanBatch bounds one forwarded OTLP request.
const maxSpanBatch = 4 << 20

// otlp forwards the runner's OTLP/HTTP spans to the collector unchanged (0002 §9). The route is on the
// loopback-only port; it needs no execution token, because an exporter batches spans of many runs.
func (g *Gate) otlp(w http.ResponseWriter, r *http.Request) {
	body, status, c, detail := readBody(w, r, maxSpanBatch)
	if c != "" {
		protocol.WriteProblem(w, status, c, detail)
		return
	}
	if g.cfg.TracesURL == "" {
		w.WriteHeader(http.StatusOK) // no collector: the spans are dropped, as an unconfigured exporter would
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, g.cfg.TracesURL, bytes.NewReader(body))
	if err != nil {
		protocol.WriteProblem(w, http.StatusInternalServerError, protocol.Internal, "invalid collector URL")
		return
	}
	for _, h := range []string{"Content-Type", "Content-Encoding"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := g.client.Do(req)
	if err != nil {
		slog.Warn("cannot forward spans", "error", err)
		protocol.WriteProblem(w, http.StatusBadGateway, protocol.Internal, "the collector did not answer")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// readBody reads at most limit bytes; on failure it returns the problem to answer.
func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, int, string, string) {
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(http.MaxBytesReader(w, r.Body, limit)); err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			return nil, http.StatusRequestEntityTooLarge, protocol.PayloadTooLarge, "the request body is too large"
		}
		return nil, http.StatusBadRequest, protocol.InvalidInput, "the request body could not be read"
	}
	return buf.Bytes(), 0, "", ""
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	return hex.EncodeToString(b)
}

// admit applies the caller's headers to the run: the user context (0001 §7.3), the call chain, and the
// budget (§6.4). It answers the call's timeout, or the problem that refuses it.
func (g *Gate) admit(r *http.Request, iface protocol.Interface, subject string, current *run) (time.Duration, int, string, string) {
	if why := g.currentPolicy().Suspended; why != "" {
		return 0, http.StatusServiceUnavailable, protocol.PolicyViolation, "the agent is suspended: " + why
	}
	var status int
	var c, detail string
	current.caller = subject
	if current.user, current.userIssuer, current.userToken, status, c, detail = g.requestUser(r); c != "" {
		return 0, status, c, detail
	}
	// A verified token proves the user itself, as does an issuer caller's own token; a user named only in
	// headers needs a caller trusted to assert it.
	verified := current.userToken != "" || strings.HasPrefix(subject, issuerPrefix)
	switch {
	case !verified && g.cfg.RequireVerifiedUser[iface]:
		return 0, http.StatusBadRequest, protocol.UserContextRequired, "the interface needs a verified user token in " + userTokenHeader
	case !verified && (current.user != "" || current.userIssuer != "") && !slices.Contains(g.cfg.UserCallers[iface], subject):
		return 0, http.StatusForbidden, protocol.Forbidden, "the caller may not assert a user context"
	case current.user == "" && current.userIssuer != "":
		return 0, http.StatusBadRequest, protocol.InvalidInput, userIssuerHeader + " needs " + userHeader
	case current.user == "" && g.cfg.RequireUser[iface]:
		return 0, http.StatusBadRequest, protocol.UserContextRequired, "the interface needs a user context in " + userHeader
	}
	if _, err := url.PathUnescape(current.user); err != nil {
		return 0, http.StatusBadRequest, protocol.InvalidInput, userHeader + " must be percent-encoded UTF-8"
	}
	chain, cycle := g.callChain(r.Header.Get(callChainHeader))
	if cycle {
		return 0, http.StatusUnprocessableEntity, protocol.CallCycle, "this agent is already in the call chain"
	}
	current.chain = chain
	in, err := parseBudget(r.Header.Get(budgetHeader))
	if err != nil {
		return 0, http.StatusBadRequest, protocol.InvalidInput, err.Error()
	}
	current.budget = g.newRunBudget(in)
	switch {
	case in.duration == 0:
		return 0, http.StatusUnprocessableEntity, protocol.BudgetExceeded, "the caller's budget has no time left"
	case in.duration > 0:
		return min(g.timeout(), in.duration), 0, "", ""
	}
	return g.timeout(), 0, "", ""
}

// maxGuardAnswer bounds a guard's answer, and maxGuardReason the reason passed on in a problem or tool error.
const (
	maxGuardAnswer = 64 << 10
	maxGuardReason = 256
)

// askGuard calls guard agents with a value as their input (0001 §3). A guard that cannot be reached or
// does not answer {allow, reason} blocks: a guardrail fails closed.
func (g *Gate) askGuard(current *run) askGuard {
	return func(target string, value json.RawMessage) (bool, string) {
		current.guardCalls.Add(1)
		guard, ok := g.guardTarget(target)
		if !ok {
			return false, "the guard is not configured"
		}
		token, err := os.ReadFile(guard.TokenFile)
		if err != nil {
			return false, "no token for the guard"
		}
		ctx, cancel := context.WithTimeout(context.Background(), g.cfg.Timeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, guard.URL, bytes.NewReader(value))
		if err != nil {
			return false, "the guard's address is invalid"
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(authorization, "Bearer "+strings.TrimSpace(string(token)))
		if current.chain != "" {
			req.Header.Set(callChainHeader, current.chain)
		}
		otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
		resp, err := (&http.Client{Transport: toolTransport}).Do(req)
		if err != nil {
			return false, "the guard did not answer"
		}
		defer func() { _ = resp.Body.Close() }()
		var verdict struct {
			Allow  *bool  `json:"allow"`
			Reason string `json:"reason"`
		}
		if resp.StatusCode != http.StatusOK {
			return false, fmt.Sprintf("the guard answered %d", resp.StatusCode)
		}
		if json.NewDecoder(io.LimitReader(resp.Body, maxGuardAnswer)).Decode(&verdict) != nil || verdict.Allow == nil {
			return false, "the guard's answer has no allow"
		}
		reason := verdict.Reason
		if len(reason) > maxGuardReason {
			reason = strings.ToValidUTF8(reason[:maxGuardReason], "")
		}
		return *verdict.Allow, reason
	}
}
