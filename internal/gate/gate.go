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
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/crewkube/crewkube/internal/protocol"
)

// Verifier checks a caller's bearer token. *oidc.IDTokenVerifier implements it.
type Verifier interface {
	Verify(ctx context.Context, rawToken string) (*oidc.IDToken, error)
}

// Config is the gate's configuration for one agent.
type Config struct {
	// Agent is the effective agent configuration shared with the runner (0002 §2).
	Agent *protocol.AgentConfig
	// AllowedCallers are the token subjects that may call, e.g. system:serviceaccount:<ns>:<name>.
	AllowedCallers []string
	// RunnerURL is the runner's base URL on loopback, e.g. http://127.0.0.1:8081.
	RunnerURL string
	// ModelURL is where calls to the agent's model provider are forwarded.
	ModelURL *url.URL
	// Timeout bounds one call, MaxBody the request body in bytes, Concurrency the calls served at once.
	Timeout     time.Duration
	MaxBody     int64
	Concurrency int
}

// modelRoutes are the only provider routes the gate forwards, per protocol (0002 §5).
var modelRoutes = map[string]string{
	protocol.OpenAIChat:        "chat/completions",
	protocol.AnthropicMessages: "v1/messages",
}

type schemas struct {
	input, output *jsonschema.Schema
}

// Gate serves the agent's public port and its loopback-only internal port.
type Gate struct {
	cfg        Config
	verifier   Verifier
	client     *http.Client
	interfaces map[protocol.Interface]schemas
	metrics    *metrics

	inflight  atomic.Int64
	runnerMax atomic.Int64 // the runner's maxConcurrency, once its descriptor was read
	draining  atomic.Bool

	mu   sync.Mutex
	runs map[string]string // live execution token -> run ID
}

// New returns a gate. It compiles every interface's schemas and fails on an invalid one.
// The verifier checks the issuer, audience, expiry, and signature of caller tokens.
func New(cfg Config, verifier Verifier) (*Gate, error) {
	if cfg.Agent == nil || cfg.ModelURL == nil || cfg.Concurrency < 1 {
		return nil, errors.New("gate: agent configuration, model URL, and a concurrency of at least 1 are required")
	}
	g := &Gate{
		cfg: cfg, verifier: verifier, client: &http.Client{},
		interfaces: map[protocol.Interface]schemas{}, metrics: newMetrics(), runs: map[string]string{},
	}
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	for _, ic := range cfg.Agent.Interfaces {
		key := protocol.Interface{Name: ic.Name, Version: ic.Version}
		if _, dup := g.interfaces[key]; dup {
			return nil, fmt.Errorf("gate: interface %s/%s is configured twice", ic.Name, ic.Version)
		}
		in, err := compile(compiler, ic.Name+"/"+ic.Version+"/input", ic.InputSchema)
		if err != nil {
			return nil, err
		}
		out, err := compile(compiler, ic.Name+"/"+ic.Version+"/output", ic.OutputSchema)
		if err != nil {
			return nil, err
		}
		g.interfaces[key] = schemas{input: in, output: out}
	}
	return g, nil
}

func compile(c *jsonschema.Compiler, name string, raw json.RawMessage) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("gate: schema %s is not JSON: %w", name, err)
	}
	loc := "urn:crewkube:" + name
	if err := c.AddResource(loc, doc); err != nil {
		return nil, fmt.Errorf("gate: schema %s: %w", name, err)
	}
	s, err := c.Compile(loc)
	if err != nil {
		return nil, fmt.Errorf("gate: schema %s: %w", name, err)
	}
	return s, nil
}

// Drain makes readiness fail, for shutdown (0002 §8). Calls in progress continue.
func (g *Gate) Drain() { g.draining.Store(true) }

// Public returns the handler for the Service port (8080).
func (g *Gate) Public() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/interfaces/{name}/{version}", g.invoke)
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
	return mux
}

// Metrics returns the handler for the metrics port (9090).
func (g *Gate) Metrics() http.Handler { return g.metrics.handler() }

