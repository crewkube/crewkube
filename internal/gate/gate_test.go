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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/runner"
	"github.com/crewkube/crewkube/test/checkpointrunner"
	"github.com/crewkube/crewkube/test/fakemodel"
)

const (
	issuer   = "https://kubernetes.default.svc.cluster.local"
	audience = "crewkube.com/shop"
	caller   = "system:serviceaccount:shop:checkout"

	askInput    = `{"type":"object","properties":{"prompt":{"type":"string"}},"required":["prompt"],"additionalProperties":false}`
	askOutput   = `{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`
	classifyOut = `{"type":"object","properties":{"label":{"enum":["billing","technical"]}},"required":["label"]}`
)

func agentConfig() *protocol.AgentConfig {
	return &protocol.AgentConfig{
		Contract: protocol.ContractVersion,
		Agent:    protocol.AgentRef{Namespace: "shop", Name: "support"},
		Model:    protocol.ModelConfig{Provider: "local", Protocol: protocol.OpenAIChat, Name: "small"},
		Interfaces: []protocol.InterfaceConfig{
			{Name: "ask", Version: "v1", InputSchema: json.RawMessage(askInput), OutputSchema: json.RawMessage(askOutput)},
			{Name: "classify", Version: "v1", InputSchema: json.RawMessage(askInput), OutputSchema: json.RawMessage(classifyOut)},
		},
	}
}

// newNano returns nano for agentConfig, calling its model at baseURL and, if gateURL is set,
// the gate's tool route there.
func newNano(t testing.TB, baseURL, gateURL string) *runner.Nano {
	t.Helper()
	return newNanoFor(t, agentConfig(), baseURL, gateURL)
}

// newNanoFor returns nano for a copy of cfg, calling its model at baseURL and the gate at gateURL.
func newNanoFor(t testing.TB, agent *protocol.AgentConfig, baseURL, gateURL string) *runner.Nano {
	t.Helper()
	cfg := *agent
	cfg.Instructions = "Be brief."
	cfg.Model.BaseURL = baseURL
	cfg.GateURL = gateURL
	n, err := runner.New(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// env is a gate with a runner behind it (nano by default) and the fake model behind the runner.
type env struct {
	gate   *Gate
	public *httptest.Server
	model  *fakemodel.Server
	key    *ecdsa.PrivateKey
}

type options struct {
	limits          *protocol.Limits
	runnerURL       string
	timeout         time.Duration
	concurrency     int
	modelToken      string // file with the gate's model gateway token
	modelKey        string // the key the fake model requires
	audit           io.Writer
	tools           []Tool
	asserts         bool // the caller may assert a user context to ask/v1
	runs            RunStore
	pod             string
	requireUser     bool                        // ask/v1 needs a user context
	guardrails      *crewkubev1beta1.Guardrails // of ask/v1
	session         *SessionConfig              // of ask/v1, with its store in sessions
	sessions        SessionStore
	stateSchema     string // of ask/v1's session
	userIssuers     *UserIssuers
	requireVerified bool // ask/v1 needs a verified user token
	policyPath      string
	checkpoints     bool // the runner is the test runner with checkpoints
	memories        []Memory
	memoryStore     MemoryStore
	knowledge       []Knowledge
	acceptOnly      bool     // a Job mode agent's gate without a runner
	issuerCallers   []string // more entries admitting ask/v1, such as issuer:login#support
	artifacts       ArtifactStore
	maxArtifact     int64
	presign         bool
	askOutput       string // ask/v1's output schema instead of askOutput
}

func newEnv(t testing.TB, o options, replies ...fakemodel.Reply) *env {
	t.Helper()
	if o.timeout == 0 {
		o.timeout = time.Minute
	}
	if o.concurrency == 0 {
		o.concurrency = 4
	}
	e := &env{model: fakemodel.New(replies...)}
	e.model.APIKey = o.modelKey
	modelSrv := httptest.NewServer(e.model)
	t.Cleanup(modelSrv.Close)
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.gate.Internal().ServeHTTP(w, r) }))
	t.Cleanup(internal.Close)
	agent := agentConfig()
	if o.askOutput != "" {
		agent.Interfaces[0].OutputSchema = json.RawMessage(o.askOutput)
	}
	if o.session != nil {
		agent.Interfaces[0].Session = &protocol.Session{}
		if o.stateSchema != "" {
			agent.Interfaces[0].Session.StateSchema = json.RawMessage(o.stateSchema)
		}
	}
	if o.runnerURL == "" {
		h := newNanoFor(t, agent, internal.URL+"/internal/models/local", internal.URL).Handler()
		if o.checkpoints {
			h = checkpointrunner.Handler(h, internal.URL, slog.New(slog.NewTextHandler(io.Discard, nil)))
		}
		nano := httptest.NewServer(h)
		t.Cleanup(nano.Close)
		o.runnerURL = nano.URL
	}

	var err error
	e.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier := oidc.NewVerifier(issuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&e.key.PublicKey}},
		&oidc.Config{ClientID: audience, SupportedSigningAlgs: []string{oidc.ES256}})
	modelURL, _ := url.Parse(modelSrv.URL + "/v1")
	e.gate, err = New(Config{
		Agent: agent,
		Callers: map[protocol.Interface][]string{
			{Name: "ask", Version: "v1"}: append([]string{caller}, o.issuerCallers...), {Name: "classify", Version: "v1"}: {caller},
		},
		Limits:              o.limits,
		RunnerURL:           o.runnerURL,
		ModelURL:            modelURL,
		ModelToken:          o.modelToken,
		Timeout:             o.timeout,
		MaxBody:             64,
		Concurrency:         o.concurrency,
		Revision:            "abc1234567",
		Audit:               auditLogger(o.audit),
		Tools:               o.tools,
		UserCallers:         map[protocol.Interface][]string{{Name: "ask", Version: "v1"}: callerIf(o.asserts)},
		RequireUser:         map[protocol.Interface]bool{{Name: "ask", Version: "v1"}: o.requireUser},
		Guardrails:          map[protocol.Interface]*crewkubev1beta1.Guardrails{{Name: "ask", Version: "v1"}: o.guardrails},
		Runs:                o.runs,
		Pod:                 o.pod,
		Sessions:            o.sessions,
		UserIssuers:         o.userIssuers,
		RequireVerifiedUser: map[protocol.Interface]bool{{Name: "ask", Version: "v1"}: o.requireVerified},
		SessionConfigs:      map[protocol.Interface]*SessionConfig{{Name: "ask", Version: "v1"}: o.session},
		PolicyPath:          o.policyPath,
		Memories:            o.memories,
		MemoryStore:         o.memoryStore,
		Knowledge:           o.knowledge,
		AcceptOnly:          o.acceptOnly,
		Artifacts:           o.artifacts,
		MaxArtifactBytes:    o.maxArtifact,
		PresignArtifacts:    o.presign,
	}, verifier)
	if err != nil {
		t.Fatal(err)
	}
	e.public = httptest.NewServer(e.gate.Public())
	t.Cleanup(e.public.Close)
	return e
}

