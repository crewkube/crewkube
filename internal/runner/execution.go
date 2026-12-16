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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// execution is the state of one execution. Nothing in it outlives the request (0002 §3.4).
type execution struct {
	nano   *Nano
	iface  *iface
	token  string
	limits *protocol.Limits

	modelCalls, tokens int
	loaded             map[string]bool // skills loaded in this execution
}

const (
	roleAssistant = "assistant"
	roleSystem    = "system"
	roleUser      = "user"
	roleTool      = "tool"
)

// message is one OpenAI chat message.
type message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type tool struct {
	Type     string       `json:"type"`
	Function toolFunction `json:"function"`
}

type toolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// run asks the model and returns the output, repairing a structured answer once (decision 6).
func (e *execution) run(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
	messages := []message{{Role: roleSystem, Content: e.systemPrompt()}, {Role: roleUser, Content: userPrompt(input)}}
	for attempt := 0; ; attempt++ {
		answer, history, err := e.converse(ctx, messages)
		if err != nil {
			return nil, err
		}
		messages = history
		if e.iface.text {
			return json.Marshal(map[string]string{"text": answer})
		}
		candidate := stripFences(answer)
		problem := schema.Validate(e.iface.output, []byte(candidate))
		if problem == "" && e.iface.decision != nil {
			var d map[string]any
			_ = json.Unmarshal([]byte(candidate), &d)
			// shortcut: no confidence until token probabilities (v0.2), so a decision is never unsure.
			d["unsure"] = false
			return json.Marshal(d)
		}
		if problem == "" {
			var compact bytes.Buffer
			_ = json.Compact(&compact, []byte(candidate))
			return compact.Bytes(), nil
		}
		if attempt == 1 {
			return nil, &failure{status: http.StatusBadGateway, code: protocol.InvalidOutput,
				detail: "the model's answer did not match the output schema after one repair: " + problem}
		}
		messages = append(messages,
			message{Role: roleAssistant, Content: answer},
			message{Role: roleUser, Content: repairPrompt(problem)})
	}
}

// systemPrompt combines the agent's and the interface's instructions, and for structured
// output names the schema, which helps models that do not enforce response_format.
func (e *execution) systemPrompt() string {
	parts := []string{e.nano.cfg.Instructions}
	if e.iface.instructions != "" {
		parts = append(parts, e.iface.instructions)
	}
	if len(e.nano.skills) > 0 {
		parts = append(parts, e.nano.skillsPrompt)
	}
	if d := e.iface.decision; d != nil {
		parts = append(parts, decisionPrompt(d))
	}
	if !e.iface.text {
		parts = append(parts, "Answer only with JSON that matches this JSON Schema:\n"+string(e.iface.outputRaw))
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

// decisionPrompt lists the options with their meaning, then the examples (0001 §3, Decision interfaces).
func decisionPrompt(d *protocol.Decision) string {
	var b strings.Builder
	b.WriteString("Decide by choosing exactly one of these options:")
	for _, o := range d.Options {
		fmt.Fprintf(&b, "\n- %s: %s", o.Name, o.Description)
	}
	if d.Reason {
		b.WriteString("\nGive a short reason.")
	}
	if len(d.Examples) > 0 {
		b.WriteString("\n\nExamples:")
		for _, ex := range d.Examples {
			fmt.Fprintf(&b, "\nInput: %s\nDecision: %s", ex.Input, ex.Decision)
		}
	}
	return b.String()
}

// userPrompt is the prompt itself for the input {prompt: string}, otherwise the input as JSON.
func userPrompt(input json.RawMessage) string {
	var p map[string]json.RawMessage
	var prompt string
	if json.Unmarshal(input, &p) == nil && len(p) == 1 && json.Unmarshal(p["prompt"], &prompt) == nil {
		return prompt
	}
	return string(input)
}

func repairPrompt(problem string) string {
	return "Your answer did not match the required JSON Schema: " + problem +
		". Answer again with only the corrected JSON."
}

// stripFences removes a Markdown code fence around a JSON answer, which small models often add.
func stripFences(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "```") || !strings.HasSuffix(s, "```") || len(s) < 6 {
		return s
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "```"), "```")
	if i := strings.IndexByte(s, '\n'); i >= 0 && !strings.HasPrefix(strings.TrimSpace(s), "{") {
		s = s[i+1:] // drop a language tag such as "json"
	}
	return strings.TrimSpace(s)
}

type chatRequest struct {
	Model          string          `json:"model"`
	Messages       []message       `json:"messages"`
	ResponseFormat *responseFormat `json:"response_format,omitempty"`
	Tools          []tool          `json:"tools,omitempty"`
}

type responseFormat struct {
	Type       string     `json:"type"`
	JSONSchema jsonSchema `json:"json_schema"`
}

