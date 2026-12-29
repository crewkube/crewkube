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

// Command codex is an example custom runner (not a CrewKube component): it runs OpenAI's Codex CLI
// (`codex exec`) for each execution, so a coding agent runs as a CrewKube agent. Codex speaks the
// Responses API to the gate's model route and reaches the Agent's tools over the gate's tool route
// over MCP. A loopback proxy per execution stands between Codex and the gate: it adds the execution
// token (Codex never sees it), applies the model settings, and ends the execution with the gate's
// problem when a model or tool call is refused for good (0002 §4.2, §4.4).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
)

// contract is the runtime contract version this runner implements (0002).
const contract = "1.0"

// endingCodes are the problems of the gate that end an execution, whatever the model makes of them
// (0002 §4.2, §4.3), as nano ends it.
var endingCodes = []string{protocol.BudgetExceeded, protocol.CallCycle, protocol.ServerToolNotAllowed}

type runner struct {
	cfg      *protocol.AgentConfig
	codex    string // the Codex CLI binary
	sandbox  string // the --sandbox mode; the Pod and its RuntimeClass are the isolation
	parallel chan struct{}
	log      *slog.Logger
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8081", "loopback address of the runner protocol")
	path := os.Getenv("CREWKUBE_AGENT_CONFIG") // set by the contract suite's command mode
	if path == "" {
		path = protocol.AgentConfigPath
	}
	config := flag.String("config", path, "agent configuration (0002 §2)")
	codex := flag.String("codex", "codex", "the Codex CLI binary")
	sandbox := flag.String("sandbox", "danger-full-access", "Codex's sandbox mode; the Pod is the sandbox")
	concurrency := flag.Int("concurrency", 2, "executions at once, each one Codex process")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := protocol.ReadAgentConfig(*config)
	if err != nil {
		log.Error("invalid agent configuration", "error", err)
		os.Exit(1)
	}
	if cfg.Model.Protocol != protocol.OpenAIChat {
		log.Error("Codex speaks the Responses API only: the ModelProvider must be OpenAI-compatible")
		os.Exit(1)
	}
	r := &runner{cfg: cfg, codex: *codex, sandbox: *sandbox, parallel: make(chan struct{}, *concurrency), log: log}
	s := &http.Server{Addr: *listen, Handler: r.handler(), ReadHeaderTimeout: 10 * time.Second}
	log.Info("codex runner started", "agent", cfg.Agent.Namespace+"/"+cfg.Agent.Name, "listen", *listen)
	if err := s.ListenAndServe(); err != nil {
		log.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func (r *runner) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /health/ready", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.Capabilities{Contract: contract, Harness: "codex", Version: "1",
			Protocols: []string{protocol.OpenAIResponses}, MaxConcurrency: cap(r.parallel), Capabilities: []string{}})
	})
	mux.HandleFunc("POST /v1/execute", r.execute)
	return mux
}

func (r *runner) execute(w http.ResponseWriter, req *http.Request) {
	var ex protocol.ExecuteRequest
	if err := json.NewDecoder(req.Body).Decode(&ex); err != nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "not an execute request")
		return
	}
	var iface *protocol.InterfaceConfig
	for i, in := range r.cfg.Interfaces {
		if in.Name == ex.Interface.Name && in.Version == ex.Interface.Version {
			iface = &r.cfg.Interfaces[i]
		}
	}
	if iface == nil {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "unknown interface")
		return
	}
	select {
	case r.parallel <- struct{}{}:
		defer func() { <-r.parallel }()
	case <-req.Context().Done():
		return
	}
	ctx, cancel := context.WithDeadline(req.Context(), ex.Deadline)
	defer cancel()
	out, p := r.run(ctx, cancel, &ex, iface)
	if p != nil {
		protocol.WriteProblem(w, p.Status, p.Code, p.Detail)
		return
	}
	protocol.WriteJSON(w, http.StatusOK, protocol.ExecuteResponse{Output: out})
}

