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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// userCall calls ask/v1 with the given user context headers and answers the status and problem code.
func userCall(t *testing.T, e *env, headers map[string]string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", strings.NewReader(`{"prompt":"4711?"}`))
	req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		return resp.StatusCode, ""
	}
	return resp.StatusCode, code(t, string(b))
}

func TestUserContextRefused(t *testing.T) {
	user := map[string]string{"Crewkube-User": "alice"}
	for name, c := range map[string]struct {
		o       options
		headers map[string]string
		status  int
		code    string
	}{
		"caller without assertsUser": {options{}, user, http.StatusForbidden, protocol.Forbidden},
		"issuer from such a caller":  {options{}, map[string]string{"Crewkube-User-Issuer": "https://login"}, http.StatusForbidden, protocol.Forbidden},
		"required and missing":       {options{asserts: true, requireUser: true}, nil, http.StatusBadRequest, protocol.UserContextRequired},
		"issuer without user":        {options{asserts: true}, map[string]string{"Crewkube-User-Issuer": "https://login"}, http.StatusBadRequest, protocol.InvalidInput},
		"not percent-encoded":        {options{asserts: true}, map[string]string{"Crewkube-User": "a%zz"}, http.StatusBadRequest, protocol.InvalidInput},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, c.o, fakemodel.Reply{Text: "hi"})
			if status, got := userCall(t, e, c.headers); status != c.status || got != c.code {
				t.Errorf("got %d %s, want %d %s", status, got, c.status, c.code)
			}
			if len(e.model.Requests()) != 0 {
				t.Error("a refused call must not reach the model")
			}
		})
	}
	e := newEnv(t, options{asserts: true, requireUser: true}, fakemodel.Reply{Text: "hi"})
	if status, got := userCall(t, e, user); status != http.StatusOK {
		t.Errorf("a trusted caller with a user: %d %s", status, got)
	}
}

func TestUserContextReachesToolsOnly(t *testing.T) {
	const user, issuer = "J%C3%BCrgen", "https://login.example.com"
	p := &peer{status: http.StatusOK, body: `{"status":"shipped"}`}
	srv := httptest.NewServer(p)
	defer srv.Close()
	audit := &lockedBuffer{}
	e := newEnv(t, options{tools: []Tool{lookupTool(t, srv.URL)}, audit: audit, asserts: true},
		fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "lookupOrder", Arguments: `{"orderId":"4711"}`}}},
		fakemodel.Reply{Text: "It shipped."},
		fakemodel.Reply{Text: "hi"})
	if status, got := userCall(t, e, map[string]string{"Crewkube-User": user, "Crewkube-User-Issuer": issuer}); status != http.StatusOK {
		t.Fatalf("got %d %s", status, got)
	}
	if r := p.seen()[0]; r.Header.Get("Crewkube-User") != user || r.Header.Get("Crewkube-User-Issuer") != issuer {
		t.Errorf("the tool got user %q issuer %q", r.Header.Get("Crewkube-User"), r.Header.Get("Crewkube-User-Issuer"))
	}
	for _, r := range e.model.Requests() {
		body, _ := json.Marshal(r.Body)
		if strings.Contains(string(body), "rgen") || r.Header.Get("Crewkube-User") != "" {
			t.Error("the user must never reach the model")
		}
		if r.Header.Get("Cache-Control") != "no-store" {
			t.Errorf("model call of a run with a user: Cache-Control %q", r.Header.Get("Cache-Control"))
		}
	}
	if lines, _ := json.Marshal(audit.lines(t)); strings.Contains(string(lines), "rgen") {
		t.Error("the user must not be in the audit line")
	}

	// Without a user, nothing is sent and the model may cache.
	if status, got := userCall(t, e, nil); status != http.StatusOK {
		t.Fatalf("got %d %s", status, got)
	}
	if last := e.model.Requests()[2]; last.Header.Get("Cache-Control") == "no-store" {
		t.Error("no-store only for runs with a user")
	}
}
