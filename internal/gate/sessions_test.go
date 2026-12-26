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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// newSessions returns a session store on an in-memory Redis.
func newSessions(t *testing.T) (SessionStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	pw := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(pw, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewSessionStore(t.Context(), &StoreConfig{URL: "redis://" + mr.Addr(), PasswordFile: pw}, "shop", "support")
	if err != nil {
		t.Fatal(err)
	}
	return s, mr
}

func sessionEnv(t *testing.T, cfg SessionConfig, stateSchema string, replies ...fakemodel.Reply) (*env, SessionStore, *miniredis.Miniredis) {
	t.Helper()
	store, mr := newSessions(t)
	e := newEnv(t, options{session: &cfg, sessions: store, stateSchema: stateSchema, asserts: true}, replies...)
	return e, store, mr
}

// turnCall sends one turn of ask/v1 with the headers and answers its status, body, and response headers.
func turnCall(t *testing.T, e *env, prompt string, headers map[string]string) (int, string, http.Header) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", strings.NewReader(`{"prompt":"`+prompt+`"}`))
	req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), resp.Header
}

var userSession = SessionConfig{TTLSeconds: 3600, MaxTurns: 50, Owner: "user"}

func TestSessionTurnsSeeEarlierTurns(t *testing.T) {
	e, store, _ := sessionEnv(t, userSession, "", fakemodel.Reply{Text: "first-answer"}, fakemodel.Reply{Text: "second-answer"})
	status, body, h := turnCall(t, e, "first-question", nil)
	id := h.Get(sessionHeader)
	if status != http.StatusOK || id == "" || h.Get("ETag") != `"1"` {
		t.Fatalf("first turn: %d %s %v", status, body, h)
	}
	status, body, h = turnCall(t, e, "second-question", map[string]string{sessionHeader: id, "If-Match": `"1"`})
	if status != http.StatusOK || h.Get(sessionHeader) != id || h.Get("ETag") != `"2"` {
		t.Fatalf("second turn: %d %s %v", status, body, h)
	}
	sent, _ := json.Marshal(e.model.Requests()[1].Body["messages"])
	for _, want := range []string{"first-question", "first-answer", "second-question"} {
		if !strings.Contains(string(sent), want) {
			t.Errorf("the second turn's model call lacks %s: %s", want, sent)
		}
	}
	rec, _ := store.load(t.Context(), id)
	if rec.Count != 2 || len(rec.Turns) != 2 || rec.Turns[0].Revision != "abc1234567" {
		t.Errorf("stored %+v", rec)
	}
	for _, want := range []string{`crewkube_gate_session_turns_total{interface="ask",turn="first",version="v1"} 1`,
		`crewkube_gate_session_turns_total{interface="ask",turn="later",version="v1"} 1`} {
		if !strings.Contains(scrape(t, e.gate), want) {
			t.Errorf("metrics lack %s", want)
		}
	}
}

func TestSessionOwnerAndUnknownIDs(t *testing.T) {
	e, _, _ := sessionEnv(t, userSession, "", fakemodel.Reply{Text: "ok"})
	_, _, h := turnCall(t, e, "hi", map[string]string{"Crewkube-User": "alice"})
	id := h.Get(sessionHeader)
	for name, headers := range map[string]map[string]string{
		"another user":       {sessionHeader: id, "Crewkube-User": "bob"},
		"the caller itself":  {sessionHeader: id},
		"an unknown session": {sessionHeader: strings.Repeat("0", 32), "Crewkube-User": "alice"},
		"not an ID":          {sessionHeader: "../x", "Crewkube-User": "alice"},
	} {
		if status, body, _ := turnCall(t, e, "hi", headers); status != http.StatusNotFound || code(t, body) != SessionNotFound {
			t.Errorf("%s: %d %s", name, status, body)
		}
	}
}

func TestSessionBusyAndConflict(t *testing.T) {
	e, store, _ := sessionEnv(t, userSession, "", fakemodel.Reply{Text: "ok"})
	_, _, h := turnCall(t, e, "hi", nil)
	id := h.Get(sessionHeader)

	if status, body, _ := turnCall(t, e, "retried", map[string]string{sessionHeader: id, "If-Match": `"0"`}); status != http.StatusPreconditionFailed ||
		code(t, body) != SessionConflict {
		t.Errorf("stale If-Match: %d %s", status, body)
	}
	if ok, _ := store.lock(t.Context(), id, "another-turn", time.Minute); !ok {
		t.Fatal("lock")
	}
	if status, body, _ := turnCall(t, e, "concurrent", map[string]string{sessionHeader: id}); status != http.StatusConflict ||
		code(t, body) != SessionBusy {
		t.Errorf("concurrent turn: %d %s", status, body)
	}
	if rec, _ := store.load(t.Context(), id); rec.Count != 1 {
		t.Errorf("refused turns changed the session: %+v", rec)
	}
	// The lock stays the other turn's: a refused turn never releases it.
	if ok, _ := store.lock(t.Context(), id, "third-turn", time.Minute); ok {
		t.Error("a refused turn released the other turn's lock")
	}
}

func TestSessionFailedTurnLeavesHistory(t *testing.T) {
	e, store, _ := sessionEnv(t, userSession, "", fakemodel.Reply{Text: "ok"}, fakemodel.Reply{Status: http.StatusServiceUnavailable})
	_, _, h := turnCall(t, e, "hi", nil)
	id := h.Get(sessionHeader)
	if status, _, h := turnCall(t, e, "fails", map[string]string{sessionHeader: id}); status != http.StatusServiceUnavailable || h.Get("ETag") != "" {
		t.Fatalf("failed turn: %d %v", status, h)
	}
	if rec, _ := store.load(t.Context(), id); rec.Count != 1 || len(rec.Turns) != 1 {
		t.Errorf("a failed turn changed the session: %+v", rec)
	}
	if ok, _ := store.lock(t.Context(), id, "next", time.Minute); !ok {
		t.Error("the failed turn kept the lock")
	}
}

