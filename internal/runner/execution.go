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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// execution is the state of one execution. Nothing in it outlives the request (0002 §3.4).
type execution struct {
	nano   *Nano
	iface  *iface
	token  string
	limits *protocol.Limits

	modelCalls, tokens, toolCalls int
	loaded                        map[string]bool // skills loaded in this execution
	tools                         []tool          // the gate's tools for this execution (0002 §4.3)
	toolNames                     map[string]bool
	logprobs                      []tokenLogprob  // of the last model answer, when the model returned them
	history                       []protocol.Turn // the session's earlier turns (0002 §3.1)
	state                         json.RawMessage // the session's state before this turn
	onDelta                       func(string)    // set on /v1/execute/stream: receives the model's text as it arrives
}

// tokenLogprob is one output token's log probability in a Chat Completions answer.
type tokenLogprob struct {
	Token   string  `json:"token"`
	Logprob float64 `json:"logprob"`
}

// decisionValue finds the chosen option inside a decision answer's JSON.
var decisionValue = regexp.MustCompile(`"decision"\s*:\s*"([^"\\]*)"`)

// optionConfidence is the joint probability of the tokens that spell option inside the decision's JSON
// value (0001 §3): the exponential of their summed log probabilities, quotes and the rest excluded.
// ok is false when the tokens do not spell such a value.
func optionConfidence(tokens []tokenLogprob, option string) (float64, bool) {
	var text strings.Builder
	starts := make([]int, len(tokens))
	for i, t := range tokens {
		starts[i] = text.Len()
		text.WriteString(t.Token)
	}
	loc := decisionValue.FindStringSubmatchIndex(text.String())
	if loc == nil || text.String()[loc[2]:loc[3]] != option || option == "" {
		return 0, false
	}
	sum := 0.0
	for i, t := range tokens {
		if starts[i] < loc[3] && starts[i]+len(t.Token) > loc[2] {
			sum += t.Logprob
		}
	}
	return math.Exp(sum), true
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

// run asks the model and returns the output and, for an interface with session state, the new state,
// repairing a structured answer once (decision 6).
func (e *execution) run(ctx context.Context, input json.RawMessage) (json.RawMessage, json.RawMessage, error) {
	if err := e.readTools(ctx); err != nil {
		return nil, nil, err
	}
	messages := []message{{Role: roleSystem, Content: e.systemPrompt()}}
	messages = append(messages, e.turns()...)
	messages = append(messages, message{Role: roleUser, Content: userPrompt(input)})
	for attempt := 0; ; attempt++ {
		answer, history, err := e.converse(ctx, messages, attempt == 0)
		if err != nil {
			return nil, nil, err
		}
		messages = history
		if e.iface.text {
			out, err := json.Marshal(map[string]string{"text": answer})
			return out, nil, err
		}
		candidate := stripFences(answer)
		problem := schema.Validate(e.iface.output, []byte(candidate))
		var state json.RawMessage
		if problem == "" && e.iface.state {
			var both struct{ Output, State json.RawMessage }
			_ = json.Unmarshal([]byte(candidate), &both)
			candidate, state = string(both.Output), both.State
		}
		if problem == "" && e.iface.decision != nil {
			var d map[string]any
			_ = json.Unmarshal([]byte(candidate), &d)
			// The gate applies minConfidence; the runner only reports the confidence (0002 §2).
			d["unsure"] = false
			if option, _ := d["decision"].(string); e.nano.cfg.Model.TokenProbabilities {
				if c, ok := optionConfidence(e.logprobs, option); ok {
					d["confidence"] = c
				}
			}
			out, err := json.Marshal(d)
			return out, state, err
		}
		if problem == "" {
			var compact bytes.Buffer
			_ = json.Compact(&compact, []byte(candidate))
			return compact.Bytes(), state, nil
		}
		if attempt == 1 {
			return nil, nil, &failure{status: http.StatusBadGateway, code: protocol.InvalidOutput,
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
	if e.iface.state {
		state := "The session has no state yet."
		if len(e.state) > 0 {
			state = "The session's current state is:\n" + string(e.state)
		}
		parts = append(parts, state+"\nAnswer with your output and the session's new state.")
	}
	if !e.iface.text {
		parts = append(parts, "Answer only with JSON that matches this JSON Schema:\n"+string(e.iface.outputRaw))
	}
	return strings.TrimSpace(strings.Join(parts, "\n\n"))
}

// turns gives the model the session's earlier turns as user and assistant messages, in the form of a new
// input and of the model's own answer: plain text for a text interface, otherwise the output as JSON.
// A stateful interface's stored output lacks the state the model gave then, so its answer is the output alone.
func (e *execution) turns() []message {
	messages := make([]message, 0, 2*len(e.history))
	for _, t := range e.history {
		answer := string(t.Output)
		var text struct {
			Text string `json:"text"`
		}
		if e.iface.text && json.Unmarshal(t.Output, &text) == nil {
			answer = text.Text
		}
		messages = append(messages, message{Role: roleUser, Content: userPrompt(t.Input)},
			message{Role: roleAssistant, Content: answer})
	}
	return messages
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
	Model           string          `json:"model"`
	Messages        []message       `json:"messages"`
	ResponseFormat  *responseFormat `json:"response_format,omitempty"`
	Tools           []tool          `json:"tools,omitempty"`
	Logprobs        bool            `json:"logprobs,omitempty"`
	ReasoningEffort string          `json:"reasoning_effort,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
	MaxTokens       int             `json:"max_tokens,omitempty"`
	Stream          bool            `json:"stream,omitempty"`
	StreamOptions   *streamOptions  `json:"stream_options,omitempty"`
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
	Choices []chatChoice `json:"choices"`
	Usage   struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

type chatChoice struct {
	Message struct {
		Content   *string    `json:"content"`
		ToolCalls []toolCall `json:"tool_calls"`
	} `json:"message"`
	Logprobs *chatLogprobs `json:"logprobs"`
}

type chatLogprobs struct {
	Content []tokenLogprob `json:"content"`
}

// converse asks the model until it answers, serving its tool calls: the gate's tools, and load_skill
// while a skill is still unloaded (each skill loads once). The exchange ends when the model answers
// without a tool call, or at the execution's limits or deadline. The repair call offers no tools:
// it only corrects the format, and it gets the strict schema.
func (e *execution) converse(ctx context.Context, messages []message, offerTools bool) (string, []message, error) {
	for {
		var tools []tool
		if offerTools {
			tools = append(tools, e.tools...)
			if len(e.loaded) < len(e.nano.skills) {
				tools = append(tools, e.nano.loadSkill)
			}
		}
		reply, err := e.chat(ctx, messages, tools)
		if err != nil {
			return "", messages, err
		}
		if len(reply.ToolCalls) == 0 || len(tools) == 0 {
			return reply.Content, messages, nil
		}
		messages = append(messages, message{Role: roleAssistant, Content: reply.Content, ToolCalls: reply.ToolCalls})
		for _, call := range reply.ToolCalls {
			toolCtx, span := tracer.Start(ctx, "execute_tool "+call.Function.Name, trace.WithAttributes(
				attribute.String("gen_ai.operation.name", "execute_tool"),
				attribute.String("gen_ai.tool.name", call.Function.Name),
				attribute.String("gen_ai.tool.call.id", call.ID)))
			result, err := e.serveTool(toolCtx, call)
			if err != nil {
				span.SetStatus(codes.Error, err.Error())
				span.End()
				return "", messages, err
			}
			messages = append(messages, message{Role: roleTool, ToolCallID: call.ID, Content: result})
			span.End()
		}
	}
}

// readTools reads the tools the model may see in this execution from the gate (0002 §4.3).
// Without a gateURL (an in-process configuration in tests) the execution has no gate tools.
func (e *execution) readTools(ctx context.Context) error {
	e.toolNames = map[string]bool{}
	if e.nano.cfg.GateURL == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.nano.cfg.GateURL+"/internal/tools", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+e.token)
	resp, err := e.nano.client.Do(req)
	if err != nil {
		return toolFailure(ctx, "the gate's tool definitions are unavailable")
	}
	defer func() { _ = resp.Body.Close() }()
	var list protocol.ToolList
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&list) != nil {
		return &failure{status: http.StatusBadGateway, code: protocol.ToolFailed,
			detail: "the gate's tool definitions are unavailable: " + resp.Status}
	}
	for _, d := range list.Tools {
		params := d.InputSchema
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object"}`)
		}
		e.tools = append(e.tools, tool{Type: functionType,
			Function: toolFunction{Name: d.Name, Description: d.Description, Parameters: params}})
		e.toolNames[d.Name] = true
	}
	return nil
}

// serveTool answers a tool call: load_skill itself, the gate's tools through the gate. A tool the
// model invents is answered here, without a call to the gate. The error ends the execution.
func (e *execution) serveTool(ctx context.Context, call toolCall) (string, error) {
	switch {
	case e.toolNames[call.Function.Name]:
		return e.invokeTool(ctx, call)
	case call.Function.Name == loadSkillTool && len(e.nano.skills) > 0:
		return e.loadSkill(call), nil
	}
	return fmt.Sprintf("There is no tool %q. Use only the tools you were given.", call.Function.Name), nil
}

// invokeTool calls one of the gate's tools (0002 §4.3). A result or an error the model can act on
// becomes the tool result; a problem from the route ends the execution.
func (e *execution) invokeTool(ctx context.Context, call toolCall) (string, error) {
	if l := e.limits; l != nil && l.ToolCalls > 0 && e.toolCalls >= l.ToolCalls {
		return "", &failure{status: http.StatusUnprocessableEntity, code: protocol.BudgetExceeded,
			detail: fmt.Sprintf("limit reached after %d tool calls", e.toolCalls)}
	}
	args := json.RawMessage(call.Function.Arguments)
	if !json.Valid(args) {
		return "Error InvalidInput: the arguments are not valid JSON.", nil
	}
	body, _ := json.Marshal(protocol.ToolInvocation{Arguments: args})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		e.nano.cfg.GateURL+"/internal/tools/"+url.PathEscape(call.Function.Name)+"/invoke", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+e.token)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	e.toolCalls++
	resp, err := e.nano.client.Do(req)
	if err != nil {
		return "", toolFailure(ctx, "the gate did not answer the tool call")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		var p protocol.Problem
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&p)
		switch p.Code {
		case protocol.BudgetExceeded, protocol.CallCycle:
			return "", &failure{status: http.StatusUnprocessableEntity, code: p.Code, detail: p.Detail}
		case protocol.DeadlineExceeded:
			return "", &failure{status: http.StatusGatewayTimeout, code: p.Code, detail: p.Detail}
		}
		return "", &failure{status: http.StatusBadGateway, code: protocol.ToolFailed,
			detail: fmt.Sprintf("tool %s: the gate answered %s %s", call.Function.Name, resp.Status, p.Detail)}
	}
	var answer protocol.ToolAnswer
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		return "", toolFailure(ctx, "the gate's answer to a tool call could not be read")
	}
	if answer.Error != nil {
		return "Error " + answer.Error.Code + ": " + answer.Error.Detail, nil
	}
	return string(answer.Result), nil
}