// run runs Codex once in a fresh directory under the workspace, behind its own proxy to the gate.
func (r *runner) run(ctx context.Context, cancel context.CancelFunc, ex *protocol.ExecuteRequest,
	iface *protocol.InterfaceConfig) (json.RawMessage, *protocol.Problem) {
	dir, err := os.MkdirTemp(workspace(), "run-")
	if err != nil {
		return nil, internal("no workspace: " + err.Error())
	}
	defer func() { _ = os.RemoveAll(dir) }()
	home, work := filepath.Join(dir, "home"), filepath.Join(dir, "work")
	for _, d := range []string{home, work} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return nil, internal(err.Error())
		}
	}

	px, err := r.startProxy(ex.ExecutionToken, cancel)
	if err != nil {
		return nil, internal("no proxy: " + err.Error())
	}
	defer px.close()
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(r.codexConfig(px.url, iface)), 0o600); err != nil {
		return nil, internal(err.Error())
	}
	text := isText(iface.OutputSchema)
	last := filepath.Join(dir, "last-message")
	args := []string{"exec", "--skip-git-repo-check", "--ephemeral", "--web-search", "disabled", "--color", "never",
		"--sandbox", r.sandbox, "-C", work, "-o", last}
	if !text {
		schema := filepath.Join(dir, "output-schema.json")
		if err := os.WriteFile(schema, iface.OutputSchema, 0o600); err != nil {
			return nil, internal(err.Error())
		}
		args = append(args, "--output-schema", schema)
	}
	cmd := exec.CommandContext(ctx, r.codex, append(args, userPrompt(ex.Input))...)
	// The Pod's root filesystem is read-only: home and temporary files live in the run's directory.
	cmd.Env = []string{"CODEX_HOME=" + home, "HOME=" + home, "TMPDIR=" + dir, "PATH=" + os.Getenv("PATH"),
		"CREWKUBE_PROXY_KEY=unused"}
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	runErr := cmd.Run()

	if p := px.ending(); p != nil {
		return nil, p
	}
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return nil, problem(http.StatusGatewayTimeout, protocol.DeadlineExceeded, "the run took longer than its deadline")
	case ctx.Err() != nil:
		return nil, internal("cancelled")
	case px.modelFailed():
		return nil, problem(http.StatusServiceUnavailable, protocol.ModelUnavailable, "the model did not answer")
	case runErr != nil:
		r.log.Warn("codex failed", "runId", ex.RunID, "error", runErr, "output", tail(logs.String()))
		return nil, internal("codex failed: " + runErr.Error())
	}
	answer, err := os.ReadFile(last)
	if err != nil {
		return nil, internal("codex wrote no final message")
	}
	if text {
		b, _ := json.Marshal(map[string]string{"text": strings.TrimSpace(string(answer))})
		return b, nil
	}
	if !json.Valid(answer) {
		return nil, problem(http.StatusBadGateway, protocol.InvalidOutput, "the final message is no JSON")
	}
	return json.RawMessage(answer), nil
}

// codexConfig points Codex at the proxy: the model route of the agent's provider (Responses API) and
// the tool route over MCP. Agent instructions go in as developer instructions.
func (r *runner) codexConfig(proxy string, iface *protocol.InterfaceConfig) string {
	instructions := strings.TrimSpace(r.cfg.Instructions + "\n\n" + iface.Instructions)
	return fmt.Sprintf(`model = %q
model_provider = "crewkube"
approval_policy = "never"
developer_instructions = %q

[model_providers.crewkube]
name = "CrewKube gate"
base_url = %q
env_key = "CREWKUBE_PROXY_KEY"
wire_api = "responses"
request_max_retries = 0
stream_max_retries = 0

# An agent Pod reaches nothing but its gate.
[analytics]
enabled = false

[mcp_servers.crewkube]
url = %q
`, r.cfg.Model.Name, instructions, proxy+"/internal/models/"+r.cfg.Model.Provider, proxy+"/internal/mcp")
}

// proxy forwards Codex's calls to the gate with the execution token and watches the answers.
type proxy struct {
	url      string
	srv      *http.Server
	mu       sync.Mutex
	problem  *protocol.Problem
	failures int
}

func (r *runner) startProxy(token string, cancel context.CancelFunc) (*proxy, error) {
	gate, err := url.Parse(r.cfg.GateURL)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &proxy{url: "http://" + ln.Addr().String()}
	settings := r.cfg.Model.Settings
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(gate)
			pr.Out.Host = gate.Host
			pr.Out.Header.Set("Authorization", "Bearer "+token)
		},
		ModifyResponse: func(resp *http.Response) error { return p.watch(resp, cancel) },
	}
	forward := func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/"+protocol.ResponsesRoute) && settings != nil {
			withSettings(req, settings)
		}
		rp.ServeHTTP(w, req)
	}
	p.srv = &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(forward)}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

