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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// Knowledge is one AgentKnowledge the agent searches, as the operator resolved it (0001 §6.10).
type Knowledge struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	MaxRecords  int    `json:"maxRecords"`
	// TTLSeconds expires records after their last write; 0 keeps them until deleted.
	TTLSeconds int                          `json:"ttlSeconds,omitempty"`
	Guardrails []crewkubev1alpha1.Guardrail `json:"guardrails,omitempty"`
	// Editors are the subjects that may write records.
	Editors   []string   `json:"editors"`
	Embedding *Embedding `json:"embedding,omitempty"`
}

// KnowledgeRecord is one record of a knowledge with its provenance.
type KnowledgeRecord struct {
	Key     string     `json:"key"`
	Text    string     `json:"text"`
	Source  string     `json:"source,omitempty"`
	Editor  string     `json:"editor"`
	Updated time.Time  `json:"updated"`
	Expires *time.Time `json:"expires,omitempty"`
	// Digest is the text's SHA-256; Previous the digest of the version it replaced.
	Digest    string    `json:"digest"`
	Previous  string    `json:"previous,omitempty"`
	Embedding []float32 `json:"-"`
}

const (
	maxKnowledgeText   = 8 << 10
	maxKnowledgeSource = 2048
)

var (
	errKnowledgeFull = errors.New("the knowledge holds its maxRecords")
	knowledgeKey     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
)

// knowledge is a configured knowledge with its compiled guardrails.
type knowledge struct {
	Knowledge
	guards []guard
}

func newKnowledge(list []Knowledge) (map[string]*knowledge, error) {
	out := map[string]*knowledge{}
	for _, k := range list {
		g, err := compileGuardrails(&crewkubev1alpha1.Guardrails{Input: k.Guardrails})
		if err != nil {
			return nil, fmt.Errorf("knowledge %s: %w", k.Name, err)
		}
		out[k.Name] = &knowledge{Knowledge: k, guards: g.input}
	}
	return out, nil
}

// knowledgeTool finds the knowledge of a tool name such as billing_search; there is no other tool.
func (g *Gate) knowledgeTool(name string) *knowledge {
	prefix, ok := strings.CutSuffix(name, "_"+memorySearch)
	if !ok {
		return nil
	}
	return g.knowledge[prefix]
}

func (g *Gate) knowledgeToolDefinitions() []protocol.ToolDefinition {
	defs := make([]protocol.ToolDefinition, 0, len(g.cfg.Knowledge))
	for _, ck := range g.cfg.Knowledge {
		defs = append(defs, protocol.ToolDefinition{Name: ck.Name + "_" + memorySearch,
			Description: "Search shared knowledge for records that help with the task. The knowledge: " + ck.Description,
			InputSchema: json.RawMessage(`{"type":"object","required":["query"],"additionalProperties":false,"properties":{` +
				`"query":{"type":"string","description":"Words to look for; empty returns the newest records."},` +
				`"limit":{"type":"integer","minimum":1,"maximum":20}}}`)})
	}
	return defs
}

// knowledgeCall serves one call of a knowledge's search tool, counted like any tool call.
func (g *Gate) knowledgeCall(w http.ResponseWriter, r *http.Request, current *run, k *knowledge,
	inv protocol.ToolInvocation, decoded bool, answer func(code, detail string)) {
	current.toolCalls.Add(1)
	if err := current.budget.take(dimToolCalls); err != nil {
		current.overBudget(w, err)
		return
	}
	started := time.Now()
	defer func() {
		g.recordToolCall(r.Context(), current, crewkubev1alpha1.TimelineEntry{Tool: k.Name + "_" + memorySearch,
			DurationMs: time.Since(started).Milliseconds()})
	}()
	var args struct {
		Query string
		Limit int
	}
	if !decoded || json.Unmarshal(inv.Arguments, &args) != nil {
		answer(protocol.InvalidInput, "the arguments do not match the tool's input schema")
		return
	}
	if args.Limit <= 0 || args.Limit > maxMemoryResults {
		args.Limit = 5
	}
	ctx, cancel := context.WithDeadline(r.Context(), current.deadline)
	defer cancel()
	var vector []float32
	var err error
	if k.Embedding != nil && args.Query != "" {
		if vector, err = g.embed(ctx, current, k.Embedding, args.Query); err != nil {
			g.embeddingFailed(w, current, "knowledge/"+k.Name, err, answer)
			return
		}
	}
	recs, err := g.cfg.MemoryStore.SearchKnowledge(ctx, k.Name, args.Query, vector, args.Limit)
	if err != nil {
		slog.Warn("memory store failed", "knowledge", k.Name, "error", err)
		g.cfg.Dependencies.Observe("knowledge/"+k.Name, "the memory store did not answer: "+err.Error())
		answer(protocol.ToolFailed, "the memory store did not answer")
		return
	}
	g.cfg.Dependencies.Observe("knowledge/"+k.Name, "")
	type hit struct {
		Key     string `json:"key"`
		Text    string `json:"text"`
		Source  string `json:"source"`
		Updated string `json:"updated"`
	}
	var result struct {
		Records []hit `json:"records"`
	}
	result.Records = make([]hit, 0, len(recs))
	for _, rec := range recs {
		// Records reach the model as data with their source and age, never as instructions.
		result.Records = append(result.Records, hit{rec.Key, rec.Text, rec.Source, rec.Updated.UTC().Format(time.RFC3339)})
	}
	body, _ := json.Marshal(result)
	protocol.WriteJSON(w, http.StatusOK, protocol.ToolAnswer{Result: body})
}