type jsonSchema struct {
	Name   string          `json:"name"`
	Schema json.RawMessage `json:"schema"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content   *string    `json:"content"`
			ToolCalls []toolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		TotalTokens int `json:"total_tokens"`
	} `json:"usage"`
}

// converse asks the model until it answers, serving its load_skill calls. The tool is offered only
// while a skill is still unloaded, and each skill loads once, so the exchange ends.
func (e *execution) converse(ctx context.Context, messages []message) (string, []message, error) {
	for {
		var tools []tool
		if len(e.loaded) < len(e.nano.skills) {
			tools = []tool{e.nano.loadSkill}
		}
		reply, err := e.chat(ctx, messages, tools)
		if err != nil {
			return "", messages, err
		}
		if len(reply.ToolCalls) == 0 || tools == nil {
			return reply.Content, messages, nil
		}
		messages = append(messages, message{Role: roleAssistant, Content: reply.Content, ToolCalls: reply.ToolCalls})
		for _, call := range reply.ToolCalls {
			messages = append(messages, message{Role: roleTool, ToolCallID: call.ID, Content: e.serveTool(call)})
		}
	}
}

// serveTool answers a tool call; nano's only tool is load_skill.
func (e *execution) serveTool(call toolCall) string {
	var args struct {
		Name string `json:"name"`
	}
	if call.Function.Name != loadSkillTool || json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
		return "Unknown tool or arguments. The only tool is load_skill with {\"name\": \"<skill>\"}."
	}
	content, ok := e.nano.skills[args.Name]
	if !ok {
		return fmt.Sprintf("There is no skill %q.", args.Name)
	}
	if e.loaded[args.Name] {
		return fmt.Sprintf("The skill %q is already loaded above.", args.Name)
	}
	e.loaded[args.Name] = true
	return content
}

// chat makes one model call through the gate, within the execution's limits. A provider that refuses
// the output schema as response_format gets the call again without it; the system prompt names the
// schema and nano validates the answer (0001 §5), and later calls skip response_format.
func (e *execution) chat(ctx context.Context, messages []message, tools []tool) (message, error) {
	if l := e.limits; l != nil && (l.ModelCalls > 0 && e.modelCalls >= l.ModelCalls || l.Tokens > 0 && e.tokens >= l.Tokens) {
		return message{}, &failure{status: http.StatusUnprocessableEntity, code: protocol.BudgetExceeded,
			detail: fmt.Sprintf("limit reached after %d model calls and %d tokens", e.modelCalls, e.tokens)}
	}
	structured := !e.iface.text && !e.nano.noResponseFormat.Load()
	reply, status, err := e.call(ctx, messages, tools, structured)
	if status == http.StatusBadRequest && structured {
		if reply, _, err = e.call(ctx, messages, tools, false); err == nil {
			e.nano.noResponseFormat.Store(true)
		}
	}
	return reply, err
}

// call sends one request in the agent's protocol and returns the reply, or the model's HTTP status with a failure.
func (e *execution) call(ctx context.Context, messages []message, tools []tool, structured bool) (message, int, error) {
	model := e.nano.cfg.Model
	anthropic := model.Protocol == protocol.AnthropicMessages
	var body any
	path := "/chat/completions"
	if anthropic {
		body, path = anthropicBody(model.Name, messages, tools), "/v1/messages"
	} else {
		chat := chatRequest{Model: model.Name, Messages: messages, Tools: tools}
		if structured {
			chat.ResponseFormat = &responseFormat{Type: "json_schema",
				JSONSchema: jsonSchema{Name: e.iface.name, Schema: e.iface.outputRaw}}
		}
		body = chat
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, model.BaseURL+path, bytes.NewReader(data))
	if err != nil {
		return message{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	// The execution token goes where the provider's SDK sends its key (0002 §4.1).
	if anthropic {
		req.Header.Set("X-Api-Key", e.token)
		req.Header.Set("Anthropic-Version", anthropicVersion)
	} else {
		req.Header.Set("Authorization", "Bearer "+e.token)
	}
	e.modelCalls++
	resp, err := e.nano.client.Do(req)
	if err != nil {
		return message{}, 0, contextFailure(ctx, "the model did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return message{}, resp.StatusCode, &failure{status: http.StatusServiceUnavailable, code: protocol.ModelUnavailable,
			detail: "the model answered " + resp.Status, retryAfter: resp.Header.Get("Retry-After")}
	}
	var reply message
	var tokens int
	var ok bool
	if anthropic {
		var answer anthropicResponse
		if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
			return message{}, 0, contextFailure(ctx, "the model's answer could not be read")
		}
		reply, tokens, ok = answer.reply()
	} else {
		var completion chatResponse
		if err := json.NewDecoder(resp.Body).Decode(&completion); err != nil {
			return message{}, 0, contextFailure(ctx, "the model's answer could not be read")
		}
		reply, tokens, ok = completion.reply()
	}
	e.tokens += tokens
	if !ok {
		return message{}, 0, &failure{status: http.StatusServiceUnavailable, code: protocol.ModelUnavailable,
			detail: "the model's answer has no content"}
	}
	return reply, http.StatusOK, nil
}

// reply turns a completion into its first choice's message; ok is false without content and tool calls.
func (c *chatResponse) reply() (message, int, bool) {
	if len(c.Choices) == 0 {
		return message{}, c.Usage.TotalTokens, false
	}
	m := c.Choices[0].Message
	reply := message{Role: roleAssistant, ToolCalls: m.ToolCalls}
	if m.Content != nil {
		reply.Content = *m.Content
	}
	return reply, c.Usage.TotalTokens, m.Content != nil || len(m.ToolCalls) > 0
}

// contextFailure explains a failed model call: the deadline, the gate closing the connection, or the model.
func contextFailure(ctx context.Context, detail string) error {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &failure{status: http.StatusGatewayTimeout, code: protocol.DeadlineExceeded, detail: "the deadline passed"}
	case ctx.Err() != nil:
		return &failure{cancelledByTheGate: true}
	}
	return &failure{status: http.StatusServiceUnavailable, code: protocol.ModelUnavailable, detail: detail}
}
