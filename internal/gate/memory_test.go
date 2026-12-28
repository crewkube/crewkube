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
	stdcmp "cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// recordStore is a MemoryStore in memory for tests: a record matches when its text contains a query word;
// with a vector, every record matches, nearest by cosine distance first.
type recordStore struct {
	mu        sync.Mutex
	recs      map[string][]MemoryRecord    // by memory + "|" + partition, oldest first
	knowledge map[string][]KnowledgeRecord // by knowledge, oldest write first
}

func newRecordStore() *recordStore {
	return &recordStore{recs: map[string][]MemoryRecord{}, knowledge: map[string][]KnowledgeRecord{}}
}

func (s *recordStore) PutKnowledge(_ context.Context, knowledge string, rec KnowledgeRecord, max int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs := s.knowledge[knowledge]
	i := slices.IndexFunc(recs, func(r KnowledgeRecord) bool { return r.Key == rec.Key })
	if i < 0 && len(recs) >= max {
		return "", errKnowledgeFull
	}
	if i >= 0 {
		rec.Previous = recs[i].Digest
		recs = slices.Delete(recs, i, i+1)
	}
	s.knowledge[knowledge] = append(recs, rec)
	return rec.Previous, nil
}

func (s *recordStore) DeleteKnowledge(_ context.Context, knowledge, key string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.knowledge[knowledge])
	s.knowledge[knowledge] = slices.DeleteFunc(s.knowledge[knowledge], func(r KnowledgeRecord) bool { return r.Key == key })
	return len(s.knowledge[knowledge]) < n, nil
}

func (s *recordStore) SearchKnowledge(_ context.Context, knowledge, query string, vector []float32, tags []string,
	limit int) ([]KnowledgeRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs := slices.Clone(s.knowledge[knowledge])
	slices.Reverse(recs)
	if vector != nil {
		slices.SortStableFunc(recs, func(a, b KnowledgeRecord) int {
			return stdcmp.Compare(cosine(vector, a.Embedding), cosine(vector, b.Embedding))
		})
		query = ""
	}
	var out []KnowledgeRecord
	for _, r := range recs {
		match := query == ""
		for w := range strings.SplitSeq(searchQuery(query), " | ") {
			match = match || w != "" && strings.Contains(strings.ToLower(r.Text), strings.TrimSuffix(w, ":*"))
		}
		tagged := !slices.ContainsFunc(tags, func(t string) bool { return !slices.Contains(r.Tags, t) })
		if match && tagged && (r.Expires == nil || r.Expires.After(time.Now())) && len(out) < limit {
			if vector != nil && r.Embedding != nil {
				r.Score = 1 - cosine(vector, r.Embedding)/2
			}
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *recordStore) Save(_ context.Context, memory, partition string, rec MemoryRecord, keep, capacity int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if capacity > 0 && s.count(memory) >= capacity {
		return errMemoryFull
	}
	k := memory + "|" + partition
	s.recs[k] = append(s.recs[k], rec)
	if n := len(s.recs[k]); n > keep {
		s.recs[k] = s.recs[k][n-keep:]
	}
	return nil
}

func (s *recordStore) Search(_ context.Context, memory, partition, query string, vector []float32, kind string,
	limit int) ([]MemoryRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	recs := slices.Clone(s.recs[memory+"|"+partition])
	slices.Reverse(recs)
	if vector != nil {
		slices.SortStableFunc(recs, func(a, b MemoryRecord) int {
			return stdcmp.Compare(cosine(vector, a.Embedding), cosine(vector, b.Embedding))
		})
		query = ""
	}
	var out []MemoryRecord
	for _, r := range recs {
		match := query == ""
		for w := range strings.SplitSeq(searchQuery(query), " | ") {
			match = match || w != "" && strings.Contains(strings.ToLower(r.Text), strings.TrimSuffix(w, ":*"))
		}
		if match && (kind == "" || r.Kind == kind) && r.Expires.After(time.Now()) && len(out) < limit {
			if vector != nil && r.Embedding != nil {
				r.Score = 1 - cosine(vector, r.Embedding)/2
			}
			out = append(out, r)
		}
	}
	return out, nil
}

// cosine is the cosine distance of two vectors; 2, the largest, without a vector.
func cosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 2
	}
	var dot, na, nb float64
	for i := range a {
		dot, na, nb = dot+float64(a[i]*b[i]), na+float64(a[i]*a[i]), nb+float64(b[i]*b[i])
	}
	return 1 - dot/math.Sqrt(na*nb)
}

