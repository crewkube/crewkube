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
	"slices"
	"strings"
	"unicode"

	"github.com/crewkube/crewkube/internal/protocol"
)

// The tools the gate serves itself for an agent that searches its tools (0001 §3, Tool search).
// Their names are reserved: no declared tool may take them.
const (
	ToolsSearch = "tools_search"
	ToolsCall   = "tools_call"
)

// ToolSearch, when set, shows the model only the pinned tools and the two search tools. The operator
// sets it only when the agent declares more tools than its threshold.
type ToolSearch struct {
	Pinned []string `json:"pinned,omitempty"`
}

// searchResults is the most tools one tools_search returns.
const searchResults = 5

var searchToolDefinitions = []protocol.ToolDefinition{
	{Name: ToolsSearch, Description: "Find tools for a task: returns up to five tools with their name, " +
		"description, and input schema. Call a tool you found with " + ToolsCall + ".",
		InputSchema: json.RawMessage(`{"type":"object","required":["query"],"additionalProperties":false,` +
			`"properties":{"query":{"type":"string","description":"Words that describe the task."}}}`)},
	{Name: ToolsCall, Description: "Call a tool found with " + ToolsSearch + ", by its name, with arguments " +
		"that match its input schema.",
		InputSchema: json.RawMessage(`{"type":"object","required":["name","arguments"],"additionalProperties":false,` +
			`"properties":{"name":{"type":"string"},"arguments":{"type":"object"}}}`)},
}

// shown reports whether the model sees a declared tool in its list: every tool, or with tool search only the pinned.
func (g *Gate) shown(name string) bool {
	return g.cfg.ToolSearch == nil || slices.Contains(g.cfg.ToolSearch.Pinned, name)
}

// matchingTools ranks the declared tools by how many of the query's words their name and the Agent's
// description contain, best first and otherwise in declaration order, and returns the best searchResults.
// shortcut: word matching; search by embeddings if it proves insufficient (0001 §3).
func (g *Gate) matchingTools(query string) []Tool {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	type hit struct {
		tool  Tool
		score int
	}
	var hits []hit
	for _, t := range g.cfg.Tools {
		text := strings.ToLower(t.Name + " " + t.Description)
		score := 0
		for _, w := range words {
			if strings.Contains(text, w) {
				score++
			}
		}
		if score > 0 {
			hits = append(hits, hit{t, score})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	tools := make([]Tool, 0, searchResults)
	for _, h := range hits[:min(len(hits), searchResults)] {
		tools = append(tools, h.tool)
	}
	return tools
}