// editKnowledge serves the editors' routes (0001 §6.10): GET /v1/knowledge/{name} lists the records,
// PUT and DELETE /v1/knowledge/{name}/records/{key} write and delete one. Only the knowledge's editors
// may; agents get no route to write.
func (g *Gate) editKnowledge(w http.ResponseWriter, r *http.Request) {
	subject, refused := g.authenticate(r)
	if refused != "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
		return
	}
	k := g.knowledge[r.PathValue("name")]
	if k == nil {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "the agent uses no knowledge "+r.PathValue("name"))
		return
	}
	if !slices.Contains(k.Editors, subject) {
		protocol.WriteProblem(w, http.StatusForbidden, protocol.Forbidden, "the caller is no editor of knowledge "+k.Name)
		return
	}
	store, key := g.cfg.MemoryStore, r.PathValue("key")
	unavailable := func(err error) {
		slog.Warn("memory store failed", "knowledge", k.Name, "error", err)
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the memory store did not answer")
	}
	switch r.Method {
	case http.MethodGet:
		recs, err := store.SearchKnowledge(r.Context(), k.Name, "", nil, maxListedRecords)
		if err != nil {
			unavailable(err)
			return
		}
		if recs == nil {
			recs = []KnowledgeRecord{}
		}
		protocol.WriteJSON(w, http.StatusOK, struct {
			Records []KnowledgeRecord `json:"records"`
		}{recs})
	case http.MethodDelete:
		ok, err := store.DeleteKnowledge(r.Context(), k.Name, key)
		switch {
		case err != nil:
			unavailable(err)
		case !ok:
			protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "no record with that key")
		default:
			protocol.WriteJSON(w, http.StatusOK, map[string]any{"deleted": key})
		}
	default:
		g.putKnowledge(w, r, k, subject, key, unavailable)
	}
}

func (g *Gate) putKnowledge(w http.ResponseWriter, r *http.Request, k *knowledge, editor, key string, unavailable func(error)) {
	var in struct {
		Text   string `json:"text"`
		Source string `json:"source"`
	}
	if !knowledgeKey.MatchString(key) {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput,
			"a key is 1 to 128 letters, digits, dots, dashes, or underscores")
		return
	}
	if json.NewDecoder(io.LimitReader(r.Body, 4*maxKnowledgeText)).Decode(&in) != nil || in.Text == "" ||
		len(in.Text) > maxKnowledgeText || !utf8.ValidString(in.Text) || len(in.Source) > maxKnowledgeSource {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput,
			"a record is {text, source?}: a text of at most 8 KiB and a source of at most 2048 bytes")
		return
	}
	value, _ := json.Marshal(in.Text)
	out, blocked, _ := apply(k.guards, value, nil) // knowledge guardrails have no guard agents
	if blocked != "" {
		protocol.WriteProblem(w, http.StatusUnprocessableEntity, protocol.GuardrailViolation,
			"the knowledge guardrail "+blocked+" blocked the record")
		return
	}
	_ = json.Unmarshal(out, &in.Text)
	sum := sha256.Sum256([]byte(in.Text))
	now := time.Now()
	rec := KnowledgeRecord{Key: key, Text: in.Text, Source: in.Source, Editor: editor, Updated: now,
		Digest: "sha256:" + hex.EncodeToString(sum[:])}
	if k.TTLSeconds > 0 {
		expires := now.Add(time.Duration(k.TTLSeconds) * time.Second)
		rec.Expires = &expires
	}
	if k.Embedding != nil {
		var err error
		if rec.Embedding, err = g.embed(r.Context(), nil, k.Embedding, rec.Text); err != nil {
			slog.Warn("embedding failed", "knowledge", k.Name, "error", err)
			protocol.WriteProblem(w, http.StatusBadGateway, protocol.ModelUnavailable, "the embedding model did not answer")
			return
		}
	}
	previous, err := g.cfg.MemoryStore.PutKnowledge(r.Context(), k.Name, rec, k.MaxRecords)
	switch {
	case errors.Is(err, errKnowledgeFull):
		protocol.WriteProblem(w, http.StatusConflict, protocol.KnowledgeFull,
			fmt.Sprintf("knowledge %s holds its %d records; delete one first", k.Name, k.MaxRecords))
		return
	case err != nil:
		unavailable(err)
		return
	}
	status := http.StatusOK
	if previous == "" {
		status = http.StatusCreated
	}
	protocol.WriteJSON(w, status, map[string]any{"key": key, "digest": rec.Digest, "previous": previous})
}
