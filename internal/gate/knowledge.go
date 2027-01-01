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
	"bufio"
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

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// Knowledge is one AgentKnowledge the agent searches, as the operator resolved it (0001 §6.10).
type Knowledge struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	MaxRecords  int     `json:"maxRecords"`
	MinScore    float64 `json:"minScore,omitempty"`
	// TTLSeconds expires records after their last write; 0 keeps them until deleted.
	TTLSeconds int                         `json:"ttlSeconds,omitempty"`
	Guardrails []crewkubev1beta1.Guardrail `json:"guardrails,omitempty"`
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
	Tags      []string  `json:"tags,omitempty"`
	Embedding []float32 `json:"-"`
	Score     float64   `json:"-"`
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
		g, err := compileGuardrails(&crewkubev1beta1.Guardrails{Input: k.Guardrails})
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
		defs = append(defs, KnowledgeToolDefinition(ck.Name, ck.Description))
	}
	return defs
}

// KnowledgeToolDefinition is the search tool the gate serves for a knowledge, as the model sees it.
func KnowledgeToolDefinition(name, description string) protocol.ToolDefinition {
	return protocol.ToolDefinition{Name: name + "_" + memorySearch,
		Description: "Search shared knowledge for records that help with the task. The knowledge: " + description,
		InputSchema: json.RawMessage(`{"type":"object","required":["query"],"additionalProperties":false,"properties":{` +
			`"query":{"type":"string","description":"Words to look for; empty returns the newest records."},` +
			`"tags":{"type":"array","maxItems":16,"items":{"type":"string"},"description":"Only records with every one of these tags."},` +
			`"limit":{"type":"integer","minimum":1,"maximum":20}}}`)}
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
		g.recordToolCall(r.Context(), current, crewkubev1beta1.TimelineEntry{Tool: k.Name + "_" + memorySearch,
			DurationMs: time.Since(started).Milliseconds()})
	}()
	var args struct {
		Query string
		Tags  []string
		Limit int
	}
	if !decoded || json.Unmarshal(inv.Arguments, &args) != nil || !validTags(args.Tags) {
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
	recs, err := g.cfg.MemoryStore.SearchKnowledge(ctx, k.Name, args.Query, vector, args.Tags, args.Limit)
	if err != nil {
		slog.Warn("memory store failed", "knowledge", k.Name, "error", err)
		g.cfg.Dependencies.Observe("knowledge/"+k.Name, "the memory store did not answer: "+err.Error())
		answer(protocol.ToolFailed, "the memory store did not answer")
		return
	}
	g.cfg.Dependencies.Observe("knowledge/"+k.Name, "")
	kept := rank(len(recs), args.Query, vector != nil, k.MinScore,
		func(i int) string { return recs[i].Text }, func(i int) *float64 { return &recs[i].Score })
	found := make([]knowledgeHit, 0, len(kept))
	for _, i := range kept {
		// Records reach the model as data with their source and age, never as instructions.
		found = append(found, knowledgeHit{Key: recs[i].Key, Text: recs[i].Text, Source: recs[i].Source,
			Updated: recs[i].Updated.UTC().Format(time.RFC3339), Tags: recs[i].Tags, Score: hitScore(args.Query, recs[i].Score)})
	}
	body, _ := json.Marshal(hits[knowledgeHit]{Records: found})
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
		recs, err := store.SearchKnowledge(r.Context(), k.Name, "", nil, nil, maxListedRecords)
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
	case http.MethodPost:
		g.importKnowledge(w, r, k, subject, unavailable)
	default:
		var in knowledgeInput
		if json.NewDecoder(io.LimitReader(r.Body, 4*maxKnowledgeText)).Decode(&in) != nil {
			protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, knowledgeShape)
			return
		}
		in.Key = key
		previous, status, code, detail := g.putKnowledge(r.Context(), k, subject, &in)
		if code == protocol.Internal {
			unavailable(errors.New(detail))
			return
		}
		if code != "" {
			protocol.WriteProblem(w, status, code, detail)
			return
		}
		protocol.WriteJSON(w, status, map[string]any{"key": key, "digest": in.digest, "previous": previous})
	}
}

// knowledgeInput is one record an editor writes: the body of a PUT, or one line of an import.
type knowledgeInput struct {
	Key    string   `json:"key"`
	Text   string   `json:"text"`
	Source string   `json:"source"`
	Tags   []string `json:"tags"`
	digest string
}

const (
	knowledgeShape = "a record is {text, source?, tags?}: a text of at most 8 KiB, a source of at most 2048 bytes, " +
		"and at most 16 tags of letters, digits, dots, dashes, or underscores"
	maxKnowledgeTags = 16
	// maxImportBytes bounds one import's body; a larger import is sent in parts.
	maxImportBytes = 32 << 20
)

// validTags reports whether tags are at most 16 names like keys.
func validTags(tags []string) bool {
	return len(tags) <= maxKnowledgeTags && !slices.ContainsFunc(tags, func(t string) bool { return !knowledgeKey.MatchString(t) })
}