// token signs a ServiceAccount-style token. Changes to the claims make it invalid in one way.
func token(t testing.TB, key *ecdsa.PrivateKey, edit func(*jwt.Claims)) string {
	t.Helper()
	c := jwt.Claims{
		Issuer: issuer, Subject: caller, Audience: jwt.Audience{audience},
		IssuedAt: jwt.NewNumericDate(time.Now()), Expiry: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}
	if edit != nil {
		edit(&c)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := jwt.Signed(signer).Claims(c).Serialize()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func call(t testing.TB, target, bearer, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, target, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

func code(t *testing.T, body string) string {
	t.Helper()
	var p protocol.Problem
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatalf("not a problem: %s", body)
	}
	return p.Code
}

// fakeRunner serves health, the descriptor (raw JSON), and executions with execute.
func fakeRunner(t *testing.T, descriptor any, execute http.HandlerFunc) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, descriptor)
	})
	if execute != nil {
		mux.HandleFunc("POST /v1/execute", execute)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

var goodDescriptor = protocol.Capabilities{
	Contract: protocol.ContractVersion, Harness: "fake", Version: "1",
	Protocols: []string{protocol.OpenAIChat}, MaxConcurrency: 8,
}

func output(v string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, map[string]json.RawMessage{"output": json.RawMessage(v)})
	}
}

