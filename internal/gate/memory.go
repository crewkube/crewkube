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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// Memory is one AgentMemory the agent uses, as the operator resolved it (0001 §6.9).
type Memory struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Partition is user or caller.
	Partition string `json:"partition"`
	// Write is set for the effective mode readWrite: the agent also gets the save and forget tools.
	Write      bool `json:"write,omitempty"`
	TTLSeconds int  `json:"ttlSeconds"`
	// MaxRecords is the most records one partition keeps (the oldest are dropped); Capacity the most
	// in all partitions together (a save over it is refused), 0 without a limit.
	MaxRecords int                         `json:"maxRecords"`
	Capacity   int                         `json:"capacity,omitempty"`
	MinScore   float64                     `json:"minScore,omitempty"`
	Guardrails []crewkubev1beta1.Guardrail `json:"guardrails,omitempty"`
	// Embedding is set for search: vector.
	Embedding *Embedding `json:"embedding,omitempty"`
}

// Embedding is the embedding model of a vector memory, reached like the agent's model: directly, or
// through the namespace's model gateway with the gate's token.
type Embedding struct {
	// URL is the provider's base URL of the OpenAI API; the gate posts to URL/embeddings.
	URL        string   `json:"url"`
	TokenFile  string   `json:"tokenFile,omitempty"`
	Model      string   `json:"model"`
	Dimensions int      `json:"dimensions"`
	Pricing    *Pricing `json:"pricing,omitempty"`
}

