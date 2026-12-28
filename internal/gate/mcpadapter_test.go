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
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/crewkube/crewkube/test/fakeissuer"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// The test agent is shop/support: caller tokens of a named issuer need this audience.
const supportAudience = "crewkube.com/shop/support"

// issuerEnv is a gate whose ask/v1 admits the users of the issuer "login" in the group support.
func issuerEnv(t *testing.T, replies ...fakemodel.Reply) (*env, *fakeissuer.Issuer, RunStore) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "issuers.json")
	is := newIssuer(t)
	trustNamedIssuer(t, file, is, "login")
	store := newMemStore()
	e := newEnv(t, options{userIssuers: NewUserIssuers(file), issuerCallers: []string{"issuer:login#support"},
		runs: store, pod: "pod-a"}, replies...)
	return e, is, store
}

func groupToken(t *testing.T, is *fakeissuer.Issuer, aud string, groups ...string) string {
	t.Helper()
	tok, err := is.Token("alice", aud, time.Hour, groups...)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestIssuerCallers(t *testing.T) {
	e, is, store := issuerEnv(t, fakemodel.Reply{Text: "for alice"})
	good := groupToken(t, is, supportAudience, "staff", "support")
	if resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", good, `{"prompt":"hi"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("an admitted issuer caller: %d %s", resp.StatusCode, body)
	}
	// The token's user is the caller and a verified user: the run records both.
	status, id, _ := asyncCall(t, e, good, nil)
	if status != http.StatusAccepted {
		t.Fatalf("async: %d", status)
	}
	if r, _ := store.Get(context.Background(), id); r.Spec.Caller != "issuer:login:alice" || r.Spec.User != "alice" ||
		r.Spec.UserIssuer != is.URL {
		t.Errorf("run: caller %q user %q issuer %q", r.Spec.Caller, r.Spec.User, r.Spec.UserIssuer)
	}
	for name, c := range map[string]struct {
		token   string
		url     string
		headers map[string]string
		status  int
	}{
		"another group":        {groupToken(t, is, supportAudience, "staff"), "ask/v1", nil, http.StatusForbidden},
		"no groups":            {groupToken(t, is, supportAudience), "ask/v1", nil, http.StatusForbidden},
		"another interface":    {good, "classify/v1", nil, http.StatusForbidden},
		"the login audience":   {groupToken(t, is, loginAudience, "support"), "ask/v1", nil, http.StatusUnauthorized},
		"another agent":        {groupToken(t, is, "crewkube.com/shop/other", "support"), "ask/v1", nil, http.StatusUnauthorized},
		"another issuer":       {groupToken(t, newIssuer(t), supportAudience, "support"), "ask/v1", nil, http.StatusUnauthorized},
		"another user header":  {good, "ask/v1", map[string]string{"Crewkube-User": "bob"}, http.StatusBadRequest},
		"a second user token":  {good, "ask/v1", map[string]string{userTokenHeader: good}, http.StatusBadRequest},
		"the same user header": {good, "ask/v1", map[string]string{"Crewkube-User": "alice"}, http.StatusOK},
	} {
		req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/interfaces/"+c.url, strings.NewReader(`{"prompt":"hi"}`))
		req.Header.Set("Authorization", "Bearer "+c.token)
		for k, v := range c.headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != c.status {
			t.Errorf("%s: %d, want %d", name, resp.StatusCode, c.status)
		}
	}
	// An issuer without a name in the trusted list admits nobody.
	unnamed := filepath.Join(t.TempDir(), "issuers.json")
	trustIssuer(t, unnamed, is)
	e2 := newEnv(t, options{userIssuers: NewUserIssuers(unnamed), issuerCallers: []string{"issuer:login"}})
	if resp, _ := call(t, e2.public.URL+"/v1/interfaces/ask/v1", good, `{"prompt":"hi"}`); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("an unnamed issuer: %d", resp.StatusCode)
	}
}

func TestProtectedResourceMetadata(t *testing.T) {
	e, is, _ := issuerEnv(t)
	resp, err := http.Get(e.public.URL + protectedResourcePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var m struct {
		Resource string   `json:"resource"`
		Servers  []string `json:"authorization_servers"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&m)
	if resp.StatusCode != http.StatusOK || m.Resource != supportAudience || !slices.Equal(m.Servers, []string{is.URL}) {
		t.Errorf("metadata: %d %+v", resp.StatusCode, m)
	}
	plain := newEnv(t, options{})
	if resp, _ := http.Get(plain.public.URL + protectedResourcePath); resp.StatusCode != http.StatusNotFound {
		t.Errorf("an agent without issuer callers: %d", resp.StatusCode)
	}
}

// mcpCaller opens an MCP session to the gate's MCP adapter with the given token.
func mcpCaller(t *testing.T, e *env, token string) (*mcp.ClientSession, error) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "caller", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: e.public.URL + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{token}}, DisableStandaloneSSE: true}, nil)
	if err == nil {
		t.Cleanup(func() { _ = session.Close() })
	}
	return session, err
}

func toolNames(t *testing.T, s *mcp.ClientSession) []string {
	t.Helper()
	list, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(list.Tools))
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func TestMCPAdapter(t *testing.T) {
	e, is, _ := issuerEnv(t, fakemodel.Reply{Text: "over MCP"})
	// A ServiceAccount caller of both interfaces.
	sa, err := mcpCaller(t, e, token(t, e.key, nil))
	if err != nil {
		t.Fatal(err)
	}
	if names := toolNames(t, sa); !slices.Equal(names, []string{"ask_v1", "classify_v1"}) {
		t.Errorf("tools: %v", names)
	}
	res, err := sa.CallTool(t.Context(), &mcp.CallToolParams{Name: "ask_v1", Arguments: map[string]any{"prompt": "hi"}})
	if err != nil || res.IsError || !strings.Contains(toJSON(t, res.StructuredContent), "over MCP") {
		t.Fatalf("call: %+v %v", res, err)
	}
	// The interface's input check, as a result the client can act on.
	res, err = sa.CallTool(t.Context(), &mcp.CallToolParams{Name: "ask_v1", Arguments: map[string]any{"wrong": 1}})
	if err != nil || !res.IsError || !strings.Contains(toJSON(t, res.Content), "InvalidInput") {
		t.Errorf("invalid input: %+v %v", res, err)
	}
	m := scrape(t, e.gate)
	for _, want := range []string{`crewkube_gate_adapter_calls_total{adapter="mcp",status="200"} 1`,
		`crewkube_gate_adapter_calls_total{adapter="mcp",status="400"} 1`} {
		if !strings.Contains(m, want) {
			t.Errorf("metrics have no %s", want)
		}
	}

	// An issuer caller sees only what it may call.
	user, err := mcpCaller(t, e, groupToken(t, is, supportAudience, "support"))
	if err != nil {
		t.Fatal(err)
	}
	if names := toolNames(t, user); !slices.Equal(names, []string{"ask_v1"}) {
		t.Errorf("issuer caller's tools: %v", names)
	}

	// Without a valid token: 401, naming where the protected resource metadata is.
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/mcp", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+groupToken(t, is, loginAudience, "support"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized ||
		!strings.Contains(resp.Header.Get("WWW-Authenticate"), `resource_metadata="http://`) {
		t.Errorf("wrong audience: %d %q", resp.StatusCode, resp.Header.Get("WWW-Authenticate"))
	}
}
