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
}

// message is one OpenAI chat message.
type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// run asks the model and returns the output, repairing a structured answer once (decision 6).
func (e *execution) run(ctx context.Context, input json.RawMessage) (json.RawMessage, error) {
	messages := []message{{Role: "system", Content: e.systemPrompt()}, {Role: "user", Content: userPrompt(input)}}
	for attempt := 0; ; attempt++ {
		answer, err := e.chat(ctx, messages)
		if err != nil {
			return nil, err
		}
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
			message{Role: "assistant", Content: answer},
			message{Role: "user", Content: repairPrompt(problem)})
	}
}

// systemPrompt combines the agent's and the interface's instructions, and for structured
// output names the schema, which helps models that do not enforce response_format.
func (e *execution) systemPrompt() string {
	parts := []string{e.nano.cfg.Instructions}
	if e.iface.instructions != "" {
		parts = append(parts, e.iface.instructions)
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
			Content *string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage struct {
		TotalTokens int `json:"total_tokens"`
	} `json:"usage"`
}

// chat makes one model call through the gate, within the execution's limits.
func (e *execution) chat(ctx context.Context, messages []message) (string, error) {
	if l := e.limits; l != nil && (l.ModelCalls > 0 && e.modelCalls >= l.ModelCalls || l.Tokens > 0 && e.tokens >= l.Tokens) {
		return "", &failure{status: http.StatusUnprocessableEntity, code: protocol.BudgetExceeded,
			detail: fmt.Sprintf("limit reached after %d model calls and %d tokens", e.modelCalls, e.tokens)}
	}
	body := chatRequest{Model: e.nano.cfg.Model.Name, Messages: messages}
	if !e.iface.text {
		body.ResponseFormat = &responseFormat{Type: "json_schema",
			JSONSchema: jsonSchema{Name: e.iface.name, Schema: e.iface.outputRaw}}
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.nano.cfg.Model.BaseURL+"/chat/completions", bytes.NewReader(data))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.token) // where the SDK sends its key (0002 §4.1)
	e.modelCalls++
	resp, err := e.nano.client.Do(req)
	if err != nil {
		return "", contextFailure(ctx, "the model did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", &failure{status: http.StatusServiceUnavailable, code: protocol.ModelUnavailable,
			detail: "the model answered " + resp.Status, retryAfter: resp.Header.Get("Retry-After")}
	}
	var completion chatResponse
	if err := json.NewDecoder(resp.Body).Decode(&completion); err != nil {
		return "", contextFailure(ctx, "the model's answer could not be read")
	}
	e.tokens += completion.Usage.TotalTokens
	if len(completion.Choices) == 0 || completion.Choices[0].Message.Content == nil {
		return "", &failure{status: http.StatusServiceUnavailable, code: protocol.ModelUnavailable,
			detail: "the model's answer has no content"}
	}
	return *completion.Choices[0].Message.Content, nil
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