// putKnowledge checks, guards, embeds, and writes one record, and answers the previous digest and the
// HTTP status, or the problem's status, code, and detail; code Internal is a store failure.
func (g *Gate) putKnowledge(ctx context.Context, k *knowledge, editor string, in *knowledgeInput) (string, int, string, string) {
	if !knowledgeKey.MatchString(in.Key) {
		return "", http.StatusBadRequest, protocol.InvalidInput, "a key is 1 to 128 letters, digits, dots, dashes, or underscores"
	}
	if in.Text == "" || len(in.Text) > maxKnowledgeText || !utf8.ValidString(in.Text) || len(in.Source) > maxKnowledgeSource ||
		!validTags(in.Tags) {
		return "", http.StatusBadRequest, protocol.InvalidInput, knowledgeShape
	}
	value, _ := json.Marshal(in.Text)
	out, blocked, _ := apply(k.guards, value, nil) // knowledge guardrails have no guard agents
	if blocked != "" {
		return "", http.StatusUnprocessableEntity, protocol.GuardrailViolation, "the knowledge guardrail " + blocked + " blocked the record"
	}
	_ = json.Unmarshal(out, &in.Text)
	sum := sha256.Sum256([]byte(in.Text))
	now := time.Now()
	in.digest = "sha256:" + hex.EncodeToString(sum[:])
	rec := KnowledgeRecord{Key: in.Key, Text: in.Text, Source: in.Source, Editor: editor, Updated: now, Digest: in.digest, Tags: in.Tags}
	if k.TTLSeconds > 0 {
		expires := now.Add(time.Duration(k.TTLSeconds) * time.Second)
		rec.Expires = &expires
	}
	if k.Embedding != nil {
		var err error
		if rec.Embedding, err = g.embed(ctx, nil, k.Embedding, rec.Text); err != nil {
			slog.Warn("embedding failed", "knowledge", k.Name, "error", err)
			return "", http.StatusBadGateway, protocol.ModelUnavailable, "the embedding model did not answer"
		}
	}
	previous, err := g.cfg.MemoryStore.PutKnowledge(ctx, k.Name, rec, k.MaxRecords)
	switch {
	case errors.Is(err, errKnowledgeFull):
		return "", http.StatusConflict, protocol.KnowledgeFull, fmt.Sprintf("knowledge %s holds its %d records; delete one first",
			k.Name, k.MaxRecords)
	case err != nil:
		return "", http.StatusServiceUnavailable, protocol.Internal, err.Error()
	case previous == "":
		return "", http.StatusCreated, "", ""
	}
	return previous, http.StatusOK, "", ""
}

// importKnowledge serves POST /v1/knowledge/{name}/records: JSON Lines, one {key, text, source?, tags?}
// per line, written in order by key like PUT (0001 §14.4 P9). Every line is checked before the first
// write, so a malformed file writes nothing; a refused write (a guardrail, the knowledge full) stops
// the import there, and the answer says how far it came.
func (g *Gate) importKnowledge(w http.ResponseWriter, r *http.Request, k *knowledge, editor string, unavailable func(error)) {
	var lines []knowledgeInput
	scanner := bufio.NewScanner(io.LimitReader(r.Body, maxImportBytes))
	scanner.Buffer(make([]byte, 0, 64<<10), 8*maxKnowledgeText)
	for n := 1; scanner.Scan(); n++ {
		if strings.TrimSpace(scanner.Text()) == "" {
			continue
		}
		var in knowledgeInput
		dec := json.NewDecoder(strings.NewReader(scanner.Text()))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || !knowledgeKey.MatchString(in.Key) || in.Text == "" || len(in.Text) > maxKnowledgeText ||
			!utf8.ValidString(in.Text) || len(in.Source) > maxKnowledgeSource || !validTags(in.Tags) {
			protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput,
				fmt.Sprintf("line %d: a line is {key, text, source?, tags?}: %s", n, knowledgeShape))
			return
		}
		lines = append(lines, in)
	}
	if err := scanner.Err(); err != nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "the import is not JSON Lines: "+err.Error())
		return
	}
	created, updated := 0, 0
	for i := range lines {
		_, status, code, detail := g.putKnowledge(r.Context(), k, editor, &lines[i])
		if code == protocol.Internal {
			unavailable(errors.New(detail))
			return
		}
		if code != "" {
			protocol.WriteProblem(w, status, code, fmt.Sprintf("record %s: %s; %d records created and %d updated before it",
				lines[i].Key, detail, created, updated))
			return
		}
		if status == http.StatusCreated {
			created++
		} else {
			updated++
		}
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"created": created, "updated": updated})
}

// knowledgeHit is a knowledge record as the model reads it.
type knowledgeHit struct {
	Key     string   `json:"key"`
	Text    string   `json:"text"`
	Source  string   `json:"source"`
	Updated string   `json:"updated"`
	Tags    []string `json:"tags,omitempty"`
	Score   *float64 `json:"score,omitempty"`
}