func TestCallReachesTheModelThroughTheGate(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Text: "Paris"})
	resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"Capital of France?"}`)

	if resp.StatusCode != http.StatusOK || body != `{"text":"Paris"}` {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
	if len(resp.Header.Get("Crewkube-Run-Id")) != 32 {
		t.Errorf("run ID header: %q", resp.Header.Get("Crewkube-Run-Id"))
	}
	reqs := e.model.Requests()
	if len(reqs) != 1 {
		t.Fatalf("model calls: %d", len(reqs))
	}
	if reqs[0].Path != "/v1/chat/completions" {
		t.Errorf("model path: %s", reqs[0].Path)
	}
	if h := reqs[0].Header.Get("Authorization"); h != "" {
		t.Errorf("the execution token left the Pod: %q", h)
	}
	if reqs[0].Body["model"] != "small" {
		t.Errorf("model name: %v", reqs[0].Body["model"])
	}
}

func TestRefusedCalls(t *testing.T) {
	e := newEnv(t, options{})
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	valid := token(t, e.key, nil)
	ask := e.public.URL + "/v1/interfaces/ask/v1"

	tests := []struct {
		name, url, token, body string
		status                 int
		code                   string
	}{
		{"no token", ask, "", `{"prompt":"x"}`, 401, protocol.Unauthenticated},
		{"other signing key", ask, token(t, other, nil), `{"prompt":"x"}`, 401, protocol.Unauthenticated},
		{"wrong audience", ask, token(t, e.key, func(c *jwt.Claims) { c.Audience = jwt.Audience{"crewkube.com/other"} }), `{"prompt":"x"}`, 401, protocol.Unauthenticated},
		{"wrong issuer", ask, token(t, e.key, func(c *jwt.Claims) { c.Issuer = "https://elsewhere" }), `{"prompt":"x"}`, 401, protocol.Unauthenticated},
		{"expired", ask, token(t, e.key, func(c *jwt.Claims) { c.Expiry = jwt.NewNumericDate(time.Now().Add(-time.Minute)) }), `{"prompt":"x"}`, 401, protocol.Unauthenticated},
		{"caller not allowed", ask, token(t, e.key, func(c *jwt.Claims) { c.Subject = "system:serviceaccount:shop:stranger" }), `{"prompt":"x"}`, 403, protocol.Forbidden},
		{"unknown interface hidden without a token", e.public.URL + "/v1/interfaces/other/v1", "", `{"prompt":"x"}`, 401, protocol.Unauthenticated},
		{"unknown interface", e.public.URL + "/v1/interfaces/other/v1", valid, `{"prompt":"x"}`, 404, protocol.NotFound},
		{"unknown version", e.public.URL + "/v1/interfaces/ask/v2", valid, `{"prompt":"x"}`, 404, protocol.NotFound},
		{"not JSON", ask, valid, `prompt`, 400, protocol.InvalidInput},
		{"missing prompt", ask, valid, `{}`, 400, protocol.InvalidInput},
		{"prompt not a string", ask, valid, `{"prompt":1}`, 400, protocol.InvalidInput},
		{"unknown field", ask, valid, `{"prompt":"x","extra":1}`, 400, protocol.InvalidInput},
		{"two values", ask, valid, `{"prompt":"x"}{"prompt":"y"}`, 400, protocol.InvalidInput},
		{"too large", ask, valid, `{"prompt":"` + strings.Repeat("x", 100) + `"}`, 413, protocol.PayloadTooLarge},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp, body := call(t, tt.url, tt.token, tt.body)
			if resp.StatusCode != tt.status || code(t, body) != tt.code {
				t.Fatalf("got %d %s, want %d %s", resp.StatusCode, body, tt.status, tt.code)
			}
			if ct := resp.Header.Get("Content-Type"); ct != "application/problem+json" {
				t.Errorf("content type %q", ct)
			}
		})
	}
	if n := len(e.model.Requests()); n != 0 {
		t.Errorf("refused calls reached the model %d times", n)
	}
}

func TestInvalidInputSaysWhatIsWrong(t *testing.T) {
	e := newEnv(t, options{})
	_, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":1}`)
	var p protocol.Problem
	_ = json.Unmarshal([]byte(body), &p)
	if !strings.Contains(p.Detail, "/prompt") || !strings.Contains(p.Detail, "string") {
		t.Errorf("detail %q should name the field and the expected type", p.Detail)
	}
}

func TestOutputIsCheckedAgainstTheInterface(t *testing.T) {
	tests := []struct {
		name, iface, out string
		status           int
	}{
		{"valid", "classify", `{"label":"billing"}`, 200},
		{"value not in the enum", "classify", `{"label":"weather"}`, 502},
		{"missing field", "ask", `{"answer":"no text field"}`, 502},
		{"extra field", "ask", `{"text":"x","extra":1}`, 502},
		{"not an object", "ask", `"just text"`, 502},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, options{runnerURL: fakeRunner(t, goodDescriptor, output(tt.out))})
			resp, body := call(t, e.public.URL+"/v1/interfaces/"+tt.iface+"/v1", token(t, e.key, nil), `{"prompt":"x"}`)
			if resp.StatusCode != tt.status {
				t.Fatalf("got %d %s", resp.StatusCode, body)
			}
			if tt.status == 502 && code(t, body) != protocol.InvalidOutput {
				t.Errorf("code: %s", body)
			}
			if tt.status == 200 && body != tt.out {
				t.Errorf("body: %s", body)
			}
		})
	}
}

func TestFailures(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()

	tests := []struct {
		name    string
		runner  string
		timeout time.Duration
		reply   fakemodel.Reply
		status  int
		code    string
	}{
		{"model rate-limits", "", time.Minute, fakemodel.Reply{Status: 429, RetryAfter: "1"}, 503, protocol.ModelUnavailable},
		{"model slower than the deadline", "", 100 * time.Millisecond, fakemodel.Reply{Text: "late", Delay: 2 * time.Second}, 504, protocol.DeadlineExceeded},
		{"runner down", down.URL, time.Minute, fakemodel.Reply{}, 500, protocol.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, options{runnerURL: tt.runner, timeout: tt.timeout}, tt.reply)
			resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
			if resp.StatusCode != tt.status || code(t, body) != tt.code {
				t.Fatalf("got %d %s, want %d %s", resp.StatusCode, body, tt.status, tt.code)
			}
		})
	}
}

