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
// It authenticates callers, runs each call on the runner with a run-scoped
// execution token, and forwards the runner's model calls.
package gate

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/crewkube/crewkube/internal/protocol"
)

// Verifier checks a caller's bearer token. *oidc.IDTokenVerifier implements it.
type Verifier interface {
	Verify(ctx context.Context, rawToken string) (*oidc.IDToken, error)
}

// Config is the gate's configuration for one agent.
type Config struct {
	// AllowedCallers are the token subjects that may call, e.g. system:serviceaccount:<ns>:<name>.
	AllowedCallers []string
	// RunnerURL is the runner's base URL on loopback, e.g. http://127.0.0.1:8081.
	RunnerURL string
	// Models maps a provider name to the base URL its calls are forwarded to.
	Models map[string]*url.URL
	// Timeout bounds one call. MaxBody bounds the request body in bytes.
	Timeout time.Duration
	MaxBody int64
}

// Gate serves the agent's public port and its loopback-only internal port.
type Gate struct {
	cfg      Config
	verifier Verifier
	client   *http.Client

	mu   sync.Mutex
	runs map[string]string // live execution token -> run ID
}

// New returns a gate. The verifier checks the issuer, audience, expiry, and signature of caller tokens.
func New(cfg Config, verifier Verifier) *Gate {
	return &Gate{cfg: cfg, verifier: verifier, client: &http.Client{}, runs: map[string]string{}}
}

// Public returns the handler for the Service port (8080).
func (g *Gate) Public() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/interfaces/{name}/{version}", g.invoke)
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /health/ready", g.runnerHealth("/health/ready"))
	// The kubelet cannot reach the runner's loopback port, so the runner's liveness probe comes through here.
	mux.HandleFunc("GET /health/runner/live", g.runnerHealth("/health/live"))
	return mux
}

// Internal returns the handler for the loopback-only internal port (8082).
func (g *Gate) Internal() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/models/{provider}/{path...}", g.model)
	return mux
}

func (g *Gate) invoke(w http.ResponseWriter, r *http.Request) {
	iface := protocol.Interface{Name: r.PathValue("name"), Version: r.PathValue("version")}
	// shortcut: only the default interface ask/v1 with a fixed schema; interfaces from the Agent come in step 3.
	if iface != (protocol.Interface{Name: "ask", Version: "v1"}) {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "unknown interface or version")
		return
	}
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || raw == "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, "a bearer token is required")
		return
	}
	token, err := g.verifier.Verify(r.Context(), raw)
	if err != nil {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, "the token is not valid for this agent")
		return
	}
	if !slices.Contains(g.cfg.AllowedCallers, token.Subject) {
		protocol.WriteProblem(w, http.StatusForbidden, protocol.Forbidden, "the caller is not allowed")
		return
	}

	var input struct {
		Prompt *string `json:"prompt"`
	}
	body, err := readBody(w, r, g.cfg.MaxBody)
	if err != nil {
		return
	}
	if err := strictUnmarshal(body, &input); err != nil || input.Prompt == nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, `the input must be {"prompt": string}`)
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
	status, out, err := g.execute(ctx, req)
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		protocol.WriteProblem(w, http.StatusGatewayTimeout, protocol.DeadlineExceeded, "the call took longer than its deadline")
		return
	case err != nil:
		protocol.WriteProblem(w, http.StatusInternalServerError, protocol.Internal, "the runner did not answer")
		return
	case status != http.StatusOK:
		writeRunnerProblem(w, status, out)
		return
	}

	var res protocol.ExecuteResponse
	var output struct {
		Text *string `json:"text"`
	}
	if json.Unmarshal(out, &res) != nil || strictUnmarshal(res.Output, &output) != nil || output.Text == nil {
		protocol.WriteProblem(w, http.StatusBadGateway, protocol.InvalidOutput, `the output must be {"text": string}`)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(res.Output)
}

// execute posts one execution to the runner and returns its status and body.
func (g *Gate) execute(ctx context.Context, body []byte) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.RunnerURL+"/v1/execute", bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes(), err
}

// writeRunnerProblem passes on a runner's problem with a known code; anything else becomes Internal.
func writeRunnerProblem(w http.ResponseWriter, status int, body []byte) {
	var p protocol.Problem
	if json.Unmarshal(body, &p) == nil {
		switch p.Code {
		case protocol.InvalidOutput, protocol.ModelUnavailable, protocol.BudgetExceeded,
			protocol.ToolFailed, protocol.DeadlineExceeded: // 0002 §3.2
			protocol.WriteProblem(w, status, p.Code, p.Detail)
			return
		}
	}
	protocol.WriteProblem(w, http.StatusInternalServerError, protocol.Internal, "the runner failed")
}

func (g *Gate) runnerHealth(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, g.cfg.RunnerURL+path, nil)
		resp, err := g.client.Do(req)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}
}

// model forwards a runner's model call unchanged, once its execution token names a live run.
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
	target, ok := g.cfg.Models[r.PathValue("provider")]
	if !ok {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "unknown model provider")
		return
	}
	path := r.PathValue("path")
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Path, pr.Out.URL.RawPath = "/"+path, ""
			pr.SetURL(target)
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

// readBody reads at most limit bytes and answers PayloadTooLarge itself when the body is bigger.
func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	var buf bytes.Buffer
	_, err := buf.ReadFrom(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		if _, tooLarge := errors.AsType[*http.MaxBytesError](err); tooLarge {
			protocol.WriteProblem(w, http.StatusRequestEntityTooLarge, protocol.PayloadTooLarge, "the request body is too large")
		} else {
			protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "the request body could not be read")
		}
		return nil, err
	}
	return buf.Bytes(), nil
}

// strictUnmarshal decodes one JSON object and refuses unknown fields and trailing data.
func strictUnmarshal(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after the JSON value")
	}
	return nil
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	return hex.EncodeToString(b)
}