func (g *Gate) invoke(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	iface := protocol.Interface{Name: r.PathValue("name"), Version: r.PathValue("version")}
	code := "OK"
	fail := func(status int, c, detail string) {
		code = c
		protocol.WriteProblem(w, status, c, detail)
	}
	defer func() { g.metrics.observe(iface, g.known(iface), code, time.Since(start)) }()

	// Every route but /health/* needs an authenticated caller, before anything about the agent is revealed.
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || raw == "" {
		fail(http.StatusUnauthorized, protocol.Unauthenticated, "a bearer token is required")
		return
	}
	token, err := g.verifier.Verify(r.Context(), raw)
	if err != nil {
		fail(http.StatusUnauthorized, protocol.Unauthenticated, "the token is not valid for this agent")
		return
	}
	if !slices.Contains(g.cfg.AllowedCallers, token.Subject) {
		fail(http.StatusForbidden, protocol.Forbidden, "the caller is not allowed")
		return
	}
	sc, ok := g.interfaces[iface]
	if !ok {
		fail(http.StatusNotFound, protocol.NotFound, "unknown interface or version")
		return
	}

	limit := int64(g.cfg.Concurrency)
	if m := g.runnerMax.Load(); m > 0 && m < limit {
		limit = m
	}
	if n := g.inflight.Add(1); n > limit {
		g.inflight.Add(-1)
		w.Header().Set("Retry-After", "1")
		fail(http.StatusServiceUnavailable, protocol.Overloaded, "the agent is at its concurrency limit")
		return
	}
	defer g.inflight.Add(-1)
	g.metrics.inflight.Inc()
	defer g.metrics.inflight.Dec()

	body, status, c, detail := readBody(w, r, g.cfg.MaxBody)
	if c != "" {
		fail(status, c, detail)
		return
	}
	if detail := validate(sc.input, body); detail != "" {
		fail(http.StatusBadRequest, protocol.InvalidInput, detail)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), g.cfg.Timeout)
	defer cancel()
	runID, execToken := randomHex(16), randomHex(32)
	g.mu.Lock()
	g.runs[execToken] = runID
	g.mu.Unlock()
	defer func() {
		g.mu.Lock()
		delete(g.runs, execToken)
		g.mu.Unlock()
	}()
	w.Header().Set("Crewkube-Run-Id", runID)

	deadline, _ := ctx.Deadline()
	req, _ := json.Marshal(protocol.ExecuteRequest{
		RunID: runID, ExecutionToken: execToken, Interface: iface, Input: body, Deadline: deadline,
	})
	resp, out, err := g.execute(ctx, req)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		fail(http.StatusGatewayTimeout, protocol.DeadlineExceeded, "the call took longer than its deadline")
		return
	case err != nil:
		fail(http.StatusInternalServerError, protocol.Internal, "the runner did not answer")
		return
	case resp.StatusCode != http.StatusOK:
		status, c, detail := runnerProblem(resp.StatusCode, out)
		if ra := resp.Header.Get("Retry-After"); ra != "" && c == protocol.ModelUnavailable {
			w.Header().Set("Retry-After", ra)
		}
		fail(status, c, detail)
		return
	}

	var res protocol.ExecuteResponse
	if json.Unmarshal(out, &res) != nil || len(res.Output) == 0 {
		fail(http.StatusBadGateway, protocol.InvalidOutput, "the runner returned no output")
		return
	}
	if detail := validate(sc.output, res.Output); detail != "" {
		fail(http.StatusBadGateway, protocol.InvalidOutput, "the output does not match the interface: "+detail)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(res.Output)
}

// known reports whether iface is configured; metrics label only known interfaces.
func (g *Gate) known(iface protocol.Interface) bool {
	_, ok := g.interfaces[iface]
	return ok
}

// execute posts one execution to the runner and returns its response and body.
func (g *Gate) execute(ctx context.Context, body []byte) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.RunnerURL+"/v1/execute", bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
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
		case protocol.InvalidOutput, protocol.ToolFailed:
			return http.StatusBadGateway, p.Code, p.Detail
		case protocol.ModelUnavailable:
			return http.StatusServiceUnavailable, p.Code, p.Detail
		case protocol.BudgetExceeded:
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
	case d.Contract != protocol.ContractVersion:
		return fmt.Errorf("runner implements contract %q, the gate %q", d.Contract, protocol.ContractVersion)
	case !slices.Contains(d.Protocols, g.cfg.Agent.Model.Protocol):
		return fmt.Errorf("runner does not speak %s", g.cfg.Agent.Model.Protocol)
	case d.MaxConcurrency < 1:
		return errors.New("runner declares no concurrency")
	}
	g.runnerMax.Store(int64(d.MaxConcurrency))
	return nil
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

// model forwards a runner's model call unchanged, once its execution token names a live run
// and the route is one the protocol allows (0002 §4.2, §5).
func (g *Gate) model(w http.ResponseWriter, r *http.Request) {
	// The runner's SDK sends the token where it sends its API key (0002 §4.1).
	raw, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if raw == "" {
		raw = r.Header.Get("X-Api-Key")
	}
	g.mu.Lock()
	_, live := g.runs[raw]
	g.mu.Unlock()
	if raw == "" || !live {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, "a live execution token is required")
		return
	}
	path := r.PathValue("path")
	if r.PathValue("provider") != g.cfg.Agent.Model.Provider || r.Method != http.MethodPost ||
		path != modelRoutes[g.cfg.Agent.Model.Protocol] {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "unknown model provider or route")
		return
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Path, pr.Out.URL.RawPath = "/"+path, ""
			pr.SetURL(g.cfg.ModelURL)
			// The execution token never leaves the Pod.
			for _, h := range []string{"Authorization", "X-Api-Key", "Api-Key"} {
				pr.Out.Header.Del(h)
			}
		},
		FlushInterval: -1, // pass streamed answers on as they arrive
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.ModelUnavailable, "the model provider did not answer")
		},
	}
	proxy.ServeHTTP(w, r)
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

// validate checks one JSON document against a schema and returns what is wrong, or "".
func validate(s *jsonschema.Schema, data []byte) string {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "not JSON"
	}
	if dec.More() {
		return "more than one JSON value"
	}
	err := s.Validate(v)
	if err == nil {
		return ""
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return err.Error()
	}
	var problems []string
	for _, u := range leaves(ve.BasicOutput()) {
		problems = append(problems, fmt.Sprintf("at '%s': %s", u.InstanceLocation, u.Error))
	}
	return strings.Join(problems, "; ")
}

// leaves returns the output units that carry an error and have no more specific causes.
func leaves(u *jsonschema.OutputUnit) []jsonschema.OutputUnit {
	var out []jsonschema.OutputUnit
	for _, e := range u.Errors {
		if e.Error != nil && !strings.HasPrefix(e.Error.String(), "validation failed") {
			out = append(out, e)
		}
	}
	return out
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	return hex.EncodeToString(b)
}