// Every runner code of 0002 §3.2 reaches the caller with its fixed status; anything else is Internal.
func TestRunnerProblems(t *testing.T) {
	tests := []struct {
		name         string
		runnerStatus int
		runnerCode   string
		status       int
		code         string
	}{
		{"InvalidOutput", 502, protocol.InvalidOutput, 502, protocol.InvalidOutput},
		{"ToolFailed", 502, protocol.ToolFailed, 502, protocol.ToolFailed},
		{"ServerToolNotAllowed", 400, protocol.ServerToolNotAllowed, 502, protocol.ServerToolNotAllowed},
		{"ModelUnavailable", 503, protocol.ModelUnavailable, 503, protocol.ModelUnavailable},
		{"BudgetExceeded", 422, protocol.BudgetExceeded, 422, protocol.BudgetExceeded},
		{"DeadlineExceeded", 504, protocol.DeadlineExceeded, 504, protocol.DeadlineExceeded},
		{"status follows the code", 500, protocol.ModelUnavailable, 503, protocol.ModelUnavailable},
		{"not a runner code", 403, protocol.Forbidden, 500, protocol.Internal},
		{"gate bug", 400, protocol.InvalidInput, 500, protocol.Internal},
		{"no problem body", 500, "", 500, protocol.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := fakeRunner(t, goodDescriptor, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Retry-After", "7")
				protocol.WriteProblem(w, tt.runnerStatus, tt.runnerCode, "detail")
			})
			e := newEnv(t, options{runnerURL: r})
			resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
			if resp.StatusCode != tt.status || code(t, body) != tt.code {
				t.Fatalf("got %d %s, want %d %s", resp.StatusCode, body, tt.status, tt.code)
			}
			wantRetry := ""
			if tt.code == protocol.ModelUnavailable {
				wantRetry = "7"
			}
			if got := resp.Header.Get("Retry-After"); got != wantRetry {
				t.Errorf("Retry-After %q, want %q", got, wantRetry)
			}
		})
	}
}

// blockingRunner holds every execution until release is closed and reports each start.
func blockingRunner(t *testing.T, d protocol.Capabilities) (runnerURL string, started, release chan struct{}) {
	started, release = make(chan struct{}, 8), make(chan struct{})
	runnerURL = fakeRunner(t, d, func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
		output(`{"text":"ok"}`)(w, r)
	})
	return runnerURL, started, release
}

func TestConcurrencyLimit(t *testing.T) {
	r, started, release := blockingRunner(t, goodDescriptor)
	e := newEnv(t, options{runnerURL: r, concurrency: 2})
	tok := token(t, e.key, nil)
	ask := e.public.URL + "/v1/interfaces/ask/v1"

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if resp, body := call(t, ask, tok, `{"prompt":"x"}`); resp.StatusCode != 200 {
				t.Errorf("admitted call: %d %s", resp.StatusCode, body)
			}
		})
	}
	<-started
	<-started
	resp, body := call(t, ask, tok, `{"prompt":"x"}`)
	if resp.StatusCode != 503 || code(t, body) != protocol.Overloaded || resp.Header.Get("Retry-After") != "1" {
		t.Errorf("third call: %d %s, Retry-After %q", resp.StatusCode, body, resp.Header.Get("Retry-After"))
	}
	close(release)
	wg.Wait()
	if resp, body := call(t, ask, tok, `{"prompt":"x"}`); resp.StatusCode != 200 {
		t.Errorf("after the others finished: %d %s", resp.StatusCode, body)
	}
}

// The runner's maxConcurrency lowers the gate's limit once readiness has read the descriptor (0002 §3.4).
func TestRunnerMaxConcurrency(t *testing.T) {
	d := goodDescriptor
	d.MaxConcurrency = 1
	r, started, release := blockingRunner(t, d)
	e := newEnv(t, options{runnerURL: r, concurrency: 4})
	if resp, _ := http.Get(e.public.URL + "/health/ready"); resp.StatusCode != 200 {
		t.Fatalf("ready: %d", resp.StatusCode)
	}
	tok := token(t, e.key, nil)
	ask := e.public.URL + "/v1/interfaces/ask/v1"
	done := make(chan struct{})
	go func() {
		call(t, ask, tok, `{"prompt":"x"}`)
		close(done)
	}()
	<-started
	if resp, body := call(t, ask, tok, `{"prompt":"x"}`); resp.StatusCode != 503 {
		t.Errorf("second call: %d %s", resp.StatusCode, body)
	}
	close(release)
	<-done
}

