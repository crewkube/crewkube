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
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4/jwt"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

type admitToolFunc func(namespace, sa, toolProvider string) (string, error)

func (f admitToolFunc) AdmitsTool(_ context.Context, namespace, sa, toolProvider string) (string, error) {
	return f(namespace, sa, toolProvider)
}

func TestEgressAllowed(t *testing.T) {
	office := []netip.Prefix{netip.MustParsePrefix("10.20.0.0/16"), netip.MustParsePrefix("127.0.0.0/8")}
	for addr, want := range map[string]bool{
		"93.184.215.14": true, "2606:4700::1111": true, "::ffff:93.184.215.14": true, "64:ff9b::5db8:d70e": true,
		"10.20.1.2":                    true, // a configured private network
		"10.21.1.2":                    false,
		"172.18.0.3":                   false,
		"192.168.1.1":                  false,
		"127.0.0.1":                    false, // loopback, even inside a configured network
		"::1":                          false,
		"169.254.169.254":              false, // cloud metadata
		"fd00:ec2::254":                false, // cloud metadata over IPv6
		"100.100.100.200":              false, // shared address space, also metadata
		"::ffff:10.21.1.2":             false,
		"64:ff9b::a9fe:a9fe":           false, // NAT64 of 169.254.169.254
		"0.0.0.0":                      false,
		"::":                           false,
		"224.0.0.1":                    false,
		"fe80::1":                      false,
		"198.18.0.1":                   false,
		"240.0.0.1":                    false,
		"2002:a9fe:a9fe::1":            false, // 6to4 embedding 169.254.169.254
		"2001:db8::1":                  false,
		"255.255.255.255":              false,
		"203.0.113.9":                  false,
		"2001:0:4136:e378:8000::1":     false, // Teredo
		"fc00::1":                      false,
		"ff02::1":                      false,
		"192.0.0.8":                    false,
		"100.64.0.1":                   false,
		"2a00:1450:4001:82b::200e":     true,
		"::ffff:169.254.169.254":       false,
		"64:ff9b:1::a00:1":             false,
		"192.0.2.1":                    false,
		"198.51.100.1":                 false,
		"2600:1f18:abcd::1":            true,
		"8.8.8.8":                      true,
		"1.1.1.1":                      true,
		"10.20.255.255":                true,
		"127.0.0.53":                   false,
		"169.254.0.1":                  false,
		"172.16.0.1":                   false,
		"172.31.255.255":               false,
		"172.32.0.1":                   true,
		"11.0.0.1":                     true,
		"192.169.0.1":                  true,
		"100.128.0.1":                  true,
		"9.255.255.255":                true,
		"2001:4860:4860::8888":         true,
		"fec0::1":                      false, // site-local, deprecated
		"::ffff:0:a9fe:a9fe":           false, // IPv4-translated
		"100::1":                       false, // discard-only
		"2001:2::1":                    false, // benchmarking
		"2001:10::1":                   false, // ORCHID
		"3fff::1":                      false, // documentation
		"5f00::1":                      false, // SRv6 SIDs
		"::1.2.3.4":                    false, // IPv4-compatible
		"2620:0:2d0:200::7":            true,
		"2001:500:88:200::8":           true,
		"2001:4:112::1":                false, // AS112
		"2001:20::1":                   false, // ORCHIDv2
		"2001:3::1":                    false, // AMT
		"2001:1::1":                    false,
		"2001:1:0:0:0:0:0:2":           false,
		"64:ff9b::808:808":             true, // NAT64 of 8.8.8.8
		"64:ff9b::7f00:1":              false,
		"::ffff:127.0.0.1":             false,
		"0:0:0:0:0:ffff:192.168.0.1":   false,
		"2001:db8:85a3::8a2e:370:7334": false,
	} {
		if got := egressAllowed(netip.MustParseAddr(addr), office); got != want {
			t.Errorf("%s: got %v, want %v", addr, got, want)
		}
	}
}

type egressEnv struct {
	url string
	key *ecdsa.PrivateKey
	g   *EgressGateway
}