// toolFailure explains a failed tool route call: the deadline, the gate closing the connection, or the route.
func toolFailure(ctx context.Context, detail string) error {
	if ctx.Err() != nil {
		return contextFailure(ctx, detail)
	}
	return &failure{status: http.StatusBadGateway, code: protocol.ToolFailed, detail: detail}
}

// loadSkill answers a load_skill call.
func (e *execution) loadSkill(call toolCall) string {
	var args struct {
		Name string `json:"name"`
	}
	if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
		return "Invalid arguments. Call load_skill with {\"name\": \"<skill>\"}."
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
// A call that offers tools never sends response_format: servers with constrained decoding,
// such as Ollama and vLLM, apply it to every token, so the model could never call a tool. The Messages
// API applies output_config only to the final answer, so it is sent with tools too.
func (e *execution) chat(ctx context.Context, messages []message, tools []tool) (message, error) {
	if l := e.limits; l != nil && (l.ModelCalls > 0 && e.modelCalls >= l.ModelCalls || l.Tokens > 0 && e.tokens >= l.Tokens) {
		return message{}, &failure{status: http.StatusUnprocessableEntity, code: protocol.BudgetExceeded,
			detail: fmt.Sprintf("limit reached after %d model calls and %d tokens", e.modelCalls, e.tokens)}
	}
	structured := !e.iface.text && !e.nano.noResponseFormat.Load() &&
		(len(tools) == 0 || e.nano.cfg.Model.Protocol == protocol.AnthropicMessages)
	reply, status, err := e.call(ctx, messages, tools, structured)
	for range 2 { // each adjustment leaves one refused setting out, so at most two
		if f, ok := errors.AsType[*failure](err); !ok || !f.adjusted {
			break
		}
		reply, status, err = e.call(ctx, messages, tools, structured)
	}
	if status == http.StatusBadRequest && structured {
		if reply, _, err = e.call(ctx, messages, tools, false); err == nil {
			e.nano.noResponseFormat.Store(true)
		}
	}
	return reply, err
}

// usage is a model answer's token count.
type usage struct{ input, output, total int }

// providerNames are the gen_ai.provider.name values of the OpenTelemetry GenAI conventions.
var providerNames = map[string]string{
	"anthropic": "anthropic", "openai": "openai", "gemini": "gcp.gemini", "azure-openai": "azure.ai.openai",
}

// tracer follows the global tracer provider, which runners/nano sets up (internal/telemetry).
var tracer = otel.Tracer("crewkube.com/nano")

// call sends one request in the agent's protocol and returns the reply, or the model's HTTP status with a
// failure. It is one GenAI inference span, "chat <model>", whose trace the gate passes on to the model.
func (e *execution) call(ctx context.Context, messages []message, tools []tool, structured bool) (message, int, error) {
	model := e.nano.cfg.Model
	provider := providerNames[model.Type]
	if provider == "" {
		provider = model.Type
	}
	ctx, span := tracer.Start(ctx, "chat "+model.Name, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
		attribute.String("gen_ai.operation.name", "chat"),
		attribute.String("gen_ai.provider.name", provider),
		attribute.String("gen_ai.request.model", model.Name)))
	defer span.End()
	reply, status, u, err := e.send(ctx, messages, tools, structured)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(attribute.String("error.type", errorType(status, err)))
		return reply, status, err
	}
	span.SetAttributes(attribute.Int("gen_ai.usage.input_tokens", u.input), attribute.Int("gen_ai.usage.output_tokens", u.output))
	return reply, status, nil
}

