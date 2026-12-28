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
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/crewkube/crewkube/internal/protocol"
)

// hits are a search tool's records as the model reads them.
func hitsOf(t *testing.T, body string) []map[string]any {
	t.Helper()
	a := toolAnswerOf(t, body)
	if a.Error != nil {
		t.Fatalf("search: %s", body)
	}
	var out struct{ Records []map[string]any }
	_ = json.Unmarshal(a.Result, &out)
	return out.Records
}

// TestMemoryScores checks the result format of 0001 §14.4 P6: every hit has its creation time, a search
// with words scores the share of them a record contains, best first, and minScore drops the rest.
func TestMemoryScores(t *testing.T) {
	store := newRecordStore()
	m := customer
	m.MaxRecords, m.MinScore = 10, 0.5
	g := memoryGate(t, store, m)
	liveAs(g, "alice")
	for _, text := range []string{"Prefers German support", "Prefers email", "Lives in Berlin"} {
		b, _ := json.Marshal(map[string]any{"arguments": map[string]string{"text": text, "kind": "fact"}})
		if _, body := invokeTool(t, g, "customer_save", string(b)); toolAnswerOf(t, body).Error != nil {
			t.Fatal(body)
		}
	}
	_, body := invokeTool(t, g, "customer_search", `{"arguments":{"query":"prefer german"}}`)
	got := hitsOf(t, body)
	if len(got) != 2 || got[0]["text"] != "Prefers German support" || got[0]["score"] != 1.0 || got[1]["score"] != 0.5 {
		t.Fatalf("scored hits: %v", got)
	}
	if _, err := time.Parse(time.RFC3339, got[0]["created"].(string)); err != nil || got[0]["id"] == "" || got[0]["kind"] != "fact" {
		t.Errorf("hit fields: %v", got[0])
	}
	// Without words nothing is scored or dropped: the newest first.
	_, body = invokeTool(t, g, "customer_search", `{"arguments":{"query":""}}`)
	if got := hitsOf(t, body); len(got) != 3 || got[0]["text"] != "Lives in Berlin" || got[0]["score"] != nil {
		t.Errorf("newest: %v", got)
	}
}

func TestWordShare(t *testing.T) {
	for _, c := range []struct {
		query, text string
		want        float64
	}{
		{"prefer german", "Prefers German support", 1},
		{"prefer german", "Prefers email", 0.5},
		{"Über straße", "über die Straße", 1},
		{"x", "", 0},
	} {
		if got := wordShare(queryWords(c.query), queryWords(c.text)); got != c.want {
			t.Errorf("%q in %q: %v, want %v", c.query, c.text, got, c.want)
		}
	}
}

// TestMemoryCapacity checks P7: a memory at its maxRecords refuses a save with MemoryFull and drops
// nothing; an AgentPolicy's maxRecords caps it.
func TestMemoryCapacity(t *testing.T) {
	store := newRecordStore()
	m := customer
	m.MaxRecords, m.Capacity = 10, 2
	g := memoryGate(t, store, m)
	save := func(user, text string) protocol.ToolAnswer {
		liveAs(g, user)
		b, _ := json.Marshal(map[string]any{"arguments": map[string]string{"text": text, "kind": "fact"}})
		_, body := invokeTool(t, g, "customer_save", string(b))
		return toolAnswerOf(t, body)
	}
	save("alice", "one")
	save("bob", "two")
	if a := save("carol", "three"); a.Error == nil || a.Error.Code != protocol.MemoryFull {
		t.Errorf("over maxRecords: %+v", a)
	}
	if n, _ := store.Records(t.Context(), recordsMemory, "customer"); n != 2 {
		t.Errorf("records kept: %d", n)
	}
	for _, c := range []struct{ own, policy, want int }{{2, 0, 2}, {0, 5, 5}, {10, 5, 5}, {3, 5, 3}, {0, 0, 0}} {
		g.memories["customer"].Capacity = c.own
		g.policy.Store(&policy{MemoryMaxRecords: c.policy})
		if got := g.memoryCapacity(g.memories["customer"]); got != c.want {
			t.Errorf("capacity %d capped by %d: %d, want %d", c.own, c.policy, got, c.want)
		}
	}
}

// TestKnowledgeTagsAndImport checks P9: records carry tags that filter the search tool, and an editor
// imports JSON Lines, upserting by key; a malformed line writes nothing.
func TestKnowledgeTagsAndImport(t *testing.T) {
	store := newRecordStore()
	k := faq
	k.MaxRecords = 3
	e := newEnv(t, options{memoryStore: store, knowledge: []Knowledge{k}})
	post := func(body, subject string) (int, string) {
		req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/knowledge/faq/records", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-ndjson")
		req.Header.Set("Authorization", "Bearer "+token(t, e.key, func(c *jwt.Claims) {
			if subject != "" {
				c.Subject = subject
			}
		}))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if status, _ := post(`{"key":"a","text":"x"}`, "system:serviceaccount:shop:agent"); status != http.StatusForbidden {
		t.Errorf("no editor: %d", status)
	}
	lines := `{"key":"hours","text":"Support in German runs 9 to 17.","tags":["support","de"]}

{"key":"plans","text":"Plans: basic and pro.","source":"https://example.com/plans","tags":["billing"]}
`
	if status, body := post(lines, ""); status != http.StatusOK || body != `{"created":2,"updated":0}`+"\n" {
		t.Fatalf("import: %d %s", status, body)
	}
	if status, body := post(`{"key":"hours","text":"Support in German runs 8 to 18.","tags":["support"]}`, ""); status != http.StatusOK ||
		!strings.Contains(body, `"updated":1`) {
		t.Errorf("upsert by key: %d %s", status, body)
	}
	for _, bad := range []string{`{"key":"new","text":"x"}` + "\n" + `{"key":"-bad","text":"x"}`,
		`{"key":"new","text":"x","tags":["a b"]}`, `{"key":"new","text":"x","extra":1}`, `not json`} {
		if status, body := post(bad, ""); status != http.StatusBadRequest || !strings.Contains(body, protocol.InvalidInput) {
			t.Errorf("%q: %d %s", bad, status, body)
		}
	}
	if recs, _ := store.SearchKnowledge(t.Context(), "faq", "", nil, nil, 10); len(recs) != 2 {
		t.Errorf("a malformed import wrote: %d records", len(recs))
	}
	status, body := post(`{"key":"third","text":"x"}`+"\n"+`{"key":"fourth","text":"y"}`, "")
	if status != http.StatusConflict || !strings.Contains(body, "record fourth") || !strings.Contains(body, "1 records created") {
		t.Errorf("over maxRecords: %d %s", status, body)
	}

	liveAs(e.gate, "")
	_, body = invokeTool(t, e.gate, "faq_search", `{"arguments":{"query":"","tags":["billing"]}}`)
	got := hitsOf(t, body)
	if len(got) != 1 || got[0]["key"] != "plans" || !slices.Equal(anyStrings(got[0]["tags"]), []string{"billing"}) {
		t.Errorf("tagged search: %v", got)
	}
	if _, body := invokeTool(t, e.gate, "faq_search", `{"arguments":{"query":"","tags":["no spaces"]}}`); toolAnswerOf(t, body).Error == nil {
		t.Errorf("an invalid tag: %s", body)
	}
}

func anyStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}
