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

// Fuzz targets for what reaches the gate from outside the Pod: run them with
// go test ./internal/gate -run '^$' -fuzz FuzzPublic -fuzztime 5m; make check runs their seeds.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// FuzzPublic sends one request of any shape to the gate's public routes with a valid caller token: the
// gate never panics, and every refusal is an RFC 9457 problem with a stable code.
func FuzzPublic(f *testing.F) {
	e := newEnv(f, options{})
	bearer := "Bearer " + token(f, e.key, nil)
	for _, s := range []struct{ method, path, budget, chain, user, contentType, body string }{
		{"POST", "/v1/interfaces/ask/v1", "", "", "", "application/json", `{"prompt":"hi"}`},
		{"POST", "/v1/interfaces/ask/v1", "duration=40s, depth=2, toolCalls=10", "shop/a,shop/b", "alice", "application/json", `{"prompt":"x"}`},
		{"POST", "/v1/interfaces/ask/v1", "cost=1.50", "", "", "application/json", `{"prompt":{"nested":[1,2,3]}}`},
		{"POST", "/v1/interfaces/ask/v1", "", "", "", "application/json", `{"prompt":"x","file":{"uri":"s3://b/shop/a/r/../x","mediaType":"text/plain","size":1,"digest":"sha256:0"}}`},
		{"POST", "/v1/interfaces/classify/v1", "", "", "", "application/json", `{"text":"x"}`},
		{"POST", "/v1/interfaces/ask/v9", "", "", "", "text/plain", `not json`},
		{"POST", "/mcp", "", "", "", "application/json", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`},
		{"POST", "/mcp", "", "", "", "application/json", `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ask_v1","arguments":{"prompt":"x"}}}`},
		{"POST", "/a2a", "", "", "", "application/json", `{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"role":"ROLE_USER","parts":[{"text":"hi"}]}}}`},
		{"GET", "/v1/runs/abc", "", "", "", "", ""},
		{"GET", "/v1/runs/abc/artifacts/report.md", "", "", "", "", ""},
		{"GET", "/v1/sessions/s1", "", "", "", "", ""},
		{"DELETE", "/v1/memory/notes", "", "", "", "", ""},
		{"POST", "/v1/runs/abc:cancel", "", "", "", "", ""},
	} {
		f.Add(s.method, s.path, s.budget, s.chain, s.user, s.contentType, s.body)
	}
	handler := e.gate.Public()
	f.Fuzz(func(t *testing.T, method, path, budget, chain, user, contentType, body string) {
		if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, " \r\n\t#?") || !validMethod(method) {
			return // not a request line net/http would accept
		}
		req, err := http.NewRequest(method, "http://gate"+path, strings.NewReader(body))
		if err != nil {
			return // not a URL a client could send
		}
		req.Header.Set("Authorization", bearer)
		for name, value := range map[string]string{budgetHeader: budget, callChainHeader: chain, "Crewkube-User": user,
			"Content-Type": contentType} {
			if value != "" && validHeaderValue(value) {
				req.Header.Set(name, value)
			}
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code < 400 || w.Code == http.StatusNotFound || w.Code == http.StatusMethodNotAllowed ||
			w.Code == http.StatusMovedPermanently || w.Code == http.StatusTemporaryRedirect {
			return // the mux's own answers carry no problem body
		}
		var problem struct {
			Code string `json:"code"`
		}
		if strings.HasPrefix(w.Header().Get("Content-Type"), "application/problem+json") {
			if err := json.Unmarshal(w.Body.Bytes(), &problem); err != nil || problem.Code == "" {
				t.Fatalf("%s %s: %d with a problem body without a code: %q", method, path, w.Code, w.Body.String())
			}
		}
		if w.Code >= 500 && w.Code != http.StatusServiceUnavailable && w.Code != http.StatusBadGateway &&
			w.Code != http.StatusGatewayTimeout && w.Code != http.StatusNotImplemented {
			t.Fatalf("%s %s: unexpected %d: %q", method, path, w.Code, w.Body.String())
		}
	})
}

func validMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

// validHeaderValue is what net/http sends: no control characters but tab.
func validHeaderValue(v string) bool {
	for _, c := range []byte(v) {
		if c < 0x20 && c != '\t' || c == 0x7f {
			return false
		}
	}
	return true
}

// FuzzBudget reads any Crewkube-Budget header: it never panics, and what it accepts has no negative limit.
func FuzzBudget(f *testing.F) {
	for _, s := range []string{"", "duration=40s, depth=2, toolCalls=10", "cost=0.25", "tokens=-1", "depth=99999999999999999999",
		"duration=-1s", "a=b=c,,=", "cost=1e9"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, header string) {
		in, err := parseBudget(header)
		if err != nil {
			return
		}
		for k, v := range in.limits {
			if v < 0 {
				t.Fatalf("%q: negative limit %s=%d", header, k, v)
			}
		}
		if in.depth < -1 || in.duration < -1 {
			t.Fatalf("%q: depth %d, duration %v", header, in.depth, in.duration)
		}
	})
}

// FuzzCallChain reads any Crewkube-Call-Chain header: the chain it sends on is bounded and ends with this agent.
func FuzzCallChain(f *testing.F) {
	g := &Gate{cfg: Config{Agent: agentConfig()}}
	self := g.cfg.Agent.Agent.Namespace + "/" + g.cfg.Agent.Agent.Name
	for _, s := range []string{"", "shop/a", "shop/a, " + self, strings.Repeat("x/y,", 100), " , ,"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, header string) {
		chain, _ := g.callChain(header)
		parts := strings.Split(chain, ",")
		if len(parts) > maxChain+1 || parts[len(parts)-1] != self {
			t.Fatalf("%q: chain %q", header, chain)
		}
	})
}

// FuzzArtifactReference reads artifact references from any input: a reference names an object only
// under this namespace, in four plain segments.
func FuzzArtifactReference(f *testing.F) {
	g := &Gate{cfg: Config{Agent: agentConfig(), Artifacts: &s3Artifacts{bucket: "b"}}}
	ns := g.cfg.Agent.Agent.Namespace
	for _, s := range []string{
		`{"uri":"s3://b/` + ns + `/a/r/report.md","mediaType":"text/plain","size":1,"digest":"sha256:0"}`,
		`[{"uri":"s3://b/` + ns + `/a/../report.md","mediaType":"x","size":1,"digest":"d"}]`,
		`{"uri":"s3://b/` + ns + `/a/r/..","mediaType":"x","size":1,"digest":"d"}`,
		`{"uri":"s3://b/other/a/r/x","mediaType":"x","size":1,"digest":"d"}`,
		`{"deep":{"deeper":[{"uri":"s3://b/` + ns + `//r/x","mediaType":"x","size":1,"digest":"d"}]}}`,
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, input string) {
		for _, ref := range artifactRefs(json.RawMessage(input)) {
			key, ok := g.keyOf(ref.URI)
			if !ok {
				continue
			}
			parts := strings.Split(key, "/")
			if len(parts) != 4 || parts[0] != ns {
				t.Fatalf("%q: key %q", ref.URI, key)
			}
			for _, p := range parts {
				if p == "" || p == "." || p == ".." {
					t.Fatalf("%q: key %q has a segment %q", ref.URI, key, p)
				}
			}
		}
	})
}
