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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakeissuer"
	"github.com/crewkube/crewkube/test/fakemodel"
)

const loginAudience = "crewkube-test"

// trustIssuer writes the issuer with its served keys to file, as the operator does.
func trustIssuer(t *testing.T, file string, is *fakeissuer.Issuer) { trustNamedIssuer(t, file, is, "") }

// trustNamedIssuer is trustIssuer with a name, so allowedCallers can admit its tokens.
func trustNamedIssuer(t *testing.T, file string, is *fakeissuer.Issuer, name string) {
	t.Helper()
	srv := httptest.NewServer(is.Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/keys")
	if err != nil {
		t.Fatal(err)
	}
	keys, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	b, _ := json.Marshal([]UserIssuer{{Name: name, Issuer: is.URL, Audience: loginAudience, UsernameClaim: "preferred_username", Keys: keys}})
	if err := os.WriteFile(file, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newIssuer(t *testing.T) *fakeissuer.Issuer {
	t.Helper()
	is, err := fakeissuer.New("https://login.example")
	if err != nil {
		t.Fatal(err)
	}
	return is
}

// userToken is a token of alice for aud.
func userToken(t *testing.T, is *fakeissuer.Issuer, aud string, ttl time.Duration) string {
	t.Helper()
	tok, err := is.Token("alice", aud, ttl)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func TestVerifiedUser(t *testing.T) {
	file := filepath.Join(t.TempDir(), "issuers.json")
	is := newIssuer(t)
	trustIssuer(t, file, is)
	// The caller is not trusted to assert users: a verified token needs no such trust.
	e := newEnv(t, options{userIssuers: NewUserIssuers(file), requireVerified: true}, fakemodel.Reply{Text: "ok"})
	good := userToken(t, is, loginAudience, time.Hour)

	forged := newIssuer(t) // the same issuer name, another key
	other, _ := fakeissuer.New("https://elsewhere.example")
	for name, c := range map[string]struct {
		headers map[string]string
		status  int
		code    string
	}{
		"verified":            {map[string]string{userTokenHeader: good}, http.StatusOK, ""},
		"verified, same user": {map[string]string{userTokenHeader: good, "Crewkube-User": "alice", "Crewkube-User-Issuer": is.URL}, http.StatusOK, ""},
		"no token":            {map[string]string{"Crewkube-User": "alice"}, http.StatusBadRequest, protocol.UserContextRequired},
		"forged":              {map[string]string{userTokenHeader: userToken(t, forged, loginAudience, time.Hour)}, http.StatusUnauthorized, protocol.Unauthenticated},
		"expired":             {map[string]string{userTokenHeader: userToken(t, is, loginAudience, -time.Minute)}, http.StatusUnauthorized, protocol.Unauthenticated},
		"other audience":      {map[string]string{userTokenHeader: userToken(t, is, "other", time.Hour)}, http.StatusUnauthorized, protocol.Unauthenticated},
		"untrusted issuer":    {map[string]string{userTokenHeader: userToken(t, other, loginAudience, time.Hour)}, http.StatusUnauthorized, protocol.Unauthenticated},
		"not a token":         {map[string]string{userTokenHeader: "x"}, http.StatusUnauthorized, protocol.Unauthenticated},
		"another user":        {map[string]string{userTokenHeader: good, "Crewkube-User": "bob"}, http.StatusBadRequest, protocol.InvalidInput},
	} {
		if status, got := userCall(t, e, c.headers); status != c.status || got != c.code {
			t.Errorf("%s: %d %s, want %d %s", name, status, got, c.status, c.code)
		}
	}

	// Rotated keys apply without a restart: the file changes, the gate reads it again.
	rotated := newIssuer(t)
	trustIssuer(t, file, rotated)
	later := time.Now().Add(time.Second)
	_ = os.Chtimes(file, later, later)
	if status, _ := userCall(t, e, map[string]string{userTokenHeader: userToken(t, rotated, loginAudience, time.Hour)}); status != http.StatusOK {
		t.Errorf("after rotation: %d", status)
	}
	if status, _ := userCall(t, e, map[string]string{userTokenHeader: good}); status != http.StatusUnauthorized {
		t.Errorf("the old key still verifies: %d", status)
	}
}

func TestUserTokenWithoutTrustedIssuers(t *testing.T) {
	e := newEnv(t, options{userIssuers: NewUserIssuers(filepath.Join(t.TempDir(), "missing.json"))}, fakemodel.Reply{Text: "ok"})
	if status, got := userCall(t, e, map[string]string{userTokenHeader: "x"}); status != http.StatusUnauthorized || got != protocol.Unauthenticated {
		t.Errorf("got %d %s", status, got)
	}
}

func TestUserTokenOnlyToPeers(t *testing.T) {
	for _, c := range []struct {
		peer bool
		want string
	}{{true, "user-token"}, {false, ""}} {
		p := &peer{status: http.StatusOK, body: `{}`}
		srv := httptest.NewServer(p)
		tl := lookupTool(t, srv.URL)
		tl.Peer = c.peer
		g := toolGate(t, nil, nil, tl)
		live := g.runs["live"]
		live.userToken = "user-token"
		if _, _, _, err := g.callTarget(t.Context(), g.tools[tl.Name], live, 1, json.RawMessage(`{}`), nil); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if got := p.requests[0].Header.Get(userTokenHeader); got != c.want {
			t.Errorf("peer %v: token %q", c.peer, got)
		}
	}
}
