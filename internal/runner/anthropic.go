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
	"bufio"
	"encoding/json"
	"io"
	"strings"
)

// The Anthropic Messages API (0002 §5). Nano keeps its conversation as Chat Completions messages
// and translates them for each call, so the rest of the loop is the same for both protocols.

const (
	anthropicVersion = "2023-06-01"
	blockText        = "text"
	blockToolUse     = "tool_use"
)

// anthropicMaxTokens caps an answer when the model's settings give no maxOutputTokens: the Messages API requires a cap.
const anthropicMaxTokens = 4096

type anthropicRequest struct {
	Model        string                 `json:"model"`
	MaxTokens    int                    `json:"max_tokens"`
	Temperature  *float64               `json:"temperature,omitempty"`
	System       string                 `json:"system,omitempty"`
	Messages     []anthropicMessage     `json:"messages"`
	Tools        []anthropicTool        `json:"tools,omitempty"`
	OutputConfig *anthropicOutputConfig `json:"output_config,omitempty"`
	Stream       bool                   `json:"stream,omitempty"`
}

// anthropicOutputConfig asks for structured output: the answer's text is JSON of the schema.
type anthropicOutputConfig struct {
	Format anthropicFormat `json:"format"`
}

type anthropicFormat struct {
	Type   string          `json:"type"`
	Schema json.RawMessage `json:"schema"`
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
// Structured output is asked for in the system prompt, which names the schema, and with output_config
// when the call offers no tools; the answer is validated either way.
func anthropicBody(model string, messages []message, tools []tool) anthropicRequest {
	req := anthropicRequest{Model: model}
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
				blocks = append(blocks, anthropicBlock{Type: blockToolUse, ID: c.ID, Name: c.Function.Name, Input: input})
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
		case blockToolUse:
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

// anthropicEvent is one event of a streamed Messages answer.
type anthropicEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message struct {
		Usage struct {
			InputTokens int `json:"input_tokens"`
		} `json:"usage"`
	} `json:"message"`
	ContentBlock anthropicBlock `json:"content_block"`
	Delta        struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
	} `json:"delta"`
	Usage struct {
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// readAnthropicStream assembles a streamed Messages answer into the answer it stands for, passing each
// piece of text to onDelta as it arrives. A tool's input arrives as pieces of JSON, joined here.
func readAnthropicStream(body io.Reader, onDelta func(string)) (anthropicResponse, error) {
	var answer anthropicResponse
	var inputs []strings.Builder
	lines := bufio.NewScanner(body)
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data:")
		if !ok {
			continue
		}
		var e anthropicEvent
		if err := json.Unmarshal([]byte(strings.TrimSpace(data)), &e); err != nil {
			return answer, err
		}
		switch e.Type {
		case "message_start":
			answer.Usage.InputTokens = e.Message.Usage.InputTokens
		case "content_block_start":
			for len(answer.Content) <= e.Index {
				answer.Content = append(answer.Content, anthropicBlock{})
				inputs = append(inputs, strings.Builder{})
			}
			b := e.ContentBlock
			b.Input = nil
			answer.Content[e.Index] = b
		case "content_block_delta":
			if e.Index >= len(answer.Content) {
				continue
			}
			switch e.Delta.Type {
			case "text_delta":
				answer.Content[e.Index].Text += e.Delta.Text
				onDelta(e.Delta.Text)
			case "input_json_delta":
				inputs[e.Index].WriteString(e.Delta.PartialJSON)
			}
		case "message_delta":
			answer.Usage.OutputTokens = e.Usage.OutputTokens
		case "error":
			return answer, io.ErrUnexpectedEOF
		}
	}
	for i := range answer.Content {
		if answer.Content[i].Type == blockToolUse {
			answer.Content[i].Input = json.RawMessage(cmpOr(inputs[i].String(), "{}"))
		}
	}
	return answer, lines.Err()
}

func cmpOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