func TestSessionState(t *testing.T) {
	const ticket = `{"type":"object","properties":{"ticket":{"type":"string"}},"required":["ticket"]}`
	e, store, _ := sessionEnv(t, userSession, ticket,
		fakemodel.Reply{Text: `{"output":{"text":"opened"},"state":{"ticket":"T-1"}}`},
		fakemodel.Reply{Text: `{"output":{"text":"bad"},"state":{"other":1}}`},
		fakemodel.Reply{Text: `{"output":{"text":"bad"},"state":{"other":1}}`}) // nano repairs once
	status, body, h := turnCall(t, e, "open a ticket", nil)
	id := h.Get(sessionHeader)
	if status != http.StatusOK || strings.Contains(body, "T-1") || !strings.Contains(body, "opened") {
		t.Fatalf("first turn: %d %s", status, body)
	}
	status, body, _ = turnCall(t, e, "next", map[string]string{sessionHeader: id})
	if status != http.StatusBadGateway || code(t, body) != protocol.InvalidOutput {
		t.Errorf("an invalid state: %d %s", status, body)
	}
	sent, _ := json.Marshal(e.model.Requests()[1].Body["messages"])
	if !strings.Contains(string(sent), "T-1") {
		t.Errorf("the state of turn 1 did not reach turn 2: %s", sent)
	}
	if rec, _ := store.load(t.Context(), id); rec.Count != 1 || string(rec.State) != `{"ticket":"T-1"}` {
		t.Errorf("stored %+v", rec)
	}
}

func TestSessionGroupOwnedByCaller(t *testing.T) {
	cfg := userSession
	cfg.Owner = "caller"
	e, store, _ := sessionEnv(t, cfg, "", fakemodel.Reply{Text: "ok"})
	_, _, h := turnCall(t, e, "from alice", map[string]string{"Crewkube-User": "alice"})
	id := h.Get(sessionHeader)
	if status, body, _ := turnCall(t, e, "from bob", map[string]string{sessionHeader: id, "Crewkube-User": "bob"}); status != http.StatusOK {
		t.Fatalf("bob's turn: %d %s", status, body)
	}
	rec, _ := store.load(t.Context(), id)
	if len(rec.Turns) != 2 || rec.Turns[0].User != "alice" || rec.Turns[1].User != "bob" {
		t.Errorf("stored %+v", rec)
	}
}

func TestSessionKeepsMaxTurns(t *testing.T) {
	cfg := userSession
	cfg.MaxTurns = 2
	e, store, _ := sessionEnv(t, cfg, "", fakemodel.Reply{Text: "ok"})
	var id string
	for i, prompt := range []string{"one", "two", "three"} {
		_, _, h := turnCall(t, e, prompt, map[string]string{sessionHeader: id})
		if i == 0 {
			id = h.Get(sessionHeader)
		}
	}
	rec, _ := store.load(t.Context(), id)
	if rec.Count != 3 || len(rec.Turns) != 2 || !strings.Contains(string(rec.Turns[0].Input), "two") {
		t.Errorf("stored %+v", rec)
	}
}

func TestSessionHistoryTokens(t *testing.T) {
	tr := &turn{cfg: &SessionConfig{MaxHistoryTokens: 10}, rec: &sessionRecord{Turns: []storedTurn{
		{Input: json.RawMessage(`"aaaaaaaaaaaaaaaaaaaa"`), Output: json.RawMessage(`"x"`)}, // about 6 tokens
		{Input: json.RawMessage(`"bbbbbbbbbbbb"`), Output: json.RawMessage(`"y"`)},         // about 5 tokens
	}}}
	if h := tr.history(); len(h) != 1 || !strings.Contains(string(h[0].Input), "b") {
		t.Errorf("history %v, want only the newest turn", h)
	}
}

func TestSessionAPI(t *testing.T) {
	e, store, _ := sessionEnv(t, userSession, "", fakemodel.Reply{Text: "ok"})
	_, _, h := turnCall(t, e, "hi", map[string]string{"Crewkube-User": "alice"})
	id := h.Get(sessionHeader)
	do := func(method string, headers map[string]string) (int, string) {
		req, _ := http.NewRequest(method, e.public.URL+"/v1/sessions/"+id, nil)
		req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	alice := map[string]string{"Crewkube-User": "alice"}
	if status, body := do(http.MethodGet, alice); status != http.StatusOK || !strings.Contains(body, `"turnCount":1`) {
		t.Errorf("GET: %d %s", status, body)
	}
	if status, _ := do(http.MethodDelete, map[string]string{"Crewkube-User": "bob"}); status != http.StatusNotFound {
		t.Errorf("another user deleted the session: %d", status)
	}
	if status, _ := do(http.MethodDelete, alice); status != http.StatusNoContent {
		t.Errorf("DELETE: %d", status)
	}
	if rec, _ := store.load(t.Context(), id); rec != nil {
		t.Errorf("the session is still stored")
	}
}

func TestSessionStoreUnavailableAndAsync(t *testing.T) {
	e, _, mr := sessionEnv(t, userSession, "", fakemodel.Reply{Text: "ok"})
	if status, body, _ := turnCall(t, e, "hi", map[string]string{"Prefer": "respond-async"}); status != http.StatusBadRequest {
		t.Errorf("async turn: %d %s", status, body)
	}
	mr.Close()
	status, body, _ := turnCall(t, e, "hi", nil)
	if status != http.StatusServiceUnavailable || code(t, body) != SessionStoreUnavailable {
		t.Errorf("store down: %d %s", status, body)
	}
}
