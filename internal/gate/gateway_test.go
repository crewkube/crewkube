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
	"bufio"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4/jwt"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/protocol"
)

type admitFunc func(namespace, sa, provider string) (bool, error)

func (f admitFunc) Admits(_ context.Context, namespace, sa, provider string) (bool, error) {
	return f(namespace, sa, provider)
}

type gatewayEnv struct {
	url, keyFile string
	key          *ecdsa.PrivateKey
	srv          *httptest.Server
}

// newGatewayEnv serves a gateway for namespace shop with the providers openai (key in a file,
// bearer) and claude (x-api-key); only the ServiceAccount triage is admitted, and only to openai.
func newGatewayEnv(t *testing.T, upstream http.Handler) *gatewayEnv {
	t.Helper()
	up := httptest.NewServer(upstream)
	t.Cleanup(up.Close)
	e := &gatewayEnv{keyFile: filepath.Join(t.TempDir(), "openai")}
	if err := os.WriteFile(e.keyFile, []byte("sk-one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	claudeKey := filepath.Join(t.TempDir(), "claude")
	_ = os.WriteFile(claudeKey, []byte("ak-one"), 0o600)
	cfg := fmt.Sprintf(`{"namespace":"shop","providers":{
		"openai":{"protocol":"openai-chat","upstream":%q,"keyHeader":"Authorization","keyFile":%q},
		"claude":{"protocol":"anthropic-messages","upstream":%q,"keyHeader":"x-api-key","keyFile":%q}}}`,
		up.URL+"/v1", e.keyFile, up.URL, claudeKey)
	path := filepath.Join(t.TempDir(), "config.json")
	_ = os.WriteFile(path, []byte(cfg), 0o600)
	f, err := ReadGatewayFile(path)
	if err != nil {
		t.Fatal(err)
	}
	e.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	verifier := oidc.NewVerifier(issuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&e.key.PublicKey}},
		&oidc.Config{ClientID: GatewayAudience("shop"), SupportedSigningAlgs: []string{oidc.ES256}})
	g := NewGateway(f, verifier, admitFunc(func(ns, sa, provider string) (bool, error) {
		if sa == "broken" {
			return false, errors.New("api server down")
		}
		return ns == "shop" && sa == "triage" && provider == "openai", nil
	}))
	e.srv = httptest.NewServer(g.Handler())
	t.Cleanup(e.srv.Close)
	e.url = e.srv.URL
	return e
}

func (e *gatewayEnv) token(t *testing.T, subject string) string {
	return token(t, e.key, func(c *jwt.Claims) {
		c.Subject, c.Audience = subject, jwt.Audience{GatewayAudience("shop")}
	})
}

