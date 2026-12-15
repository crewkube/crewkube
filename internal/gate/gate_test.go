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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/runner"
	"github.com/crewkube/crewkube/test/fakemodel"
)

const (
	issuer   = "https://kubernetes.default.svc.cluster.local"
	audience = "crewkube.com/shop"
	caller   = "system:serviceaccount:shop:checkout"
)

// env is a gate with nano behind it and the fake model behind nano, all in this process.
type env struct {
	gate   *Gate
	public *httptest.Server
	model  *fakemodel.Server
	key    *ecdsa.PrivateKey
}

func newEnv(t testing.TB, runnerURL string, timeout time.Duration, replies ...fakemodel.Reply) *env {
	t.Helper()
	e := &env{model: fakemodel.New(replies...)}
	modelSrv := httptest.NewServer(e.model)
	t.Cleanup(modelSrv.Close)
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { e.gate.Internal().ServeHTTP(w, r) }))
	t.Cleanup(internal.Close)
	if runnerURL == "" {
		nano := httptest.NewServer(runner.New(runner.Config{
			ModelsURL: internal.URL + "/internal/models/default", Model: "small", Instructions: "Be brief.",
		}).Handler())
		t.Cleanup(nano.Close)
		runnerURL = nano.URL
	}

	var err error
	e.key, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier := oidc.NewVerifier(issuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&e.key.PublicKey}},
		&oidc.Config{ClientID: audience, SupportedSigningAlgs: []string{oidc.ES256}})
	modelURL, _ := url.Parse(modelSrv.URL + "/v1")
	e.gate = New(Config{
		AllowedCallers: []string{caller},
		RunnerURL:      runnerURL,
		Models:         map[string]*url.URL{"default": modelURL},
		Timeout:        timeout,
		MaxBody:        64,
	}, verifier)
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

func TestCallReachesTheModelThroughTheGate(t *testing.T) {
	e := newEnv(t, "", time.Minute, fakemodel.Reply{Text: "Paris"})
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
	e := newEnv(t, "", time.Minute)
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

func TestFailures(t *testing.T) {
	badOutput := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"output": map[string]any{"answer": "no text field"}})
	}))
	defer badOutput.Close()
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
		{"runner output breaks the schema", badOutput.URL, time.Minute, fakemodel.Reply{}, 502, protocol.InvalidOutput},
		{"runner down", down.URL, time.Minute, fakemodel.Reply{}, 500, protocol.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t, tt.runner, tt.timeout, tt.reply)
			resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", token(t, e.key, nil), `{"prompt":"x"}`)
			if resp.StatusCode != tt.status || code(t, body) != tt.code {
				t.Fatalf("got %d %s, want %d %s", resp.StatusCode, body, tt.status, tt.code)
			}
		})
	}
}

func TestInternalPortNeedsALiveExecutionToken(t *testing.T) {
	e := newEnv(t, "", time.Minute, fakemodel.Reply{Text: "ok"})
	internal := httptest.NewServer(e.gate.Internal())
	defer internal.Close()
	models := internal.URL + "/internal/models/default/chat/completions"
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
	e.gate.runs["live"] = "run-1"
	e.gate.mu.Unlock()
	if resp, b := call(t, internal.URL+"/internal/models/unknown/chat/completions", "live", body); resp.StatusCode != 404 {
		t.Errorf("unknown provider: got %d %s", resp.StatusCode, b)
	}
	if resp, b := call(t, models, "live", body); resp.StatusCode != 200 {
		t.Errorf("live token: got %d %s", resp.StatusCode, b)
	}

	// Anthropic's SDK sends the token as x-api-key (0002 §4.1); it is accepted and removed too.
	req, _ := http.NewRequest(http.MethodPost, models, strings.NewReader(body))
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

func TestHealth(t *testing.T) {
	e := newEnv(t, "", time.Minute)
	for _, path := range []string{"/health/live", "/health/ready", "/health/runner/live"} {
		resp, err := http.Get(e.public.URL + path)
		if err != nil || resp.StatusCode != 200 {
			t.Errorf("%s: %v %v", path, resp, err)
		}
	}

	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	e = newEnv(t, down.URL, time.Minute)
	for _, path := range []string{"/health/ready", "/health/runner/live"} {
		resp, err := http.Get(e.public.URL + path)
		if err != nil || resp.StatusCode != 503 {
			t.Errorf("%s with the runner down: %v %v", path, resp, err)
		}
	}
	if resp, _ := http.Get(e.public.URL + "/health/live"); resp.StatusCode != 200 {
		t.Errorf("the gate's own liveness must not depend on the runner: %d", resp.StatusCode)
	}
}

// BenchmarkGateOverhead compares a call to nano directly with the same call through the gate.
// The difference is what the gate adds: token verification, input and output checks, run bookkeeping,
// and two extra loopback hops (caller to gate, and nano's model call through the gate).
func BenchmarkGateOverhead(b *testing.B) {
	e := newEnv(b, "", time.Minute, fakemodel.Reply{Text: "ok"})
	modelURL := e.gate.cfg.Models["default"]
	direct := httptest.NewServer(runner.New(runner.Config{ModelsURL: modelURL.String(), Model: "small"}).Handler())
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