// The Responses API route of an openai-chat provider is forwarded too, and its streamed usage charged.
func TestResponsesRoute(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Text: "ok"})
	internal := httptest.NewServer(e.gate.Internal())
	defer internal.Close()
	current := &run{id: "run-1", budget: e.gate.newRunBudget(noBudget)}
	e.gate.mu.Lock()
	e.gate.runs["live"] = current
	e.gate.mu.Unlock()
	for _, stream := range []bool{false, true} {
		body := fmt.Sprintf(`{"model":"small","input":"x","stream":%v,"tools":[{"type":"function","name":"a"}]}`, stream)
		resp, b := call(t, internal.URL+"/internal/models/local/responses", "live", body)
		if resp.StatusCode != 200 || !strings.Contains(b, `"output_tokens":5`) {
			t.Errorf("stream %v: %d %s", stream, resp.StatusCode, b)
		}
	}
	if current.budget.used[dimTokens] != 30 {
		t.Errorf("tokens charged: %d", current.budget.used[dimTokens])
	}
	resp, b := call(t, internal.URL+"/internal/models/local/responses", "live", `{"model":"small","input":"x","tools":[{"type":"web_search"}]}`)
	if resp.StatusCode != 400 || code(t, b) != protocol.ServerToolNotAllowed {
		t.Errorf("a provider-run tool: %d %s", resp.StatusCode, b)
	}
}

