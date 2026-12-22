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

package runner

import (
	"encoding/json"
	"strings"
)

// The Anthropic Messages API (0002 §5). Nano keeps its conversation as Chat Completions messages
// and translates them for each call, so the rest of the loop is the same for both protocols.

const (
	anthropicVersion = "2023-06-01"
	blockText        = "text"
)

// anthropicMaxTokens caps every answer, which the Messages API requires.
// shortcut: a fixed cap of 4096 output tokens, derive it from the run's token limit when Agents can set an output limit.
const anthropicMaxTokens = 4096

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    string             `json:"system,omitempty"`
	Messages  []anthropicMessage `json:"messages"`
	Tools     []anthropicTool    `json:"tools,omitempty"`
}

type anthropicMessage struct {
	Role    string           `json:"role"`
	Content []anthropicBlock `json:"content"`
}

// anthropicBlock is a text, tool_use, or tool_result content block.
type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicResponse struct {
	Content []anthropicBlock `json:"content"`
	Usage   struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// anthropicBody translates a conversation: the system message becomes the system field, and tool
// results become tool_result blocks of a user message, all results of one turn in the same message.
// Structured output is asked for in the system prompt, which names the schema; the answer is validated.
// shortcut: no output_format json_schema, offer it once nano's providers are checked to accept it.
func anthropicBody(model string, messages []message, tools []tool) anthropicRequest {
	req := anthropicRequest{Model: model, MaxTokens: anthropicMaxTokens}
	for _, m := range messages {
		switch m.Role {
		case roleSystem:
			req.System = m.Content
		case roleTool:
			block := anthropicBlock{Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content}
			if n := len(req.Messages); n > 0 && req.Messages[n-1].Content[0].Type == "tool_result" {
				req.Messages[n-1].Content = append(req.Messages[n-1].Content, block)
				continue
			}
			req.Messages = append(req.Messages, anthropicMessage{Role: roleUser, Content: []anthropicBlock{block}})
		default:
			var blocks []anthropicBlock
			if m.Content != "" || len(m.ToolCalls) == 0 {
				blocks = append(blocks, anthropicBlock{Type: blockText, Text: m.Content})
			}
			for _, c := range m.ToolCalls {
				input := json.RawMessage(c.Function.Arguments)
				if !json.Valid(input) {
					input = json.RawMessage(`{}`)
				}
				blocks = append(blocks, anthropicBlock{Type: "tool_use", ID: c.ID, Name: c.Function.Name, Input: input})
			}
			req.Messages = append(req.Messages, anthropicMessage{Role: m.Role, Content: blocks})
		}
	}
	for _, t := range tools {
		req.Tools = append(req.Tools, anthropicTool{
			Name: t.Function.Name, Description: t.Function.Description, InputSchema: t.Function.Parameters})
	}
	return req
}

// reply turns an answer into a Chat Completions message; ok is false when it has no content at all.
func (a *anthropicResponse) reply() (message, usage, bool) {
	var text strings.Builder
	m := message{Role: roleAssistant}
	for _, b := range a.Content {
		switch b.Type {
		case blockText:
			text.WriteString(b.Text)
		case "tool_use":
			c := toolCall{ID: b.ID, Type: functionType}
			c.Function.Name, c.Function.Arguments = b.Name, string(b.Input)
			m.ToolCalls = append(m.ToolCalls, c)
		}
	}
	m.Content = text.String()
	u := usage{input: a.Usage.InputTokens, output: a.Usage.OutputTokens}
	u.total = u.input + u.output
	return m, u, len(a.Content) > 0
}