func (s *recordStore) Forget(_ context.Context, memory, partition, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memory + "|" + partition
	n := len(s.recs[k])
	s.recs[k] = slices.DeleteFunc(s.recs[k], func(r MemoryRecord) bool { return r.ID == id })
	return len(s.recs[k]) < n, nil
}

// count is the records of a memory in every partition; the caller holds mu.
func (s *recordStore) count(memory string) int {
	n := 0
	for k, recs := range s.recs {
		if strings.HasPrefix(k, memory+"|") {
			n += len(recs)
		}
	}
	return n
}

func (s *recordStore) Records(_ context.Context, kind, name string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if kind == recordsKnowledge {
		return int64(len(s.knowledge[name])), nil
	}
	return int64(s.count(name)), nil
}

func (s *recordStore) Erase(_ context.Context, memory, partition string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := memory + "|" + partition
	n := len(s.recs[k])
	delete(s.recs, k)
	return int64(n), nil
}

var customer = Memory{Name: "customer", Description: "What we know about a customer.", Partition: "user", Write: true,
	TTLSeconds: 3600, MaxRecords: 2, Guardrails: []crewkubev1alpha1.Guardrail{
		{Check: "secrets", Action: "block"}, {Check: "pii", Types: []string{"email"}, Action: "redact"}}}

