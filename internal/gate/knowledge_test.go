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
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

var faq = Knowledge{Name: "faq", Description: "Support hours and plans.", MaxRecords: 2, Editors: []string{caller},
	Guardrails: []crewkubev1alpha1.Guardrail{{Check: "secrets", Action: "block"}}}

func TestKnowledgeTools(t *testing.T) {
	store := newRecordStore()
	modelURL, _ := url.Parse("http://127.0.0.1:1")
	g, err := New(Config{Agent: agentConfig(), ModelURL: modelURL, Timeout: time.Minute, MaxBody: 1 << 20, Concurrency: 1,
		Memories: []Memory{customer}, Knowledge: []Knowledge{faq}, MemoryStore: store}, nil)
	if err != nil {
		t.Fatal(err)
	}
	liveAs(g, "")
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
	if want := []string{"customer_search", "customer_save", "customer_forget", "faq_search"}; !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}
	if status, _ := invokeTool(t, g, "faq_save", `{"arguments":{"text":"x","kind":"fact"}}`); status != http.StatusNotFound {
		t.Errorf("agents never write knowledge: %d", status)
	}

	_, _ = store.PutKnowledge(t.Context(), "faq", KnowledgeRecord{Key: "hours", Text: "Support in German runs 9 to 17.",
		Source: "https://example.com/hours", Updated: time.Now()}, 10)
	_, _ = store.PutKnowledge(t.Context(), "faq", KnowledgeRecord{Key: "plans", Text: "Plans: basic and pro.", Updated: time.Now()}, 10)
	// No user context needed: knowledge is the same for everyone.
	_, body := invokeTool(t, g, "faq_search", `{"arguments":{"query":"german"}}`)
	a := toolAnswerOf(t, body)
	if a.Error != nil || !strings.Contains(string(a.Result), `"source":"https://example.com/hours"`) ||
		strings.Contains(string(a.Result), "basic") {
		t.Errorf("search: %s", body)
	}
	if n := g.runs["live"].toolCalls.Load(); n != 1 {
		t.Errorf("tool calls counted: %d", n)
	}
}

func TestEditKnowledge(t *testing.T) {
	store := newRecordStore()
	k := faq
	k.TTLSeconds = 3600
	e := newEnv(t, options{memoryStore: store, knowledge: []Knowledge{k}})
	do := func(method, path, body, subject string) (int, string) {
		req, _ := http.NewRequest(method, e.public.URL+path, strings.NewReader(body))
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
	const hours = "/v1/knowledge/faq/records/hours"
	if status, body := do(http.MethodPut, hours, `{"text":"9 to 17"}`, "system:serviceaccount:shop:agent"); status != http.StatusForbidden {
		t.Errorf("no editor: %d %s", status, body)
	}
	status, body := do(http.MethodPut, hours, `{"text":"9 to 17","source":"https://example.com/hours"}`, "")
	if status != http.StatusCreated || !strings.Contains(body, `"previous":""`) {
		t.Fatalf("new key: %d %s", status, body)
	}
	var first struct{ Digest string }
	_ = json.Unmarshal([]byte(body), &first)
	if status, body := do(http.MethodPut, hours, `{"text":"8 to 18"}`, ""); status != http.StatusOK ||
		!strings.Contains(body, `"previous":"`+first.Digest+`"`) {
		t.Errorf("same key again: %d %s, want previous %s", status, body, first.Digest)
	}
	for _, c := range []struct {
		path, body string
		status     int
		code       string
	}{
		{"/v1/knowledge/faq/records/key", `{"text":"-----BEGIN PRIVATE KEY-----not-a-key-----END PRIVATE KEY-----"}`,
			http.StatusUnprocessableEntity, protocol.GuardrailViolation},
		{"/v1/knowledge/faq/records/-key", `{"text":"x"}`, http.StatusBadRequest, protocol.InvalidInput},
		{"/v1/knowledge/faq/records/key", `{"text":""}`, http.StatusBadRequest, protocol.InvalidInput},
		{"/v1/knowledge/faq/records/key", `{"text":"` + strings.Repeat("x", 8<<10+1) + `"}`, http.StatusBadRequest, protocol.InvalidInput},
		{"/v1/knowledge/other/records/key", `{"text":"x"}`, http.StatusNotFound, protocol.NotFound},
	} {
		if status, body := do(http.MethodPut, c.path, c.body, ""); status != c.status || !strings.Contains(body, c.code) {
			t.Errorf("%s %.40s: %d %s", c.path, c.body, status, body)
		}
	}
	if status, _ := do(http.MethodPut, "/v1/knowledge/faq/records/plans", `{"text":"basic, pro"}`, ""); status != http.StatusCreated {
		t.Errorf("second key: %d", status)
	}
	if status, body := do(http.MethodPut, "/v1/knowledge/faq/records/third", `{"text":"x"}`, ""); status != http.StatusConflict ||
		!strings.Contains(body, protocol.KnowledgeFull) {
		t.Errorf("over maxRecords: %d %s", status, body)
	}
	status, body = do(http.MethodGet, "/v1/knowledge/faq", "", "")
	if status != http.StatusOK || !strings.Contains(body, `"editor":"`+caller+`"`) || !strings.Contains(body, "8 to 18") ||
		!strings.Contains(body, `"expires":`) {
		t.Errorf("list: %d %s", status, body)
	}
	if status, _ := do(http.MethodDelete, hours, "", ""); status != http.StatusOK {
		t.Errorf("delete: %d", status)
	}
	if status, _ := do(http.MethodDelete, hours, "", ""); status != http.StatusNotFound {
		t.Errorf("delete again: %d", status)
	}
}

func TestVectorKnowledge(t *testing.T) {
	var runIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Input string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		runIDs = append(runIDs, r.Header.Get("Crewkube-Run-Id"))
		vector := []float32{1, 0}
		if strings.Contains(strings.ToLower(req.Input), "german") {
			vector = []float32{0, 1}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": vector}},
			"usage": map[string]int{"prompt_tokens": 5, "total_tokens": 5}})
	}))
	defer srv.Close()
	k := faq
	k.Guardrails = nil
	k.Embedding = &Embedding{URL: srv.URL, Model: "embed", Dimensions: 2}
	store := newRecordStore()
	e := newEnv(t, options{memoryStore: store, knowledge: []Knowledge{k}})
	for key, text := range map[string]string{"hours": "Support in German", "plans": "Plans: basic and pro"} {
		req, _ := http.NewRequest(http.MethodPut, e.public.URL+"/v1/knowledge/faq/records/"+key, strings.NewReader(`{"text":"`+text+`"}`))
		req.Header.Set("Authorization", "Bearer "+token(t, e.key, nil))
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != http.StatusCreated {
			t.Fatalf("put %s: %v %v", key, resp, err)
		}
		_ = resp.Body.Close()
	}
	if len(runIDs) != 2 || runIDs[0] != "" || len(store.knowledge["faq"][0].Embedding) != 2 {
		t.Fatalf("editor writes are embedded outside any run: %v %+v", runIDs, store.knowledge["faq"])
	}
	liveAs(e.gate, "")
	_, body := invokeTool(t, e.gate, "faq_search", `{"arguments":{"query":"Deutsch, German","limit":1}}`)
	if !strings.Contains(body, "Support in German") || strings.Contains(body, "basic") {
		t.Errorf("nearest record: %s", body)
	}
	if used := e.gate.runs["live"].budget.used[dimTokens]; used != 5 {
		t.Errorf("the run pays for its query's embedding only: %d", used)
	}
}