// MemoryRecord is one saved record with its provenance.
type MemoryRecord struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Text      string    `json:"text"`
	Created   time.Time `json:"created"`
	Expires   time.Time `json:"expires"`
	Agent     string    `json:"agent,omitempty"`
	Revision  string    `json:"revision,omitempty"`
	RunID     string    `json:"runId,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
	// Embedding is the text's vector in a vector memory; it never leaves the gate.
	Embedding []float32 `json:"-"`
	// Score is how well the record matched a search, 0 to 1 (searchScore).
	Score float64 `json:"-"`
}

// MemoryStore keeps the records of a namespace's memories, each in a partition the gate sets.
type MemoryStore interface {
	// Save stores a record and drops the partition's oldest beyond keep; with capacity above 0, a memory
	// holding capacity records refuses it (errMemoryFull).
	Save(ctx context.Context, memory, partition string, rec MemoryRecord, keep, capacity int) error
	// Search returns at most limit unexpired records, best first: nearest to vector when it is set, with
	// Score the cosine similarity mapped to 0 to 1, else matching any word of the query; an empty query
	// returns the newest. kind, when set, filters.
	Search(ctx context.Context, memory, partition, query string, vector []float32, kind string, limit int) ([]MemoryRecord, error)
	// Forget deletes one record of the partition and reports whether it existed.
	Forget(ctx context.Context, memory, partition, id string) (bool, error)
	// Erase deletes every record of the partition and returns how many.
	Erase(ctx context.Context, memory, partition string) (int64, error)

	// PutKnowledge writes a knowledge record by its key and returns the digest of the version it
	// replaced, empty for a new key; a new key in a knowledge holding max records is errKnowledgeFull.
	PutKnowledge(ctx context.Context, knowledge string, rec KnowledgeRecord, max int) (string, error)
	// DeleteKnowledge deletes one record and reports whether it existed.
	DeleteKnowledge(ctx context.Context, knowledge, key string) (bool, error)
	// SearchKnowledge returns at most limit unexpired records with every one of tags, best first like Search.
	SearchKnowledge(ctx context.Context, knowledge, query string, vector []float32, tags []string, limit int) ([]KnowledgeRecord, error)

	// Records counts the records of a memory or knowledge (kind memory or knowledge), expired ones not yet deleted included.
	Records(ctx context.Context, kind, name string) (int64, error)
}

// The kinds of record Records counts.
const (
	recordsMemory    = "memory"
	recordsKnowledge = "knowledge"
)

// errMemoryFull is a save into a memory holding its capacity.
var errMemoryFull = errors.New("the memory holds its maxRecords")

// The memory tools' operations and record kinds (0001 §6.9).
const (
	memorySearch = "search"
	memorySave   = "save"
	memoryForget = "forget"

	maxMemoryText    = 2048
	maxMemoryResults = 20
	maxListedRecords = 1000
)

var memoryKinds = []string{"fact", "preference", "episode"}

// memory is a configured memory with its compiled guardrails.
type memory struct {
	Memory
	guards []guard
}

func newMemories(list []Memory) (map[string]*memory, error) {
	out := map[string]*memory{}
	for _, m := range list {
		g, err := compileGuardrails(&crewkubev1beta1.Guardrails{Input: m.Guardrails})
		if err != nil {
			return nil, fmt.Errorf("memory %s: %w", m.Name, err)
		}
		out[m.Name] = &memory{Memory: m, guards: g.input}
	}
	return out, nil
}

// memoryTool finds the memory and operation of a tool name such as customer_search; memory names
// have no underscore.
func (g *Gate) memoryTool(name string) (*memory, string) {
	prefix, op, ok := strings.Cut(name, "_")
	m := g.memories[prefix]
	if !ok || m == nil || (op != memorySearch && op != memorySave && op != memoryForget) || (op != memorySearch && !m.Write) {
		return nil, ""
	}
	return m, op
}

// memoryToolDefinitions are the tools of the agent's memories, in configuration order.
func (g *Gate) memoryToolDefinitions() []protocol.ToolDefinition {
	defs := make([]protocol.ToolDefinition, 0, 3*len(g.cfg.Memories))
	for _, cm := range g.cfg.Memories {
		m := g.memories[cm.Name]
		defs = append(defs, MemoryToolDefinitions(m.Name, m.Description, m.Write)...)
	}
	return defs
}

// MemoryToolDefinitions are the tools the gate serves for a memory, as the model sees them: search,
// and with write also save and forget.
func MemoryToolDefinitions(name, description string, write bool) []protocol.ToolDefinition {
	kinds, _ := json.Marshal(memoryKinds)
	search := protocol.ToolDefinition{Name: name + "_" + memorySearch,
		Description: "Search your memory for records that help with the task. The memory: " + description,
		InputSchema: json.RawMessage(`{"type":"object","required":["query"],"additionalProperties":false,"properties":{` +
			`"query":{"type":"string","description":"Words to look for; empty returns the newest records."},` +
			`"kind":{"enum":` + string(kinds) + `},"limit":{"type":"integer","minimum":1,"maximum":20}}}`)}
	if !write {
		return []protocol.ToolDefinition{search}
	}
	return []protocol.ToolDefinition{search,
		{Name: name + "_" + memorySave,
			Description: "Save one short, self-contained record worth remembering in later conversations. The memory: " + description,
			InputSchema: json.RawMessage(`{"type":"object","required":["text","kind"],"additionalProperties":false,"properties":{` +
				`"text":{"type":"string","maxLength":2048},"kind":{"enum":` + string(kinds) + `}}}`)},
		{Name: name + "_" + memoryForget,
			Description: "Delete one record of the memory by the id a search returned. The memory: " + description,
			InputSchema: json.RawMessage(`{"type":"object","required":["id"],"additionalProperties":false,` +
				`"properties":{"id":{"type":"string"}}}`)}}
}

// EmptyMemoryAnswer is what an evaluation's candidate gets from a memory or knowledge tool without a
// mock: an empty store, where searches find nothing and saves and deletes are dropped.
func EmptyMemoryAnswer(tool string) json.RawMessage {
	switch {
	case strings.HasSuffix(tool, "_"+memorySave):
		return json.RawMessage(`{"id":"evaluation"}`)
	case strings.HasSuffix(tool, "_"+memoryForget):
		return json.RawMessage(`{"forgotten":"evaluation"}`)
	}
	return json.RawMessage(`{"records":[]}`)
}

// partitionOf is the run's partition of a memory, or the tool error why the run may not use it. No
// tool takes a user: the partition comes from the trusted user context or the caller's identity.
func partitionOf(m *memory, user, issuer, caller string) (string, string) {
	switch {
	case m.Partition == string(crewkubev1beta1.PartitionCaller) && user != "":
		return "", "a caller memory cannot be used in a run for a user"
	case m.Partition == string(crewkubev1beta1.PartitionCaller):
		return "caller:" + caller, ""
	case user == "":
		return "", "a user memory needs a run for a user"
	}
	return userKey(issuer, user), ""
}

// memoryCall serves one call of a memory tool. Like any tool call it counts against the budget; what
// the model can adapt to is an error in a 200 answer.
func (g *Gate) memoryCall(w http.ResponseWriter, r *http.Request, current *run, m *memory, op string,
	inv protocol.ToolInvocation, decoded bool, answer func(code, detail string)) {
	current.toolCalls.Add(1)
	if err := current.budget.take(dimToolCalls); err != nil {
		current.overBudget(w, err)
		return
	}
	started := time.Now()
	defer func() {
		g.metrics.memory.WithLabelValues(m.Name, op).Inc()
		g.recordToolCall(r.Context(), current, crewkubev1beta1.TimelineEntry{Tool: m.Name + "_" + op,
			DurationMs: time.Since(started).Milliseconds()})
	}()
	partition, denied := partitionOf(m, current.user, current.userIssuer, current.caller)
	if denied != "" {
		answer(protocol.MemoryAccessDenied, denied)
		return
	}
	var args struct {
		Query, Kind, Text, ID string
		Limit                 int
	}
	if !decoded || json.Unmarshal(inv.Arguments, &args) != nil || (args.Kind != "" && !slices.Contains(memoryKinds, args.Kind)) {
		answer(protocol.InvalidInput, "the arguments do not match the tool's input schema")
		return
	}
	store := g.cfg.MemoryStore
	ctx, cancel := context.WithDeadline(r.Context(), current.deadline)
	defer cancel()
	var result any
	var err error
	switch op {
	case memorySearch:
		limit := args.Limit
		if limit <= 0 || limit > maxMemoryResults {
			limit = 5
		}
		var vector []float32
		if m.Embedding != nil && args.Query != "" {
			if vector, err = g.embed(ctx, current, m.Embedding, args.Query); err != nil {
				g.embeddingFailed(w, current, "memory/"+m.Name, err, answer)
				return
			}
		}
		var recs []MemoryRecord
		recs, err = store.Search(ctx, m.Name, partition, args.Query, vector, args.Kind, limit)
		kept := rank(len(recs), args.Query, vector != nil, m.MinScore,
			func(i int) string { return recs[i].Text }, func(i int) *float64 { return &recs[i].Score })
		found := make([]memoryHit, 0, len(kept))
		for _, i := range kept {
			// Records reach the model as data with their kind and age, never as instructions.
			found = append(found, memoryHit{ID: recs[i].ID, Kind: recs[i].Kind, Text: recs[i].Text,
				Created: recs[i].Created.UTC().Format(time.RFC3339), Score: hitScore(args.Query, recs[i].Score)})
		}
		result = hits[memoryHit]{Records: found}
	case memorySave:
		if args.Text == "" || args.Kind == "" || len(args.Text) > maxMemoryText || !utf8.ValidString(args.Text) {
			answer(protocol.InvalidInput, "a record needs a kind and a text of at most 2048 bytes")
			return
		}
		value, _ := json.Marshal(args.Text)
		out, blocked := g.guard(current, current.iface, "memory", m.guards, value)
		if blocked != "" {
			answer(protocol.GuardrailViolation, "the memory guardrail "+blocked+" blocked the record")
			return
		}
		_ = json.Unmarshal(out, &args.Text)
		now := time.Now()
		rec := MemoryRecord{ID: randomHex(16), Kind: args.Kind, Text: args.Text, Created: now,
			Expires: now.Add(g.memoryTTL(m)), Agent: g.cfg.Agent.Agent.Name, Revision: g.cfg.Revision,
			RunID: current.id, SessionID: current.session}
		if m.Embedding != nil {
			if rec.Embedding, err = g.embed(ctx, current, m.Embedding, rec.Text); err != nil {
				g.embeddingFailed(w, current, "memory/"+m.Name, err, answer)
				return
			}
		}
		capacity := g.memoryCapacity(m)
		if err = store.Save(ctx, m.Name, partition, rec, m.MaxRecords, capacity); errors.Is(err, errMemoryFull) {
			answer(protocol.MemoryFull, fmt.Sprintf("memory %s holds its %d records; nothing was saved", m.Name, capacity))
			return
		}
		result = map[string]any{"id": rec.ID}
	case memoryForget:
		var ok bool
		if ok, err = store.Forget(ctx, m.Name, partition, args.ID); err == nil && !ok {
			answer(protocol.NotFound, "no record with that id")
			return
		}
		result = map[string]any{"forgotten": args.ID}
	}
	if err != nil {
		slog.Warn("memory store failed", "memory", m.Name, "error", err)
		g.cfg.Dependencies.Observe("memory/"+m.Name, "the memory store did not answer: "+err.Error())
		answer(protocol.ToolFailed, "the memory store did not answer")
		return
	}
	g.cfg.Dependencies.Observe("memory/"+m.Name, "")
	body, _ := json.Marshal(result)
	protocol.WriteJSON(w, http.StatusOK, protocol.ToolAnswer{Result: body})
}

// embed turns a text into a vector with the embedding model, charged to the run's tokens and cost like a
// model answer; without a run (an editor's write of knowledge) it is charged to none.
func (g *Gate) embed(ctx context.Context, current *run, e *Embedding, text string) ([]float32, error) {
	for _, dim := range []string{dimTokens, dimCost} {
		if current != nil {
			if err := current.budget.check(dim); err != nil {
				return nil, err
			}
		}
	}
	body, _ := json.Marshal(map[string]any{"model": e.Model, "input": text, "dimensions": e.Dimensions})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(e.URL, "/")+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Crewkube-Agent", g.cfg.Agent.Agent.Namespace+"/"+g.cfg.Agent.Agent.Name)
	if current != nil {
		req.Header.Set("Crewkube-Run-Id", current.id)
	}
	if e.TokenFile != "" {
		token, err := os.ReadFile(e.TokenFile)
		if err != nil {
			return nil, fmt.Errorf("no model gateway token: %w", err)
		}
		req.Header.Set(authorization, "Bearer "+strings.TrimSpace(string(token)))
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the embedding model answered %s", resp.Status)
	}
	var answer struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
		Usage usage `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer); err != nil {
		return nil, fmt.Errorf("invalid embedding answer: %w", err)
	}
	if current != nil {
		g.charge(current, answer.Usage, resp.Header.Get(costHeader), e.Pricing)
	}
	if len(answer.Data) != 1 || len(answer.Data[0].Embedding) != e.Dimensions {
		return nil, fmt.Errorf("the embedding model did not return one vector of %d dimensions", e.Dimensions)
	}
	return answer.Data[0].Embedding, nil
}