// newEgressEnv serves an egress gateway for namespace shop with ToolProvider search on upstream;
// only the ServiceAccount triage is admitted to it.
func newEgressEnv(t *testing.T, upstream *httptest.Server) *egressEnv {
	t.Helper()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	_ = os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}), 0o600)
	key := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(key, []byte("outside-key\n"), 0o600)
	path := filepath.Join(t.TempDir(), "config.json")
	_ = os.WriteFile(path, fmt.Appendf(nil, `{"namespace":"shop","caFile":%q,
		"toolProviders":{"search":{"url":%q,"credentialFile":%q,"credentialHeader":"X-Api-Key"}}}`,
		ca, upstream.URL+"/mcp?v=1", key), 0o600)
	f, err := ReadEgressFile(path)
	if err != nil {
		t.Fatal(err)
	}
	e := &egressEnv{}
	e.key, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	verifier := oidc.NewVerifier(issuer, &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&e.key.PublicKey}},
		&oidc.Config{ClientID: EgressAudience("shop"), SupportedSigningAlgs: []string{oidc.ES256}})
	e.g, err = NewEgressGateway(f, verifier, admitToolFunc(func(ns, sa, tp string) (string, error) {
		if sa == "broken" {
			return "", errors.New("api server down")
		}
		if ns == "shop" && sa == "triage" && tp == "search" {
			return "", nil
		}
		return "not admitted", nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(e.g.Handler())
	t.Cleanup(srv.Close)
	e.url = srv.URL
	return e
}

func (e *egressEnv) token(t *testing.T, subject string) string {
	return token(t, e.key, func(c *jwt.Claims) {
		c.Subject, c.Audience = subject, jwt.Audience{EgressAudience("shop")}
	})
}

func TestEgressGatewayForwardsOnlyToTheToolProvider(t *testing.T) {
	seen := make(chan *http.Request, 10)
	up := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- r.Clone(context.Background())
		w.Header().Set("Mcp-Session-Id", "s1")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
	}))
	defer up.Close()
	e := newEgressEnv(t, up)
	triage := e.token(t, "system:serviceaccount:shop:triage")

	for name, tc := range map[string]struct {
		path, bearer string
		status       int
		code         string
	}{
		"no token":         {"/toolproviders/search", "", 401, protocol.Unauthenticated},
		"wrong audience":   {"/toolproviders/search", token(t, e.key, nil), 401, protocol.Unauthenticated},
		"other namespace":  {"/toolproviders/search", e.token(t, "system:serviceaccount:other:triage"), 403, protocol.Forbidden},
		"not admitted":     {"/toolproviders/search", e.token(t, "system:serviceaccount:shop:stranger"), 403, protocol.Forbidden},
		"lookup fails":     {"/toolproviders/search", e.token(t, "system:serviceaccount:shop:broken"), 503, protocol.ToolFailed},
		"unknown":          {"/toolproviders/other", triage, 404, protocol.NotFound},
		"no URL from path": {"/toolproviders/search/evil.example.com", triage, 404, ""},
	} {
		t.Run(name, func(t *testing.T) {
			resp, body := gatewayCall(t, e.url+tc.path, tc.bearer)
			if resp.StatusCode != tc.status || tc.code != "" && !strings.Contains(body, tc.code) {
				t.Errorf("got %d %s", resp.StatusCode, body)
			}
		})
	}
	if len(seen) != 0 {
		t.Fatalf("refused calls reached the ToolProvider")
	}

	// The test server listens on loopback, which the real transport refuses; trust it here.
	refused, body := gatewayCall(t, e.url+"/toolproviders/search", triage)
	if refused.StatusCode != 502 || !strings.Contains(body, "private network") {
		t.Errorf("loopback: got %d %s", refused.StatusCode, body)
	}
	e.g.transport = up.Client().Transport
	resp, body := gatewayCall(t, e.url+"/toolproviders/search", triage, "Mcp-Session-Id", "s0", "Cookie", "c=1")
	if resp.StatusCode != 200 || resp.Header.Get("Mcp-Session-Id") != "s1" {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
	r := <-seen
	if r.URL.Path != "/mcp" || r.URL.RawQuery != "v=1" || r.Header.Get("Authorization") != "" ||
		r.Header.Get("Cookie") != "" || r.Header.Get("Mcp-Session-Id") != "s0" || r.Header.Get("X-Api-Key") != "outside-key" {
		t.Errorf("forwarded %s %v", r.URL, r.Header)
	}

	getCard := func() int {
		req, _ := http.NewRequest(http.MethodGet, e.url+"/toolproviders/search/agent-card", nil)
		req.Header.Set("Authorization", "Bearer "+triage)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := getCard(); got != 404 {
		t.Errorf("an MCP ToolProvider has no card: %d", got)
	}
	// An A2A ToolProvider's card comes from its own card URL, never from an address in the request.
	tp := e.g.file.ToolProviders["search"]
	tp.card, _ = url.Parse(up.URL + "/.well-known/agent-card.json")
	e.g.file.ToolProviders["search"] = tp
	if got := getCard(); got != 200 {
		t.Fatalf("card: got %d", got)
	}

	if r := <-seen; r.URL.Path != "/.well-known/agent-card.json" || r.Header.Get("X-Api-Key") != "outside-key" {
		t.Errorf("card forwarded %s %v", r.URL, r.Header)
	}
}

func TestReadEgressFile(t *testing.T) {
	for _, cfg := range []string{
		`{"toolProviders":{}}`,
		`{"namespace":"shop","toolProviders":{"x":{"url":"http://plain.example.com/mcp"}}}`,
		`{"namespace":"shop","toolProviders":{"x":{"url":"/relative"}}}`,
		`{"namespace":"shop","privateNetworks":["10.0.0.0"]}`,
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		_ = os.WriteFile(path, []byte(cfg), 0o600)
		if _, err := ReadEgressFile(path); err == nil {
			t.Errorf("%s: no error", cfg)
		}
	}
}

// The check runs on the address the transport connects to, after resolution: a name that resolves
// to loopback is refused, whatever it looked like before.
func TestEgressTransportChecksResolvedAddresses(t *testing.T) {
	up := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer up.Close()
	_, port, _ := strings.Cut(strings.TrimPrefix(up.URL, "https://"), ":")
	req, _ := http.NewRequest(http.MethodGet, "https://localhost:"+port+"/mcp", nil)
	_, err := egressTransport(nil, nil).RoundTrip(req)
	if !errors.Is(err, errBlockedAddress) {
		t.Errorf("got %v, want the address refused", err)
	}
}

func TestEgressHostAllowed(t *testing.T) {
	patterns := []string{"api.example.com", "*.search.example", "hooks.example.org:8443"}
	for u, want := range map[string]bool{
		"https://api.example.com/mcp":        true,
		"https://API.example.com:9000/mcp":   true, // no port in the pattern: any port
		"https://x.api.example.com/mcp":      false,
		"https://eu.search.example/mcp":      true,
		"https://a.b.search.example/mcp":     true,
		"https://search.example/mcp":         false, // *. names only what is under it
		"https://evilsearch.example/mcp":     false,
		"https://hooks.example.org:8443/mcp": true,
		"https://hooks.example.org/mcp":      false, // 443
		"://bad":                             false,
	} {
		if got := EgressHostAllowed(patterns, u); got != want {
			t.Errorf("%s: %v", u, got)
		}
	}
}

func TestAdmitsToolChecksHardEgressRules(t *testing.T) {
	const base = "/apis/crewkube.com/v1alpha1/namespaces/shop/"
	team := func(v string) metav1.LabelSelector {
		return metav1.LabelSelector{MatchLabels: map[string]string{"team": v}}
	}
	tool := []crewkubev1alpha1.Tool{{Name: "find", Target: crewkubev1alpha1.ToolTarget{
		ToolProvider: &crewkubev1alpha1.ToolProviderTarget{Name: "search"}}}}
	objects := map[string]any{
		base + "agents/triage": crewkubev1alpha1.Agent{Labels: map[string]string{"team": "support"},
			Spec: crewkubev1alpha1.AgentSpec{Tools: tool}},
		base + "agents/sales": crewkubev1alpha1.Agent{Labels: map[string]string{"team": "sales"},
			Spec: crewkubev1alpha1.AgentSpec{Tools: tool}},
		base + "agents/idle":          crewkubev1alpha1.Agent{},
		base + "toolproviders/search": crewkubev1alpha1.ToolProvider{Spec: crewkubev1alpha1.ToolProviderSpec{URL: "https://mcp.search.example/mcp"}},
		base + "agentpolicies": crewkubev1alpha1.AgentPolicyList{Items: []crewkubev1alpha1.AgentPolicy{
			{Name: "soft", Spec: crewkubev1alpha1.AgentPolicySpec{
				Egress: &crewkubev1alpha1.EgressRule{Enforcement: crewkubev1alpha1.EnforcementSoft, AllowedHosts: []string{"none.example"}}}},
			{Name: "support-hosts", Spec: crewkubev1alpha1.AgentPolicySpec{AgentSelector: team("support"),
				Egress: &crewkubev1alpha1.EgressRule{Enforcement: crewkubev1alpha1.EnforcementHard, AllowedHosts: []string{"*.search.example"}}}},
			{Name: "sales-hosts", Spec: crewkubev1alpha1.AgentPolicySpec{AgentSelector: team("sales"),
				Egress: &crewkubev1alpha1.EgressRule{Enforcement: crewkubev1alpha1.EnforcementHard, AllowedHosts: []string{"crm.example"}}}},
		}},
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o, ok := objects[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(o)
	}))
	defer api.Close()
	a := &KubernetesAdmitter{client: api.Client(), apiURL: api.URL, ttl: time.Minute, cache: map[string]admission{}}
	for sa, want := range map[string]string{
		"triage": "", // a Soft rule never refuses a call
		"sales":  "AgentPolicy sales-hosts does not allow the host of ToolProvider search",
		"idle":   "Agent idle has no tool of ToolProvider search that admits it",
		"ghost":  "Agent ghost has no tool of ToolProvider search that admits it",
	} {
		if got, err := a.AdmitsTool(context.Background(), "shop", sa, "search"); got != want || err != nil {
			t.Errorf("%s: %q %v", sa, got, err)
		}
	}
}