func gatewayCall(t *testing.T, url, bearer string, headers ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"model":"gpt"}`))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

func TestGatewayAuthenticatesAndSwapsTheKey(t *testing.T) {
	seen := make(chan http.Header, 10)
	e := newGatewayEnv(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header.Clone()
		h.Set("X-Path", r.URL.Path)
		seen <- h
		_, _ = io.WriteString(w, `{"id":"answer"}`)
	}))
	triage := e.token(t, "system:serviceaccount:shop:triage")

	for name, tc := range map[string]struct {
		path, bearer string
		status       int
		code         string
	}{
		"no token":            {"/providers/openai/chat/completions", "", 401, protocol.Unauthenticated},
		"wrong audience":      {"/providers/openai/chat/completions", token(t, e.key, nil), 401, protocol.Unauthenticated},
		"other namespace":     {"/providers/openai/chat/completions", e.token(t, "system:serviceaccount:other:triage"), 403, protocol.Forbidden},
		"not admitted":        {"/providers/openai/chat/completions", e.token(t, "system:serviceaccount:shop:stranger"), 403, protocol.Forbidden},
		"provider not used":   {"/providers/claude/v1/messages", triage, 403, protocol.Forbidden},
		"lookup fails":        {"/providers/openai/chat/completions", e.token(t, "system:serviceaccount:shop:broken"), 503, protocol.ModelUnavailable},
		"unknown provider":    {"/providers/nope/chat/completions", triage, 404, protocol.NotFound},
		"route not forwarded": {"/providers/openai/files", triage, 404, protocol.NotFound},
	} {
		t.Run(name, func(t *testing.T) {
			resp, body := gatewayCall(t, e.url+tc.path, tc.bearer)
			if resp.StatusCode != tc.status || !strings.Contains(body, `"code":"`+tc.code+`"`) {
				t.Errorf("got %d %s", resp.StatusCode, body)
			}
		})
	}
	if len(seen) != 0 {
		t.Fatal("refused requests must not reach the provider")
	}

	resp, body := gatewayCall(t, e.url+"/providers/openai/chat/completions", triage, "X-Api-Key", "smuggled", "Openai-Organization", "org-1")
	if resp.StatusCode != 200 || body != `{"id":"answer"}` {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
	h := <-seen
	if h.Get("Authorization") != "Bearer sk-one" || h.Get("X-Api-Key") != "" || h.Get("X-Path") != "/v1/chat/completions" ||
		h.Get("Openai-Organization") != "org-1" {
		t.Errorf("the gate token is replaced by the key, other headers pass: %v", h)
	}

	// A rotated Secret takes effect without a restart.
	_ = os.WriteFile(e.keyFile, []byte("sk-two"), 0o600)
	gatewayCall(t, e.url+"/providers/openai/chat/completions", triage)
	if got := (<-seen).Get("Authorization"); got != "Bearer sk-two" {
		t.Errorf("after rotation: %s", got)
	}
}

func TestGatewayStreamsUnchanged(t *testing.T) {
	release := make(chan struct{})
	e := newGatewayEnv(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"delta\":\"Hel\"}\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	req, _ := http.NewRequest(http.MethodPost, e.url+"/providers/openai/chat/completions", strings.NewReader(`{"stream":true}`))
	req.Header.Set("Authorization", "Bearer "+e.token(t, "system:serviceaccount:shop:triage"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	r := bufio.NewReader(resp.Body)
	first, err := r.ReadString('\n')
	if err != nil || first != "data: {\"delta\":\"Hel\"}\n" {
		t.Fatalf("the first event arrives before the answer ends: %q %v", first, err)
	}
	close(release)
	rest, _ := io.ReadAll(r)
	if string(rest) != "\ndata: [DONE]\n\n" || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("rest: %q", rest)
	}
}

// A rollout of the gateway (its configuration is read only at start) lets a streamed answer finish:
// the server shuts down only after the call in flight has ended, and the answer arrives whole.
func TestGatewayShutdownFinishesStreamedAnswers(t *testing.T) {
	release := make(chan struct{})
	e := newGatewayEnv(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"delta\":\"Hel\"}\n\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "data: {\"delta\":\"lo\"}\n\ndata: [DONE]\n\n")
	}))
	req, _ := http.NewRequest(http.MethodPost, e.url+"/providers/openai/chat/completions", strings.NewReader(`{"stream":true}`))
	req.Header.Set("Authorization", "Bearer "+e.token(t, "system:serviceaccount:shop:triage"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	r := bufio.NewReader(resp.Body)
	if first, err := r.ReadString('\n'); err != nil || !strings.Contains(first, "Hel") {
		t.Fatalf("first event: %q %v", first, err)
	}
	stopped := make(chan error, 1)
	go func() { stopped <- e.srv.Config.Shutdown(context.Background()) }()
	select {
	case err := <-stopped:
		t.Fatalf("the server stopped with a call in flight: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	rest, err := io.ReadAll(r)
	if err != nil || string(rest) != "\ndata: {\"delta\":\"lo\"}\n\ndata: [DONE]\n\n" {
		t.Errorf("the answer was cut: %q %v", rest, err)
	}
	if err := <-stopped; err != nil {
		t.Error(err)
	}
}

func TestGatewayHealthAndDrain(t *testing.T) {
	g := NewGateway(&GatewayFile{Namespace: "shop"}, nil, nil)
	srv := httptest.NewServer(g.Handler())
	defer srv.Close()
	status := func(path string) int {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if status("/health/live") != 200 || status("/health/ready") != 200 {
		t.Fatal("healthy before drain")
	}
	g.Drain()
	if status("/health/ready") != 503 || status("/health/live") != 200 {
		t.Error("draining fails readiness only")
	}
	m := httptest.NewRecorder()
	g.Metrics().ServeHTTP(m, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if m.Code != 200 {
		t.Error("metrics")
	}
}

func TestReadGatewayFile(t *testing.T) {
	for name, tc := range map[string]struct{ content, want string }{
		"no namespace":     {`{"providers":{}}`, "namespace is required"},
		"relative url":     {`{"namespace":"n","providers":{"p":{"protocol":"openai-chat","upstream":"/v1"}}}`, "absolute URL"},
		"unknown protocol": {`{"namespace":"n","providers":{"p":{"protocol":"grpc","upstream":"http://x"}}}`, "unknown protocol"},
		"unknown header": {`{"namespace":"n","providers":{"p":{"protocol":"openai-chat","upstream":"http://x",` +
			`"keyFile":"/k","keyHeader":"Cookie"}}}`, "unknown key header"},
		"not json": {`{`, "unexpected end"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "c.json")
			_ = os.WriteFile(path, []byte(tc.content), 0o600)
			if _, err := ReadGatewayFile(path); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want %s", err, tc.want)
			}
		})
	}
	if _, err := ReadGatewayFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing file is an error")
	}
}

func TestProviderAdmits(t *testing.T) {
	p := &crewkubev1beta1.ModelProvider{}
	if ok, _ := ProviderAdmits(p, nil); !ok {
		t.Error("no access list admits every Agent")
	}
	p.Spec.Access = []crewkubev1beta1.ProviderAccess{
		{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"team": "support"}}},
		{AgentSelector: metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{
			{Key: "tier", Operator: metav1.LabelSelectorOpIn, Values: []string{"gold"}}}}},
	}
	for labels, want := range map[string]bool{"team=support": true, "tier=gold": true, "team=sales": false, "": false} {
		set := map[string]string{}
		if k, v, ok := strings.Cut(labels, "="); ok {
			set[k] = v
		}
		if ok, err := ProviderAdmits(p, set); ok != want || err != nil {
			t.Errorf("%q: %v %v", labels, ok, err)
		}
	}
	p.Spec.Access[0].AgentSelector.MatchExpressions = []metav1.LabelSelectorRequirement{{Key: "x", Operator: "Bogus"}}
	if _, err := ProviderAdmits(p, map[string]string{"tier": "gold"}); err == nil {
		t.Error("an invalid selector is an error")
	}
}

func TestKubernetesAdmitter(t *testing.T) {
	var calls atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer gateway-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		objects := map[string]any{
			"/apis/crewkube.com/v1beta1/namespaces/shop/agents/triage": crewkubev1beta1.Agent{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"team": "support"}},
				Spec:       crewkubev1beta1.AgentSpec{Model: crewkubev1beta1.ModelRef{Provider: "openai"}},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/agents/sales": crewkubev1beta1.Agent{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"team": "sales"}},
				Spec:       crewkubev1beta1.AgentSpec{Model: crewkubev1beta1.ModelRef{Provider: "openai"}},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/agents/profiled": crewkubev1beta1.Agent{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"team": "support"}},
				Spec:       crewkubev1beta1.AgentSpec{Profile: "small"},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/agents/noter": crewkubev1beta1.Agent{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"team": "support"}},
				Spec: crewkubev1beta1.AgentSpec{Model: crewkubev1beta1.ModelRef{Provider: "openai"},
					Memory: []crewkubev1beta1.MemoryRef{{Name: "closed"}, {Name: "notes"}}},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/agents/reader": crewkubev1beta1.Agent{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"team": "support"}},
				Spec: crewkubev1beta1.AgentSpec{Model: crewkubev1beta1.ModelRef{Provider: "openai"},
					Knowledge: []crewkubev1beta1.KnowledgeRef{{Name: "missing"}, {Name: "faq"}}},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/agentknowledges/faq": crewkubev1beta1.AgentKnowledge{
				Spec: crewkubev1beta1.AgentKnowledgeSpec{Embedding: &crewkubev1beta1.MemoryEmbedding{Provider: "embedder"},
					Access: []crewkubev1beta1.KnowledgeAccess{{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"team": "support"}}}}},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/agentmemories/notes": crewkubev1beta1.AgentMemory{
				Spec: crewkubev1beta1.AgentMemorySpec{Embedding: &crewkubev1beta1.MemoryEmbedding{Provider: "embedder"},
					Access: []crewkubev1beta1.MemoryAccess{{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"team": "support"}}}}},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/agentmemories/closed": crewkubev1beta1.AgentMemory{
				Spec: crewkubev1beta1.AgentMemorySpec{Embedding: &crewkubev1beta1.MemoryEmbedding{Provider: "other"},
					Access: []crewkubev1beta1.MemoryAccess{{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"team": "sales"}}}}},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/modelproviders/embedder": crewkubev1beta1.ModelProvider{},
			"/apis/crewkube.com/v1beta1/namespaces/shop/modelproviders/other":    crewkubev1beta1.ModelProvider{},
			"/apis/crewkube.com/v1beta1/namespaces/shop/agentprofiles/small": crewkubev1beta1.AgentProfile{
				Spec: crewkubev1beta1.AgentProfileSpec{Model: &crewkubev1beta1.ModelRef{Provider: "openai"}},
			},
			"/apis/crewkube.com/v1beta1/namespaces/shop/modelproviders/openai": crewkubev1beta1.ModelProvider{
				Spec: crewkubev1beta1.ModelProviderSpec{Access: []crewkubev1beta1.ProviderAccess{
					{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"team": "support"}}}}},
			},
		}
		if r.URL.Path == "/apis/crewkube.com/v1beta1/namespaces/shop/agents/flaky" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		o, ok := objects[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(o)
	}))
	defer api.Close()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "token"), []byte("gateway-token"), 0o600)
	a := &KubernetesAdmitter{client: &http.Client{Transport: &tokenTransport{file: filepath.Join(dir, "token"),
		base: http.DefaultTransport}}, apiURL: api.URL, ttl: time.Minute, cache: map[string]admission{}}

	for sa, want := range map[string]bool{"triage": true, "sales": false, "ghost": false, "profiled": true} {
		if ok, err := a.Admits(context.Background(), "shop", sa, "openai"); ok != want || err != nil {
			t.Errorf("%s: %v %v", sa, ok, err)
		}
	}
	if ok, _ := a.Admits(context.Background(), "shop", "triage", "claude"); ok {
		t.Error("an Agent is admitted only to the provider it uses")
	}
	// A vector memory or knowledge that grants the Agent access admits it to its embedding provider, and only then.
	for who, want := range map[string]bool{"noter/embedder": true, "noter/other": false, "triage/embedder": false,
		"reader/embedder": true, "reader/other": false} {
		sa, provider, _ := strings.Cut(who, "/")
		if ok, err := a.Admits(context.Background(), "shop", sa, provider); ok != want || err != nil {
			t.Errorf("%s: %v %v", who, ok, err)
		}
	}
	before := calls.Load()
	if ok, _ := a.Admits(context.Background(), "shop", "triage", "openai"); !ok || calls.Load() != before {
		t.Error("a recent answer comes from the cache")
	}
	if _, err := a.Admits(context.Background(), "shop", "flaky", "openai"); err == nil {
		t.Error("an API server error is an error, not a refusal")
	}
	if _, err := NewKubernetesAdmitter(api.URL, filepath.Join(dir, "missing-ca"), "token"); err == nil {
		t.Error("a missing CA file is an error")
	}
}

func TestTokenReviewVerifier(t *testing.T) {
	var reviews atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apis/authentication.k8s.io/v1/tokenreviews" || r.Header.Get("Authorization") != "Bearer gate-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		reviews.Add(1)
		var review struct {
			Spec struct {
				Token     string   `json:"token"`
				Audiences []string `json:"audiences"`
			} `json:"spec"`
		}
		_ = json.NewDecoder(r.Body).Decode(&review)
		status := map[string]any{"authenticated": false}
		switch review.Spec.Token {
		case "good":
			status = map[string]any{"authenticated": true, "audiences": review.Spec.Audiences,
				"user": map[string]any{"username": "system:serviceaccount:shop:web"}}
		case "other-audience":
			status = map[string]any{"authenticated": true, "audiences": []string{"elsewhere"}}
		case "broken":
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": status})
	}))
	defer api.Close()
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "token"), []byte("gate-token"), 0o600)
	v := &TokenReviewVerifier{apiURL: api.URL, audience: "crewkube.com/shop", valid: map[[32]byte]reviewed{},
		client: &http.Client{Transport: &tokenTransport{file: filepath.Join(dir, "token"), base: http.DefaultTransport}}}

	tok, err := v.Verify(context.Background(), "good")
	if err != nil || tok.Subject != "system:serviceaccount:shop:web" {
		t.Fatalf("%v %v", tok, err)
	}
	if _, err := v.Verify(context.Background(), "good"); err != nil || reviews.Load() != 1 {
		t.Errorf("a recent result is reused: %v, %d reviews", err, reviews.Load())
	}
	for _, bad := range []string{"forged", "other-audience", "broken"} {
		if _, err := v.Verify(context.Background(), bad); err == nil {
			t.Errorf("%s: accepted", bad)
		}
	}
	if _, err := NewTokenReviewVerifier(api.URL, filepath.Join(dir, "missing-ca"), "token", "a"); err == nil {
		t.Error("a missing CA file is an error")
	}
}

type fixedVerifier string

func (f fixedVerifier) Verify(context.Context, string) (*oidc.IDToken, error) {
	return &oidc.IDToken{Subject: string(f)}, nil
}

func TestSwitchingVerifierMovesToLocalKeys(t *testing.T) {
	var tries atomic.Int32
	v := NewSwitchingVerifier(t.Context(), fixedVerifier("review"), 10*time.Millisecond, func(context.Context) (Verifier, error) {
		if tries.Add(1) < 3 {
			return nil, errors.New("keys unreachable")
		}
		return fixedVerifier("local"), nil
	})
	if id, _ := v.Verify(t.Context(), "x"); id.Subject != "review" {
		t.Fatalf("starts with the fallback, got %s", id.Subject)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if id, _ := v.Verify(t.Context(), "x"); id.Subject == "local" {
			if n := tries.Load(); n != 3 {
				t.Errorf("stops trying after the switch: %d tries", n)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("never switched to local verification")
}