// embeddingFailed answers a memory or knowledge call whose embedding failed: over budget like any model
// call, otherwise a tool error the model can adapt to, reported as a failing dependency.
func (g *Gate) embeddingFailed(w http.ResponseWriter, current *run, dependency string, err error, answer func(code, detail string)) {
	if errors.Is(err, errBudget) {
		current.overBudget(w, err)
		return
	}
	slog.Warn("embedding failed", "dependency", dependency, "error", err)
	g.cfg.Dependencies.Observe(dependency, "the embedding model failed: "+err.Error())
	answer(protocol.ToolFailed, "the embedding model did not answer")
}

// memoryCapacity is the most records a memory keeps in all partitions, capped by the AgentPolicy's
// maxRecords; 0 is no limit.
func (g *Gate) memoryCapacity(m *memory) int {
	c := g.currentPolicy().MemoryMaxRecords
	if c == 0 || (m.Capacity > 0 && m.Capacity < c) {
		return m.Capacity
	}
	return c
}

// rank scores the n records of a search and returns the indexes of those scoring at least minScore,
// best first, the store's order breaking ties (0001 §14.4 P6). A vector search keeps the store's score,
// the cosine similarity mapped to 0 to 1; a word search scores the share of the query's words a record
// contains, as a word or a word's start, so both stores score alike. Without a query, nothing is
// scored or dropped: the store's newest come first.
func rank(n int, query string, vector bool, minScore float64, text func(int) string, score func(int) *float64) []int {
	kept := make([]int, 0, n)
	words := queryWords(query)
	for i := range n {
		if len(words) == 0 && !vector {
			kept = append(kept, i)
			continue
		}
		if !vector {
			*score(i) = wordShare(words, queryWords(text(i)))
		}
		if *score(i) >= minScore {
			kept = append(kept, i)
		}
	}
	slices.SortStableFunc(kept, func(a, b int) int {
		switch x, y := *score(a), *score(b); {
		case x > y:
			return -1
		case x < y:
			return 1
		}
		return 0
	})
	return kept
}