func TestInternalPort(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Text: "ok"})
	internal := httptest.NewServer(e.gate.Internal())
	defer internal.Close()
	models := internal.URL + "/internal/models/local/chat/completions"
	body := `{"model":"small","messages":[]}`

	// The token of a finished run no longer works.
	if resp, _ := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`); resp.StatusCode != 200 {
		t.Fatalf("call: %d", resp.StatusCode)
	}
	for _, bearer := range []string{"", "guessed", token(t, e.key, nil)} {
		if resp, b := call(t, models, bearer, body); resp.StatusCode != 401 || code(t, b) != protocol.Unauthenticated {
			t.Errorf("bearer %.10q: got %d %s", bearer, resp.StatusCode, b)
		}
	}

	e.gate.mu.Lock()
	e.gate.runs["live"] = &run{id: "run-1", budget: e.gate.newRunBudget(noBudget)}
	e.gate.mu.Unlock()

	// Only the agent's provider and its protocol's route are forwarded (0002 §5).
	for _, path := range []string{"/internal/models/other/chat/completions", "/internal/models/local/files",
		"/internal/models/local/v1/messages", "/internal/models/local/chat/completions/x"} {
		if resp, b := call(t, internal.URL+path, "live", body); resp.StatusCode != 404 {
			t.Errorf("%s: got %d %s", path, resp.StatusCode, b)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, models, nil)
	req.Header.Set("Authorization", "Bearer live")
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 404 {
		t.Errorf("GET: %v %v", resp, err)
	}

	if resp, b := call(t, models, "live", body); resp.StatusCode != 200 {
		t.Errorf("live token: got %d %s", resp.StatusCode, b)
	}

	// The tool route (0002 §4.3) needs a live token too; an Agent without tools lists none.
	tools := internal.URL + "/internal/tools"
	for bearer, want := range map[string]int{"": 401, "guessed": 401, "live": 200} {
		req, _ := http.NewRequest(http.MethodGet, tools, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != want || want == 200 && strings.TrimSpace(string(b)) != `{"tools":[]}` {
			t.Errorf("GET /internal/tools with %q: got %d %s", bearer, resp.StatusCode, b)
		}
	}
	if resp, b := call(t, tools+"/lookupOrder/invoke", "live", `{"arguments":{}}`); resp.StatusCode != 404 || code(t, b) != protocol.NotFound {
		t.Errorf("invoke of an undeclared tool: got %d %s", resp.StatusCode, b)
	}

	// Anthropic's SDK sends the token as x-api-key (0002 §4.1); it is accepted and removed too.
	req, _ = http.NewRequest(http.MethodPost, models, strings.NewReader(body))
	req.Header.Set("X-Api-Key", "live")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("x-api-key: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	reqs := e.model.Requests()
	for _, h := range []string{"Authorization", "X-Api-Key", "Api-Key"} {
		if v := reqs[len(reqs)-1].Header.Get(h); v != "" {
			t.Errorf("%s left the Pod: %q", h, v)
		}
	}
}

func getStatus(t *testing.T, target string) int {
	t.Helper()
	resp, err := http.Get(target)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func TestHealth(t *testing.T) {
	e := newEnv(t, options{})
	for _, path := range []string{"/health/live", "/health/ready", "/health/runner/live"} {
		if s := getStatus(t, e.public.URL+path); s != 200 {
			t.Errorf("%s: %d", path, s)
		}
	}
	e.gate.Drain()
	if s := getStatus(t, e.public.URL+"/health/ready"); s != 503 {
		t.Errorf("ready while draining: %d", s)
	}
	if s := getStatus(t, e.public.URL+"/health/live"); s != 200 {
		t.Errorf("live while draining: %d", s)
	}

	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	e = newEnv(t, options{runnerURL: down.URL})
	for _, path := range []string{"/health/ready", "/health/runner/live"} {
		if s := getStatus(t, e.public.URL+path); s != 503 {
			t.Errorf("%s with the runner down: %d", path, s)
		}
	}
	if s := getStatus(t, e.public.URL+"/health/live"); s != 200 {
		t.Errorf("the gate's own liveness must not depend on the runner: %d", s)
	}
}

// Readiness needs a descriptor that fits the agent (0002 §6).
func TestReadinessChecksTheDescriptor(t *testing.T) {
	edit := func(f func(*protocol.Capabilities)) protocol.Capabilities {
		d := goodDescriptor
		f(&d)
		return d
	}
	for name, d := range map[string]any{
		"other contract":   edit(func(d *protocol.Capabilities) { d.Contract = "9.9" }),
		"two minors older": edit(func(d *protocol.Capabilities) { d.Contract = "0.1" }),
		"other protocol":   edit(func(d *protocol.Capabilities) { d.Protocols = []string{protocol.AnthropicMessages} }),
		"no concurrency":   edit(func(d *protocol.Capabilities) { d.MaxConcurrency = 0 }),
		"not a descriptor": "no",
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, options{runnerURL: fakeRunner(t, d, nil)})
			if s := getStatus(t, e.public.URL+"/health/ready"); s != 503 {
				t.Errorf("ready %d", s)
			}
		})
	}
}

// A gate runs a runner of its own contract version or the minor version before it, never one of
// another major version (0002 §6).
func TestReadinessChecksTheContract(t *testing.T) {
	for v, want := range map[string]int{protocol.ContractVersion: 200, "0.5": 503} {
		d := goodDescriptor
		d.Contract = v
		e := newEnv(t, options{runnerURL: fakeRunner(t, d, nil)})
		if s := getStatus(t, e.public.URL+"/health/ready"); s != want {
			t.Errorf("ready %d with a contract %s runner, want %d", s, v, want)
		}
	}
}

// An Agent's needs are checked against the runner's capabilities (0002 §6).
func TestMissingCapabilities(t *testing.T) {
	half := 0.5
	agent := &protocol.AgentConfig{Interfaces: []protocol.InterfaceConfig{
		{Name: "ask", Version: "v1"},
		{Name: "chat", Version: "v1", Session: &protocol.Session{}},
		{Name: "route", Version: "v1", Decision: &protocol.Decision{MinConfidence: &half}},
		{Name: "pick", Version: "v1", Decision: &protocol.Decision{}},
	}}
	for have, want := range map[string]string{
		"":                           "UnsupportedCapability: the runner lacks history (interface chat/v1), tokenProbabilities (interface route/v1)",
		"history":                    "UnsupportedCapability: the runner lacks tokenProbabilities (interface route/v1)",
		"history,tokenProbabilities": "",
	} {
		if got := missingCapabilities(agent, strings.Split(have, ",")); got != want {
			t.Errorf("with %q: got %q, want %q", have, got, want)
		}
	}
}

func TestMetrics(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Text: "ok"})
	call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	call(t, e.public.URL+"/v1/interfaces/ask/v1", "", `{"prompt":"x"}`)
	call(t, e.public.URL+"/v1/interfaces/attacker-chosen-name/v9", token(t, e.key, nil), `{}`)

	srv := httptest.NewServer(e.gate.Metrics())
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	for _, want := range []string{
		`crewkube_gate_calls_total{code="OK",interface="ask",version="v1"} 1`,
		`crewkube_gate_calls_total{code="Unauthenticated",interface="ask",version="v1"} 1`,
		`crewkube_gate_calls_total{code="NotFound",interface="unknown",version="unknown"} 1`,
		`crewkube_gate_calls_in_flight 0`,
		`crewkube_gate_call_duration_seconds_count{interface="ask",version="v1"} 2`,
	} {
		if !strings.Contains(string(b), want) {
			t.Errorf("metrics lack %s", want)
		}
	}
	if strings.Contains(string(b), "attacker-chosen-name") {
		t.Error("an unknown interface name became a label value")
	}
}

func TestNewRefusesBadConfiguration(t *testing.T) {
	u, _ := url.Parse("http://model")
	tests := map[string]func(*Config){
		"invalid schema": func(c *Config) {
			c.Agent.Interfaces[0].InputSchema = json.RawMessage(`{"type":"no-such-type"}`)
		},
		"schema not JSON": func(c *Config) { c.Agent.Interfaces[0].OutputSchema = json.RawMessage(`{`) },
		"duplicate interface": func(c *Config) {
			c.Agent.Interfaces = append(c.Agent.Interfaces, c.Agent.Interfaces[0])
		},
		"no concurrency": func(c *Config) { c.Concurrency = 0 },
		"no model URL":   func(c *Config) { c.ModelURL = nil },
	}
	for name, edit := range tests {
		t.Run(name, func(t *testing.T) {
			c := Config{Agent: agentConfig(), ModelURL: u, Concurrency: 1, Timeout: time.Second, MaxBody: 1}
			edit(&c)
			if _, err := New(c, nil); err == nil {
				t.Error("accepted")
			}
		})
	}
}

// BenchmarkGateOverhead compares a call to nano directly with the same call through the gate.
// The difference is what the gate adds: token verification, schema validation, run bookkeeping,
// and two extra loopback hops (caller to gate, and nano's model call through the gate).
func BenchmarkGateOverhead(b *testing.B) {
	e := newEnv(b, options{}, fakemodel.Reply{Text: "ok"})
	direct := httptest.NewServer(newNano(b, e.gate.cfg.ModelURL.String(), "").Handler())
	defer direct.Close()
	execute := `{"runId":"r","executionToken":"t","interface":{"name":"ask","version":"v1"},"input":{"prompt":"x"}}`
	bearer := token(b, e.key, nil)

	b.Run("direct", func(b *testing.B) {
		for b.Loop() {
			if resp, _ := call(b, direct.URL+"/v1/execute", "", execute); resp.StatusCode != 200 {
				b.Fatal(resp.Status)
			}
		}
	})
	b.Run("gate", func(b *testing.B) {
		for b.Loop() {
			if resp, _ := call(b, e.public.URL+"/v1/interfaces/ask/v1", bearer, `{"prompt":"x"}`); resp.StatusCode != 200 {
				b.Fatal(resp.Status)
			}
		}
	})
}

func TestCallersPerInterfaceAndLimits(t *testing.T) {
	var got protocol.ExecuteRequest
	r := fakeRunner(t, goodDescriptor, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		output(`{"text":"ok"}`)(w, r)
	})
	e := newEnv(t, options{runnerURL: r, limits: &protocol.Limits{ModelCalls: 2, Tokens: 900}})
	delete(e.gate.cfg.Callers, protocol.Interface{Name: "classify", Version: "v1"})
	tok := token(t, e.key, nil)

	if resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", tok, `{"prompt":"x"}`); resp.StatusCode != 200 {
		t.Fatalf("ask: %d %s", resp.StatusCode, body)
	}
	if got.Limits == nil || got.Limits.ModelCalls != 2 || got.Limits.Tokens != 900 {
		t.Errorf("limits sent to the runner: %+v", got.Limits)
	}
	resp, body := call(t, e.public.URL+"/v1/interfaces/classify/v1", tok, `{"prompt":"x"}`)
	if resp.StatusCode != 403 || code(t, body) != protocol.Forbidden {
		t.Errorf("classify without callers: %d %s", resp.StatusCode, body)
	}
}

func TestModelCallsCarryTheGatewayToken(t *testing.T) {
	file := filepath.Join(t.TempDir(), "model-gateway-token")
	if err := os.WriteFile(file, []byte("gate-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, options{modelToken: file, modelKey: "gate-token"}, fakemodel.Reply{Text: "hi"})
	resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	if resp.StatusCode != 200 {
		t.Fatalf("the model gateway sees the gate's token: %d %s", resp.StatusCode, body)
	}

	_ = os.Remove(file)
	resp, body = call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	if resp.StatusCode != 503 || !strings.Contains(body, protocol.ModelUnavailable) {
		t.Errorf("without its token the model call fails: %d %s", resp.StatusCode, body)
	}
}

func auditLogger(w io.Writer) *slog.Logger {
	if w == nil {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(slog.NewJSONHandler(w, nil))
}

// lockedBuffer collects log lines written by the gate's handlers.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(b.buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("not a JSON line: %q", line)
		}
		out = append(out, m)
	}
	return out
}

// TestAuditLine: one line per call, with caller, result, revision, and the gate's own model call
// count, and never the input or the output (0001 §7.2, Audit).
func TestAuditLine(t *testing.T) {
	audit := &lockedBuffer{}
	e := newEnv(t, options{audit: audit}, fakemodel.Reply{Text: "secret answer"})
	resp, _ := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"secret question"}`)
	call(t, e.public.URL+"/v1/interfaces/ask/v1", "", `{"prompt":"secret question"}`)

	lines := audit.lines(t)
	if len(lines) != 2 {
		t.Fatalf("lines: %v", lines)
	}
	ok, refused := lines[0], lines[1]
	for k, want := range map[string]any{
		"msg": "audit", "agent": "shop/support", "revision": "abc1234567", "interface": "ask", "version": "v1",
		"caller": caller, "runId": resp.Header.Get("Crewkube-Run-Id"), "status": 200.0, "code": "OK", "modelCalls": 1.0,
	} {
		if ok[k] != want {
			t.Errorf("%s = %v, want %v", k, ok[k], want)
		}
	}
	if refused["status"] != 401.0 || refused["runId"] != "" || refused["caller"] != "" {
		t.Errorf("refused call: %v", refused)
	}
	all, _ := json.Marshal(lines)
	if strings.Contains(string(all), "secret") {
		t.Errorf("the audit line holds a payload: %s", all)
	}
}