// errorType names a failed model call for error.type: the model's HTTP status, or the failure's code.
func errorType(status int, err error) string {
	if status != 0 {
		return strconv.Itoa(status)
	}
	if f, ok := errors.AsType[*failure](err); ok && f.code != "" {
		return f.code
	}
	return "_OTHER"
}

// send makes the HTTP request of one model call.
func (e *execution) send(ctx context.Context, messages []message, tools []tool, structured bool) (
	message, int, usage, error) {
	model := e.nano.cfg.Model
	anthropic := model.Protocol == protocol.AnthropicMessages
	var body any
	var sentLogprobs, sentEffort bool // what the provider may refuse, below
	path := "/chat/completions"
	var settings protocol.ModelSettings
	if model.Settings != nil {
		settings = *model.Settings
	}
	if anthropic {
		req := anthropicBody(model.Name, messages, tools)
		req.Temperature, req.MaxTokens = settings.Temperature, e.maxTokens(cmp.Or(settings.MaxOutputTokens, anthropicMaxTokens))
		if structured {
			req.OutputConfig = &anthropicOutputConfig{Format: anthropicFormat{Type: "json_schema", Schema: e.iface.outputRaw}}
		}
		req.Stream = e.onDelta != nil
		body, path = req, "/v1/messages"
	} else {
		// Token probabilities only for decisions, where they give the confidence (0001 §3).
		chat := chatRequest{Model: model.Name, Messages: messages, Tools: tools,
			Logprobs:    e.iface.decision != nil && model.TokenProbabilities && !e.nano.noLogprobs.Load(),
			Temperature: settings.Temperature, MaxTokens: e.maxTokens(settings.MaxOutputTokens)}
		if len(tools) > 0 && e.nano.noReasoningWithTools.Load() {
			chat.ReasoningEffort = "none"
		}
		sentLogprobs, sentEffort = chat.Logprobs, chat.ReasoningEffort != ""
		if structured {
			chat.ResponseFormat = &responseFormat{Type: "json_schema",
				JSONSchema: jsonSchema{Name: e.iface.name, Schema: e.iface.outputRaw}}
		}
		if e.onDelta != nil {
			chat.Stream, chat.StreamOptions = true, &streamOptions{IncludeUsage: true}
		}
		body = chat
	}
	data, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, model.BaseURL+path, bytes.NewReader(data))
	if err != nil {
		return message{}, 0, usage{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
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
		return message{}, 0, usage{}, contextFailure(ctx, "the model did not answer")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		answer, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		var p protocol.Problem
		if json.Unmarshal(answer, &p) == nil && p.Code == protocol.ServerToolNotAllowed { // the gate's refusal (0002 §4.2)
			return message{}, resp.StatusCode, usage{}, &failure{status: resp.StatusCode, code: p.Code, detail: p.Detail}
		}
		detail := "the model answered " + resp.Status
		if m := providerMessage(bytes.NewReader(answer)); m != "" {
			detail += ": " + m
		}
		return message{}, resp.StatusCode, usage{}, &failure{status: http.StatusServiceUnavailable, code: protocol.ModelUnavailable,
			detail: detail, retryAfter: resp.Header.Get("Retry-After"),
			adjusted: resp.StatusCode == http.StatusBadRequest && e.adjust(providerParam(answer), sentLogprobs, len(tools) > 0 && !sentEffort)}
	}
	var reply message
	var u usage
	var ok bool
	if anthropic {
		var answer anthropicResponse
		var err error
		if e.onDelta != nil {
			answer, err = readAnthropicStream(resp.Body, e.onDelta)
		} else {
			err = json.NewDecoder(resp.Body).Decode(&answer)
		}
		if err != nil {
			return message{}, 0, usage{}, contextFailure(ctx, "the model's answer could not be read")
		}
		reply, u, ok = answer.reply()
	} else {
		var completion chatResponse
		var err error
		if e.onDelta != nil {
			completion, err = readChatStream(resp.Body, e.onDelta)
		} else {
			err = json.NewDecoder(resp.Body).Decode(&completion)
		}
		if err != nil {
			return message{}, 0, usage{}, contextFailure(ctx, "the model's answer could not be read")
		}
		reply, u, ok = completion.reply()
		e.logprobs = nil
		if len(completion.Choices) > 0 && completion.Choices[0].Logprobs != nil {
			e.logprobs = completion.Choices[0].Logprobs.Content
		}
	}
	e.tokens += u.total
	if !ok {
		return message{}, 0, u, &failure{status: http.StatusServiceUnavailable, code: protocol.ModelUnavailable,
			detail: "the model's answer has no content"}
	}
	return reply, http.StatusOK, u, nil
}

