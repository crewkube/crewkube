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
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// Memory is one AgentMemory the agent uses, as the operator resolved it (0001 §6.9).
type Memory struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Partition is user or caller.
	Partition string `json:"partition"`
	// Write is set for the effective mode readWrite: the agent also gets the save and forget tools.
	Write      bool                         `json:"write,omitempty"`
	TTLSeconds int                          `json:"ttlSeconds"`
	MaxRecords int                          `json:"maxRecords"`
	Guardrails []crewkubev1alpha1.Guardrail `json:"guardrails,omitempty"`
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
}

// MemoryStore keeps the records of a namespace's memories, each in a partition the gate sets.
type MemoryStore interface {
	// Save stores a record and drops the partition's oldest beyond keep.
	Save(ctx context.Context, memory, partition string, rec MemoryRecord, keep int) error
	// Search returns at most limit unexpired records matching any word of the query, best first; an
	// empty query returns the newest. kind, when set, filters.
	Search(ctx context.Context, memory, partition, query, kind string, limit int) ([]MemoryRecord, error)
	// Forget deletes one record of the partition and reports whether it existed.
	Forget(ctx context.Context, memory, partition, id string) (bool, error)
	// Erase deletes every record of the partition and returns how many.
	Erase(ctx context.Context, memory, partition string) (int64, error)
}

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
		g, err := compileGuardrails(&crewkubev1alpha1.Guardrails{Input: m.Guardrails})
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
	kinds, _ := json.Marshal(memoryKinds)
	var defs []protocol.ToolDefinition
	for _, cm := range g.cfg.Memories {
		m := g.memories[cm.Name]
		defs = append(defs, protocol.ToolDefinition{Name: m.Name + "_" + memorySearch,
			Description: "Search your memory for records that help with the task. The memory: " + m.Description,
			InputSchema: json.RawMessage(`{"type":"object","required":["query"],"additionalProperties":false,"properties":{` +
				`"query":{"type":"string","description":"Words to look for; empty returns the newest records."},` +
				`"kind":{"enum":` + string(kinds) + `},"limit":{"type":"integer","minimum":1,"maximum":20}}}`)})
		if !m.Write {
			continue
		}
		defs = append(defs,
			protocol.ToolDefinition{Name: m.Name + "_" + memorySave,
				Description: "Save one short, self-contained record worth remembering in later conversations. The memory: " + m.Description,
				InputSchema: json.RawMessage(`{"type":"object","required":["text","kind"],"additionalProperties":false,"properties":{` +
					`"text":{"type":"string","maxLength":2048},"kind":{"enum":` + string(kinds) + `}}}`)},
			protocol.ToolDefinition{Name: m.Name + "_" + memoryForget,
				Description: "Delete one record of the memory by the id a search returned. The memory: " + m.Description,
				InputSchema: json.RawMessage(`{"type":"object","required":["id"],"additionalProperties":false,` +
					`"properties":{"id":{"type":"string"}}}`)})
	}
	return defs
}

// partitionOf is the run's partition of a memory, or the tool error why the run may not use it. No
// tool takes a user: the partition comes from the trusted user context or the caller's identity.
func partitionOf(m *memory, user, issuer, caller string) (string, string) {
	switch {
	case m.Partition == string(crewkubev1alpha1.PartitionCaller) && user != "":
		return "", "a caller memory cannot be used in a run for a user"
	case m.Partition == string(crewkubev1alpha1.PartitionCaller):
		return "caller:" + caller, ""
	case user == "":
		return "", "a user memory needs a run for a user"
	}
	return "user:" + issuer + "\n" + user, ""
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
		g.recordToolCall(r.Context(), current, crewkubev1alpha1.TimelineEntry{Tool: m.Name + "_" + op,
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
		var recs []MemoryRecord
		recs, err = store.Search(ctx, m.Name, partition, args.Query, args.Kind, limit)
		found := make([]map[string]any, 0, len(recs))
		for _, rec := range recs {
			// Records reach the model as data with their kind and age, never as instructions.
			found = append(found, map[string]any{"id": rec.ID, "kind": rec.Kind, "text": rec.Text,
				"saved": rec.Created.UTC().Format(time.RFC3339)})
		}
		result = map[string]any{"records": found}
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
		err = store.Save(ctx, m.Name, partition, rec, m.MaxRecords)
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
	if len(g.callable(subject)) == 0 {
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
	recs, err := g.cfg.MemoryStore.Search(r.Context(), m.Name, partition, "", "", maxListedRecords)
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