// TestAuditSkillsLoaded: the audit line names the skills the runner loaded, but only the agent's own
// skills, once each, so a runner cannot write anything else into the audit log.
func TestAuditSkillsLoaded(t *testing.T) {
	fake := fakeRunner(t, goodDescriptor, func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, protocol.ExecuteResponse{
			Output: json.RawMessage(`{"text":"ok"}`), SkillsLoaded: []string{"triage", "made-up\nline", "triage"}})
	})
	audit := &lockedBuffer{}
	e := newEnv(t, options{audit: audit, runnerURL: fake})
	e.gate.cfg.Agent.Skills = []protocol.SkillConfig{{Name: "triage"}}
	if resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`); resp.StatusCode != 200 {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
	lines := audit.lines(t)
	if got, _ := json.Marshal(lines[0]["skillsLoaded"]); string(got) != `["triage"]` {
		t.Errorf("skillsLoaded = %s", got)
	}

	e.gate.cfg.Agent.Skills = nil
	call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
	if got, _ := json.Marshal(audit.lines(t)[1]["skillsLoaded"]); string(got) != `[]` {
		t.Errorf("without skills: skillsLoaded = %s", got)
	}
}

// recordSpans installs a span recorder as the global tracer provider for one test.
func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(prevTP); otel.SetTextMapPropagator(prevProp) })
	return rec
}

func TestTracing(t *testing.T) {
	rec := recordSpans(t)
	e := newEnv(t, options{}, fakemodel.Reply{Text: "Paris"})
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", strings.NewReader(`{"prompt":"x"}`))
	req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
	req.Header.Set("Traceparent", parent)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	var invoke sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.Name() == "invoke_agent support" {
			invoke = s
		}
	}
	if invoke == nil {
		t.Fatalf("no invoke_agent span among %d", len(rec.Ended()))
	}
	if invoke.SpanContext().TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" || invoke.SpanKind() != trace.SpanKindServer {
		t.Errorf("continues the caller's trace as a server span: %v %v", invoke.SpanContext().TraceID(), invoke.SpanKind())
	}
	attrs := map[string]string{}
	for _, a := range invoke.Attributes() {
		attrs[string(a.Key)] = a.Value.String()
	}
	for k, want := range map[string]string{"gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": "support",
		"crewkube.interface": "ask/v1", "crewkube.revision": "abc1234567", "http.response.status_code": "200",
		"crewkube.run_id": resp.Header.Get("Crewkube-Run-Id")} {
		if attrs[k] != want {
			t.Errorf("%s = %q, want %q", k, attrs[k], want)
		}
	}
	model := e.model.Requests()[0].Header
	if model.Get("Crewkube-Agent") != "shop/support" || model.Get("Crewkube-Run-Id") != resp.Header.Get("Crewkube-Run-Id") {
		t.Errorf("agent identity on the model call: %v", model)
	}
	if !strings.Contains(model.Get("Traceparent"), "4bf92f3577b34da6a3ce929d0e0e4736") {
		t.Errorf("the model call continues the trace: %q", model.Get("Traceparent"))
	}
}

func TestOTLPForwarding(t *testing.T) {
	var got struct {
		path, contentType, body string
	}
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.path, got.contentType, got.body = r.URL.Path, r.Header.Get("Content-Type"), string(b)
		w.Header().Set("Content-Type", "application/x-protobuf")
	}))
	defer collector.Close()
	for _, tracesURL := range []string{"", collector.URL + "/v1/traces"} {
		e := newEnv(t, options{})
		e.gate.cfg.TracesURL = tracesURL
		internal := httptest.NewServer(e.gate.Internal())
		resp, err := http.Post(internal.URL+"/internal/otlp/v1/traces", "application/x-protobuf", strings.NewReader("spans"))
		internal.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("collector %q: %v %v", tracesURL, resp, err)
		}
		_ = resp.Body.Close()
	}
	if got.path != "/v1/traces" || got.contentType != "application/x-protobuf" || got.body != "spans" {
		t.Errorf("forwarded unchanged: %+v", got)
	}

	e := newEnv(t, options{})
	e.gate.cfg.TracesURL = "http://127.0.0.1:1/v1/traces"
	internal := httptest.NewServer(e.gate.Internal())
	defer internal.Close()
	if resp, _ := http.Post(internal.URL+"/internal/otlp/v1/traces", "application/x-protobuf",
		strings.NewReader("spans")); resp.StatusCode != http.StatusBadGateway {
		t.Errorf("collector down: %d", resp.StatusCode)
	}
}

func callerIf(ok bool) []string {
	if ok {
		return []string{caller}
	}
	return nil
}