func memoryGate(t *testing.T, store MemoryStore, memories ...Memory) *Gate {
	t.Helper()
	modelURL, _ := url.Parse("http://127.0.0.1:1")
	g, err := New(Config{Agent: agentConfig(), ModelURL: modelURL, Timeout: time.Minute, MaxBody: 1 << 20, Concurrency: 1,
		Memories: memories, MemoryStore: store, Revision: "rev1"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// liveAs makes the gate's live run act for a user (or for none), called by frontend.
func liveAs(g *Gate, user string) {
	g.runs["live"] = &run{id: "run-" + user, deadline: time.Now().Add(time.Minute), user: user, userIssuer: "https://idp",
		caller: "frontend", budget: g.newRunBudget(noBudget)}
}

func toolAnswerOf(t *testing.T, body string) protocol.ToolAnswer {
	t.Helper()
	var a protocol.ToolAnswer
	if err := json.Unmarshal([]byte(body), &a); err != nil {
		t.Fatalf("%s: %v", body, err)
	}
	return a
}

func TestMemoryTools(t *testing.T) {
	read := customer
	read.Name, read.Write = "plans", false
	g := memoryGate(t, newRecordStore(), customer, read)
	liveAs(g, "alice")
	req := httptest.NewRequest(http.MethodGet, "/internal/tools", nil)
	req.Header.Set("Authorization", "Bearer live")
	rec := httptest.NewRecorder()
	g.Internal().ServeHTTP(rec, req)
	var list protocol.ToolList
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	names := make([]string, 0, len(list.Tools))
	for _, d := range list.Tools {
		names = append(names, d.Name)
	}
	if want := []string{"customer_search", "customer_save", "customer_forget", "plans_search"}; !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}
	if status, _ := invokeTool(t, g, "plans_save", `{"arguments":{"text":"x","kind":"fact"}}`); status != http.StatusNotFound {
		t.Errorf("a read memory has no save tool: %d", status)
	}
}

func TestMemoryPartitions(t *testing.T) {
	store := newRecordStore()
	g := memoryGate(t, store, customer)
	liveAs(g, "alice")
	if status, body := invokeTool(t, g, "customer_save", `{"arguments":{"text":"Prefers German","kind":"preference"}}`); status != 200 ||
		toolAnswerOf(t, body).Error != nil {
		t.Fatalf("save: %d %s", status, body)
	}
	search := func() string {
		_, body := invokeTool(t, g, "customer_search", `{"arguments":{"query":"german"}}`)
		return body
	}
	if body := search(); !strings.Contains(body, "Prefers German") || !strings.Contains(body, `"kind":"preference"`) {
		t.Errorf("alice finds her record: %s", body)
	}
	// bob's run sees only bob's partition, whatever the model asks for.
	liveAs(g, "bob")
	if body := search(); strings.Contains(body, "German") {
		t.Errorf("bob sees alice's record: %s", body)
	}
	// A user memory needs a user; a caller memory refuses one.
	liveAs(g, "")
	if a := toolAnswerOf(t, search()); a.Error == nil || a.Error.Code != protocol.MemoryAccessDenied {
		t.Errorf("no user: %+v", a)
	}
	saved := store.recs["customer|user:https://idp\nalice"]
	if len(saved) != 1 || saved[0].Agent != "support" || saved[0].Revision != "rev1" || saved[0].RunID != "run-alice" {
		t.Errorf("provenance: %+v", saved)
	}

	byCaller := customer
	byCaller.Partition = "caller"
	g = memoryGate(t, store, byCaller)
	liveAs(g, "alice")
	if a := toolAnswerOf(t, search()); a.Error == nil || a.Error.Code != protocol.MemoryAccessDenied {
		t.Errorf("a caller memory in a run for a user: %+v", a)
	}
	liveAs(g, "")
	if _, body := invokeTool(t, g, "customer_save", `{"arguments":{"text":"Tenant uses SSO","kind":"fact"}}`); toolAnswerOf(t, body).Error != nil ||
		len(store.recs["customer|caller:frontend"]) != 1 {
		t.Errorf("caller partition: %s %v", body, store.recs)
	}
}

// TestVectorMemory: saves and searches embed the text with the memory's model, through the gateway with
// the gate's token, charged to the run's tokens and cost; a vector of the wrong length fails the call.
func TestVectorMemory(t *testing.T) {
	dims := 2
	var requests []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		requests = append(requests, req)
		if r.URL.Path != "/v1/embeddings" || r.Header.Get("Authorization") != "Bearer gateway-token" {
			http.Error(w, "unexpected", http.StatusBadRequest)
			return
		}
		vector := []float32{1, 0} // German texts point one way, everything else the other
		if strings.Contains(strings.ToLower(req["input"].(string)), "german") {
			vector = []float32{0, 1}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": vector[:dims]}},
			"usage": map[string]int{"prompt_tokens": 5, "total_tokens": 5}})
	}))
	defer srv.Close()
	token := t.TempDir() + "/token"
	if err := os.WriteFile(token, []byte("gateway-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	notes := customer
	notes.Name, notes.Guardrails = "notes", nil
	notes.Embedding = &Embedding{URL: srv.URL + "/v1/", TokenFile: token, Model: "embed-small", Dimensions: 2,
		Pricing: &Pricing{Input: 1000}}
	store := newRecordStore()
	g := memoryGate(t, store, notes)
	liveAs(g, "alice")
	for _, text := range []string{"Prefers German", "Likes tea"} {
		if _, body := invokeTool(t, g, "notes_save", `{"arguments":{"text":"`+text+`","kind":"fact"}}`); toolAnswerOf(t, body).Error != nil {
			t.Fatalf("save: %s", body)
		}
	}
	_, body := invokeTool(t, g, "notes_search", `{"arguments":{"query":"Deutsch, German","limit":1}}`)
	if !strings.Contains(body, "Prefers German") || strings.Contains(body, "tea") {
		t.Errorf("nearest record: %s", body)
	}
	if len(requests) != 3 || requests[0]["model"] != "embed-small" || requests[0]["dimensions"] != float64(2) {
		t.Errorf("embedding requests: %v", requests)
	}
	if recs := store.recs["notes|user:https://idp\nalice"]; len(recs) != 2 || len(recs[0].Embedding) != 2 {
		t.Errorf("stored vectors: %+v", recs)
	}
	live := g.runs["live"]
	if live.budget.used[dimTokens] != 15 || live.budget.used[dimCost] != 15000 {
		t.Errorf("charged tokens %d, cost %d", live.budget.used[dimTokens], live.budget.used[dimCost])
	}
	// An empty query lists the newest without an embedding call.
	invokeTool(t, g, "notes_search", `{"arguments":{"query":""}}`)
	if len(requests) != 3 {
		t.Errorf("empty query embedded: %d requests", len(requests))
	}

	dims = 1
	if _, body := invokeTool(t, g, "notes_search", `{"arguments":{"query":"tea"}}`); toolAnswerOf(t, body).Error == nil ||
		toolAnswerOf(t, body).Error.Code != protocol.ToolFailed {
		t.Errorf("wrong length: %s", body)
	}
}

func TestMemoryHygiene(t *testing.T) {
	store := newRecordStore()
	g := memoryGate(t, store, customer)
	liveAs(g, "alice")
	save := func(text string) protocol.ToolAnswer {
		b, _ := json.Marshal(map[string]any{"arguments": map[string]string{"text": text, "kind": "fact"}})
		_, body := invokeTool(t, g, "customer_save", string(b))
		return toolAnswerOf(t, body)
	}
	if a := save("my key: -----BEGIN PRIVATE KEY-----not-a-key-----END PRIVATE KEY-----"); a.Error == nil || a.Error.Code != protocol.GuardrailViolation {
		t.Errorf("a secret is blocked: %+v", a)
	}
	if a := save("write to alice@example.com"); a.Error != nil {
		t.Fatalf("pii: %+v", a)
	}
	if a := save(strings.Repeat("x", maxMemoryText+1)); a.Error == nil || a.Error.Code != protocol.InvalidInput {
		t.Errorf("too long: %+v", a)
	}
	for _, text := range []string{"two", "three"} {
		save(text)
	}
	recs := store.recs["customer|user:https://idp\nalice"]
	if len(recs) != 2 || recs[0].Text != "two" || strings.Contains(store.recs[""+"customer|user:https://idp\nalice"][0].Text, "@") {
		t.Errorf("only the newest two records stay: %+v", recs)
	}
	if ttl := time.Until(recs[1].Expires); ttl < 59*time.Minute || ttl > time.Hour {
		t.Errorf("expires in %s, want the memory's 1h", ttl)
	}
	// forget a record of the partition; another partition's id is not found.
	b, _ := json.Marshal(map[string]any{"arguments": map[string]string{"id": recs[0].ID}})
	if _, body := invokeTool(t, g, "customer_forget", string(b)); toolAnswerOf(t, body).Error != nil {
		t.Errorf("forget: %s", body)
	}
	liveAs(g, "bob")
	b, _ = json.Marshal(map[string]any{"arguments": map[string]string{"id": recs[1].ID}})
	if _, body := invokeTool(t, g, "customer_forget", string(b)); toolAnswerOf(t, body).Error == nil {
		t.Errorf("bob forgets alice's record: %s", body)
	}

	// An AgentPolicy's maxRetention caps the memory's ttl.
	g.policy.Store(&policy{MemoryMaxRetentionSeconds: 60})
	if ttl := g.memoryTTL(g.memories["customer"]); ttl != time.Minute {
		t.Errorf("capped ttl %s", ttl)
	}
}

func TestMemoryRedacts(t *testing.T) {
	store := newRecordStore()
	g := memoryGate(t, store, customer)
	liveAs(g, "alice")
	invokeTool(t, g, "customer_save", `{"arguments":{"text":"mail alice@example.com","kind":"fact"}}`)
	if recs := store.recs["customer|user:https://idp\nalice"]; len(recs) != 1 || recs[0].Text != "mail [REDACTED:email]" {
		t.Errorf("redacted: %+v", recs)
	}
}

func TestOwnMemory(t *testing.T) {
	store := newRecordStore()
	e := newEnv(t, options{memories: []Memory{customer}, memoryStore: store, asserts: true})
	alice := "user:" + "https://idp\nalice"
	_ = store.Save(t.Context(), "customer", alice, MemoryRecord{ID: "r1", Kind: "fact", Text: "likes tea", Expires: time.Now().Add(time.Hour)}, 10, 0)
	do := func(method, user string) (int, string) {
		req, _ := http.NewRequest(method, e.public.URL+"/v1/memory/customer", nil)
		req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
		if user != "" {
			req.Header.Set(userHeader, user)
			req.Header.Set(userIssuerHeader, "https://idp")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if status, body := do(http.MethodGet, "alice"); status != 200 || !strings.Contains(body, "likes tea") {
		t.Errorf("alice lists: %d %s", status, body)
	}
	if status, body := do(http.MethodGet, "bob"); status != 200 || strings.Contains(body, "tea") {
		t.Errorf("bob lists: %d %s", status, body)
	}
	if status, body := do(http.MethodGet, ""); status != http.StatusForbidden || !strings.Contains(body, protocol.MemoryAccessDenied) {
		t.Errorf("no user: %d %s", status, body)
	}
	if status, body := do(http.MethodDelete, "alice"); status != 200 || !strings.Contains(body, `"deleted":1`) {
		t.Errorf("alice erases: %d %s", status, body)
	}

	untrusted := newEnv(t, options{memories: []Memory{customer}, memoryStore: store})
	e.public, e.key = untrusted.public, untrusted.key
	if status, _ := do(http.MethodGet, "alice"); status != http.StatusForbidden {
		t.Errorf("a caller that may not assert users: %d", status)
	}
}

// memoryBackends are the memory stores under test: in memory, and on PostgreSQL and Redis with vectors.
func memoryBackends() map[string]func(t *testing.T) MemoryStore {
	return map[string]func(t *testing.T) MemoryStore{
		"memory": func(*testing.T) MemoryStore { return newRecordStore() },
		"redis": func(t *testing.T) MemoryStore {
			s, err := NewMemoryStore(t.Context(), testRedis(t, "memory-test"), "memory-test", true)
			if err != nil {
				t.Fatal(err)
			}
			return s
		},
		"postgresql": func(t *testing.T) MemoryStore {
			s, err := NewMemoryStore(t.Context(), testPostgres(t, "memory-test"), "memory-test", true)
			if err != nil {
				t.Fatal(err)
			}
			return s
		},
	}
}

// TestMemoryBackends checks the store semantics the memory tools rely on, in memory, on PostgreSQL, and on Redis.
func TestMemoryBackends(t *testing.T) {
	for name, open := range memoryBackends() {
		t.Run(name, func(t *testing.T) {
			s, ctx := open(t), t.Context()
			now := time.Now()
			rec := func(id, kind, text string, age time.Duration) MemoryRecord {
				return MemoryRecord{ID: id, Kind: kind, Text: text, Created: now.Add(-age), Expires: now.Add(time.Hour),
					Agent: "support", Revision: "rev1", RunID: "run1"}
			}
			for _, r := range []MemoryRecord{rec("a", "fact", "Has a premium contract", 3*time.Minute),
				rec("b", "preference", "Prefers German", 2*time.Minute), rec("c", "fact", "Lives in Berlin", time.Minute)} {
				if err := s.Save(ctx, "customer", "alice", r, 2, 0); err != nil {
					t.Fatal(err)
				}
			}
			expired := rec("old", "fact", "German too", 0)
			expired.Expires = now.Add(-time.Second)
			_ = s.Save(ctx, "customer", "carol", expired, 10, 0)
			ids := func(recs []MemoryRecord, err error) string {
				if err != nil {
					t.Fatal(err)
				}
				out := make([]string, 0, len(recs))
				for _, r := range recs {
					out = append(out, r.ID)
				}
				return strings.Join(out, ",")
			}
			if got := ids(s.Search(ctx, "customer", "alice", "", nil, "", 10)); got != "c,b" {
				t.Errorf("newest first, the oldest dropped over 2: %s", got)
			}
			if got := ids(s.Search(ctx, "customer", "alice", "german!) | & :*", nil, "", 10)); got != "b" {
				t.Errorf("word search: %s", got)
			}
			if got := ids(s.Search(ctx, "customer", "alice", "", nil, "fact", 10)); got != "c" {
				t.Errorf("by kind: %s", got)
			}
			if got := ids(s.Search(ctx, "customer", "bob", "", nil, "", 10)) + ids(s.Search(ctx, "other", "alice", "", nil, "", 10)); got != "" {
				t.Errorf("other partition or memory: %s", got)
			}
			if got := ids(s.Search(ctx, "customer", "carol", "german", nil, "", 10)); got != "" {
				t.Errorf("expired: %s", got)
			}
			if ok, err := s.Forget(ctx, "customer", "bob", "b"); ok || err != nil {
				t.Errorf("forget in another partition: %v %v", ok, err)
			}
			if ok, err := s.Forget(ctx, "customer", "alice", "b"); !ok || err != nil {
				t.Errorf("forget: %v %v", ok, err)
			}
			if n, err := s.Erase(ctx, "customer", "alice"); n != 1 || err != nil {
				t.Errorf("erase: %d %v", n, err)
			}

			// Vectors: nearest first, a record without one last; the query's words do not matter.
			for _, r := range []MemoryRecord{rec("x", "fact", "north", 3*time.Minute), rec("y", "fact", "east", 2*time.Minute),
				rec("z", "fact", "no vector", time.Minute)} {
				r.Embedding = map[string][]float32{"x": {1, 0}, "y": {0, 1}}[r.ID]
				if err := s.Save(ctx, "places", "alice", r, 10, 0); err != nil {
					t.Fatal(err)
				}
			}
			near, err := s.Search(ctx, "places", "alice", "unrelated", []float32{0.1, 0.9}, "", 10)
			if got := ids(near, err); got != "y,x,z" {
				t.Errorf("vector search: %s", got)
			}
			// The cosine similarity mapped to 0 to 1: east is close, north far, no vector 0.
			if math.Abs(near[0].Score-(1+0.9/math.Sqrt(0.82))/2) > 1e-3 || near[1].Score >= near[0].Score || near[2].Score != 0 {
				t.Errorf("vector scores: %v %v %v", near[0].Score, near[1].Score, near[2].Score)
			}

			// Capacity counts every partition; a save over it is refused and drops nothing.
			for i, p := range []string{"alice", "bob"} {
				if err := s.Save(ctx, "small", p, rec("s"+p, "fact", "one", time.Duration(i)*time.Minute), 10, 2); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Save(ctx, "small", "carol", rec("scarol", "fact", "three", 0), 10, 2); !errors.Is(err, errMemoryFull) {
				t.Errorf("over capacity: %v", err)
			}
			if n, err := s.Records(ctx, recordsMemory, "small"); n != 2 || err != nil {
				t.Errorf("records: %d %v", n, err)
			}
			if n, err := s.Records(ctx, recordsMemory, "never-used"); n != 0 || err != nil {
				t.Errorf("records of an unused memory: %d %v", n, err)
			}
		})
	}
}

// TestKnowledgeBackends checks the knowledge semantics of the memory stores: one record per key, the
// previous digest kept, maxRecords for new keys only.
func TestKnowledgeBackends(t *testing.T) {
	for name, open := range memoryBackends() {
		t.Run(name, func(t *testing.T) {
			s, ctx, now := open(t), t.Context(), time.Now()

			keys := func(recs []KnowledgeRecord, err error) string {
				if err != nil {
					t.Fatal(err)
				}
				out := make([]string, 0, len(recs))
				for _, r := range recs {
					out = append(out, r.Key)
				}
				return strings.Join(out, ",")
			}
			put := func(key, text, digest string, vector []float32, age time.Duration) (string, error) {
				return s.PutKnowledge(ctx, "faq", KnowledgeRecord{Key: key, Text: text, Editor: "sync", Updated: now.Add(-age),
					Digest: digest, Embedding: vector}, 2)
			}
			if prev, err := put("hours", "Support in German", "d1", []float32{0, 1}, 2*time.Minute); prev != "" || err != nil {
				t.Errorf("new key: %q %v", prev, err)
			}
			if prev, err := put("hours", "Support in German, 9 to 17", "d2", []float32{0, 1}, time.Minute); prev != "d1" || err != nil {
				t.Errorf("same key: %q %v", prev, err)
			}
			if _, err := put("plans", "Plans: basic and pro", "d3", []float32{1, 0}, 0); err != nil {
				t.Fatal(err)
			}
			if _, err := put("third", "x", "d4", nil, 0); !errors.Is(err, errKnowledgeFull) {
				t.Errorf("over maxRecords: %v", err)
			}
			if got := keys(s.SearchKnowledge(ctx, "faq", "", nil, nil, 10)); got != "plans,hours" {
				t.Errorf("newest first: %s", got)
			}
			if got := keys(s.SearchKnowledge(ctx, "faq", "german", nil, nil, 10)); got != "hours" {
				t.Errorf("word search: %s", got)
			}
			if got := keys(s.SearchKnowledge(ctx, "faq", "x", []float32{0.1, 0.9}, nil, 10)); got != "hours,plans" {
				t.Errorf("vector search: %s", got)
			}
			if got := keys(s.SearchKnowledge(ctx, "other", "", nil, nil, 10)); got != "" {
				t.Errorf("other knowledge: %s", got)
			}
			// Tags filter: a record needs every tag asked for; the tags come back.
			if _, err := s.PutKnowledge(ctx, "tagged", KnowledgeRecord{Key: "a", Text: "Refunds within 14 days", Updated: now,
				Digest: "d6", Tags: []string{"billing", "eu-west.1"}}, 10); err != nil {
				t.Fatal(err)
			}
			if _, err := s.PutKnowledge(ctx, "tagged", KnowledgeRecord{Key: "b", Text: "Refunds by card", Updated: now, Digest: "d7",
				Tags: []string{"billing"}}, 10); err != nil {
				t.Fatal(err)
			}
			if got := keys(s.SearchKnowledge(ctx, "tagged", "refunds", nil, []string{"billing", "eu-west.1"}, 10)); got != "a" {
				t.Errorf("both tags: %s", got)
			}
			if got := keys(s.SearchKnowledge(ctx, "tagged", "", nil, []string{"billing"}, 10)); got != "a,b" && got != "b,a" {
				t.Errorf("one tag: %s", got)
			}
			if recs, _ := s.SearchKnowledge(ctx, "tagged", "", nil, []string{"eu-west.1"}, 10); len(recs) != 1 ||
				!slices.Equal(recs[0].Tags, []string{"billing", "eu-west.1"}) {
				t.Errorf("tags returned: %+v", recs)
			}
			if n, err := s.Records(ctx, recordsKnowledge, "tagged"); n != 2 || err != nil {
				t.Errorf("records: %d %v", n, err)
			}

			past := now.Add(-time.Second)
			if ok, err := s.DeleteKnowledge(ctx, "faq", "plans"); !ok || err != nil {
				t.Errorf("delete: %v %v", ok, err)
			}
			_, _ = s.PutKnowledge(ctx, "faq", KnowledgeRecord{Key: "old", Text: "German too", Updated: now, Digest: "d5", Expires: &past}, 2)
			if got := keys(s.SearchKnowledge(ctx, "faq", "german", nil, nil, 10)); got != "hours" {
				t.Errorf("expired: %s", got)
			}
		})
	}
}