// maxTokens caps the output tokens asked for at what the run's token limit leaves (0002 §2); 0 stays 0, not asked.
func (e *execution) maxTokens(want int) int {
	if l := e.limits; want > 0 && l != nil && l.Tokens > 0 {
		return min(want, l.Tokens-e.tokens)
	}
	return want
}

// reply turns a completion into its first choice's message; ok is false without content and tool calls.
func (c *chatResponse) reply() (message, usage, bool) {
	u := usage{input: c.Usage.PromptTokens, output: c.Usage.CompletionTokens, total: c.Usage.TotalTokens}
	if len(c.Choices) == 0 {
		return message{}, u, false
	}
	m := c.Choices[0].Message
	reply := message{Role: roleAssistant, ToolCalls: m.ToolCalls}
	if m.Content != nil {
		reply.Content = *m.Content
	}
	return reply, u, m.Content != nil || len(m.ToolCalls) > 0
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

// keyLike matches what could be a credential in a provider's error message, such as OpenAI's
// "Incorrect API key provided: sk-proj-…", and any long token.
var keyLike = regexp.MustCompile(`(?i)\b(sk|key|token|aiza)[-_][\w.*-]{4,}|[\w*-]{32,}`)

// providerMessage is the message of a provider's error answer, so a caller learns why the model
// refused, such as a model that no longer exists: one line, at most 200 characters, credentials masked.
// It reads OpenAI-style and Anthropic-style errors ({"error":{"message"}}), a plain string error,
// and the gate's and gateway's own problem details ({"detail"}).
// adjust records a setting the provider refused, if the call sent it, so that later calls leave it out.
func (e *execution) adjust(param string, sentLogprobs, toolsWithReasoning bool) bool {
	switch {
	case param == "logprobs" && sentLogprobs:
		e.nano.noLogprobs.Store(true)
	case param == "reasoning_effort" && toolsWithReasoning:
		e.nano.noReasoningWithTools.Store(true)
	default:
		return false
	}
	return true
}

// providerParam is the parameter an OpenAI-style error names, {"error": {"param": ...}}.
func providerParam(body []byte) string {
	var answer struct {
		Error struct {
			Param string `json:"param"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &answer)
	return answer.Error.Param
}

func providerMessage(body io.Reader) string {
	var answer struct {
		Error  json.RawMessage `json:"error"`
		Detail string          `json:"detail"`
	}
	if json.NewDecoder(io.LimitReader(body, 16<<10)).Decode(&answer) != nil {
		return ""
	}
	var nested struct {
		Message string `json:"message"`
	}
	var plain string
	m := answer.Detail
	switch {
	case json.Unmarshal(answer.Error, &nested) == nil && nested.Message != "":
		m = nested.Message
	case json.Unmarshal(answer.Error, &plain) == nil && plain != "":
		m = plain
	}
	m = keyLike.ReplaceAllString(strings.Join(strings.Fields(m), " "), "[redacted]")
	if r := []rune(m); len(r) > 200 {
		m = string(r[:200]) + "…"
	}
	return m
}