// queryWords are the lower-case words of a text: runs of letters and digits.
func queryWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// wordShare is the share of words found in text, each as a word or a word's start.
func wordShare(words, text []string) float64 {
	n := 0
	for _, w := range words {
		if slices.ContainsFunc(text, func(t string) bool { return strings.HasPrefix(t, w) }) {
			n++
		}
	}
	return float64(n) / float64(len(words))
}

// scoredHit adds a search result's score, rounded to three places, when the search had a query.
func hitScore(query string, score float64) *float64 {
	if query == "" {
		return nil
	}
	return new(math.Round(score*1000) / 1000)
}

// hits are a search tool's result.
type hits[T any] struct {
	Records []T `json:"records"`
}

// memoryHit is a memory record as the model reads it.
type memoryHit struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Text    string   `json:"text"`
	Created string   `json:"created"`
	Score   *float64 `json:"score,omitempty"`
}

// memoryTTL is a memory's retention, capped by the AgentPolicy's maxRetention.
func (g *Gate) memoryTTL(m *memory) time.Duration {
	ttl := time.Duration(m.TTLSeconds) * time.Second
	if c := time.Duration(g.currentPolicy().MemoryMaxRetentionSeconds) * time.Second; c > 0 && c < ttl {
		ttl = c
	}
	return ttl
}