func (p *proxy) close() { _ = p.srv.Close() }

// withSettings sets the model settings of the agent (0002 §2) in a Responses request.
func withSettings(req *http.Request, s *protocol.ModelSettings) {
	body, err := io.ReadAll(req.Body)
	var m map[string]any
	if err != nil || json.Unmarshal(body, &m) != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		return
	}
	if s.Temperature != nil {
		m["temperature"] = *s.Temperature
	}
	if s.MaxOutputTokens > 0 {
		m["max_output_tokens"] = s.MaxOutputTokens
	}
	body, _ = json.Marshal(m)
	req.Body, req.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	req.Header.Del("Content-Length")
}

// watch records a gate problem that ends the execution, and stops Codex for it: on the model route an
// ending code, on the tool route over MCP a JSON-RPC error -32000 with one (0002 §4.4). Other model
// errors count as failures.
func (p *proxy) watch(resp *http.Response, cancel context.CancelFunc) error {
	mcp := strings.HasSuffix(resp.Request.URL.Path, "/internal/mcp")
	if !mcp && resp.StatusCode == http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return err
	}
	var problem protocol.Problem
	switch {
	case mcp:
		problem = mcpProblem(body)
	case json.Unmarshal(body, &problem) != nil || problem.Code == "":
		p.mu.Lock()
		p.failures++
		p.mu.Unlock()
		return nil
	}
	if slices.Contains(endingCodes, problem.Code) {
		if problem.Status == 0 {
			problem.Status = resp.StatusCode
		}
		p.mu.Lock()
		if p.problem == nil {
			p.problem = &problem
		}
		p.mu.Unlock()
		cancel()
	} else if !mcp {
		p.mu.Lock()
		p.failures++
		p.mu.Unlock()
	}
	return nil
}

// mcpProblem is the problem in a JSON-RPC error -32000 of an MCP answer, plain JSON or one SSE event.
func mcpProblem(body []byte) protocol.Problem {
	for part := range bytes.SplitSeq(body, []byte("\n")) {
		part = bytes.TrimPrefix(bytes.TrimSpace(part), []byte("data:"))
		var msg struct {
			Error *struct {
				Code int              `json:"code"`
				Data protocol.Problem `json:"data"`
			} `json:"error"`
		}
		if json.Unmarshal(part, &msg) == nil && msg.Error != nil && msg.Error.Code == -32000 {
			return msg.Error.Data
		}
	}
	return protocol.Problem{}
}

func (p *proxy) ending() *protocol.Problem {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.problem
}

func (p *proxy) modelFailed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.failures > 0
}

// userPrompt is the prompt alone for an input of only a prompt, else the input as JSON (like nano).
func userPrompt(input json.RawMessage) string {
	var in map[string]json.RawMessage
	if json.Unmarshal(input, &in) == nil && len(in) == 1 {
		var prompt string
		if json.Unmarshal(in["prompt"], &prompt) == nil {
			return prompt
		}
	}
	return string(input)
}

// isText says whether an output schema is the plain-text shape {text: string}.
func isText(schema json.RawMessage) bool {
	var s struct {
		Type       string `json:"type"`
		Properties map[string]struct {
			Type string `json:"type"`
		} `json:"properties"`
	}
	return json.Unmarshal(schema, &s) == nil && s.Type == "object" && len(s.Properties) == 1 &&
		s.Properties["text"].Type == "string"
}

// workspace is the runner's writable directory (0002 §1), or the system's outside a Pod.
func workspace() string {
	if st, err := os.Stat(protocol.WorkspacePath); err == nil && st.IsDir() {
		return protocol.WorkspacePath
	}
	return os.TempDir()
}

func problem(status int, code, detail string) *protocol.Problem {
	return &protocol.Problem{Status: status, Code: code, Detail: detail}
}

func internal(detail string) *protocol.Problem {
	return problem(http.StatusInternalServerError, protocol.Internal, detail)
}

func tail(s string) string {
	if len(s) > 2000 {
		return s[len(s)-2000:]
	}
	return s
}