// ownMemory serves GET and DELETE /v1/memory/{name} (0001 §6.9): the owner's own records of a memory,
// scoped exactly like the tools. Any caller of one of the agent's interfaces may ask for its own.
func (g *Gate) ownMemory(w http.ResponseWriter, r *http.Request) {
	subject, refused := g.authenticate(r)
	if refused != "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
		return
	}
	if len(g.callable(r, subject)) == 0 {
		protocol.WriteProblem(w, http.StatusForbidden, protocol.Forbidden, "the caller may call none of the agent's interfaces")
		return
	}
	user, issuer, token, status, code, detail := g.requestUser(r)
	if code != "" {
		protocol.WriteProblem(w, status, code, detail)
		return
	}
	if user != "" && token == "" && !g.assertsUser(subject) {
		protocol.WriteProblem(w, http.StatusForbidden, protocol.Forbidden, "the caller may not assert a user context")
		return
	}
	m := g.memories[r.PathValue("name")]
	if m == nil {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "the agent uses no memory "+r.PathValue("name"))
		return
	}
	partition, denied := partitionOf(m, user, issuer, subject)
	if denied != "" {
		protocol.WriteProblem(w, http.StatusForbidden, protocol.MemoryAccessDenied, denied)
		return
	}
	if r.Method == http.MethodDelete {
		n, err := g.cfg.MemoryStore.Erase(r.Context(), m.Name, partition)
		if err != nil {
			protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the memory store did not answer")
			return
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"deleted": n})
		return
	}
	recs, err := g.cfg.MemoryStore.Search(r.Context(), m.Name, partition, "", nil, "", maxListedRecords)
	if err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the memory store did not answer")
		return
	}
	if recs == nil {
		recs = []MemoryRecord{}
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"records": recs})
}

// assertsUser reports whether the caller may assert a user context on any of the agent's interfaces.
func (g *Gate) assertsUser(subject string) bool {
	for _, subjects := range g.cfg.UserCallers {
		if slices.Contains(subjects, subject) {
			return true
		}
	}
	return false
}
