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

// Package fakemodel is a scripted model server for tests. It speaks the
// OpenAI-compatible Chat Completions, Responses, and Embeddings APIs and the Anthropic Messages API,
// returns the replies it was given in order, and records every request, so
// tests never depend on a real model.
package fakemodel

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Reply is one scripted answer.
type Reply struct {
	// Text is the assistant's text, for example the JSON of a structured output.
	Text string
	// ToolCalls makes the reply a tool call instead of a final answer.
	ToolCalls []ToolCall
	// Logprobs are returned as token probabilities (Chat Completions only).
	Logprobs []TokenLogprob
	// Status, if set, answers with this HTTP error status instead of a reply.
	Status int
	// RetryAfter sets the Retry-After header of an error reply.
	RetryAfter string
	// Delay holds the reply back, or until the client gives up.
	Delay time.Duration
	// FromSchema answers a request for structured output (Chat Completions response_format
	// json_schema) with a minimal instance of its schema instead of Text: the first enum value,
	// every required property, empty or zero values otherwise.
	FromSchema bool
	// CallTools makes a request that offers tools but has no tool result yet get a call of the
	// first tool, with a minimal instance of its parameters; once a tool result is there, the
	// answer is Text followed by a new line and the last tool result.
	CallTools bool
	// DescribeTools, with CallTools, appends a line "tool <name>: <description>" for every offered
	// tool to the final answer, so tests can see what the model was shown.
	DescribeTools bool
	// CallAllTools, with CallTools, calls every offered tool in turn, one per request, and answers
	// with Text followed by every tool result.
	CallAllTools bool
	// TokenLogprob, when not zero, answers a request that asks for logprobs with the text split into
	// tokens of up to four bytes, each with this log probability (Chat Completions only).
	TokenLogprob float64
	// EchoUserMessages appends the request's user messages, in order and joined by " | ", to the
	// final answer, so tests can see which earlier turns of a session the model got.
	EchoUserMessages bool
	// ArgsFromUser, with CallTools, fills every string argument of a tool call with the last user
	// message instead of "fake", so tests choose what a tool gets.
	ArgsFromUser bool
	// OnlyTools, with CallTools, offers the model only the tools whose name contains it, so a runner's
	// own tools (such as a coding agent's shell) are never called.
	OnlyTools string
	// Choose, with FromSchema, answers this value for an enum that has it instead of the first value, so
	// tests can pick a decision option.
	Choose string
}

// ToolCall is one tool call requested by the model. Arguments is JSON.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// TokenLogprob is the log probability of one output token.
type TokenLogprob struct {
	Token   string  `json:"token"`
	Logprob float64 `json:"logprob"`
}

// Request is a request the server received.
type Request struct {
	Path   string
	Header http.Header
	Body   map[string]any
}

// Server is an http.Handler. Use it with httptest.NewServer.
type Server struct {
	// APIKey, when set, is required in the Authorization (bearer), x-api-key, or api-key header,
	// as a provider requires its key; without it the answer is 401.
	APIKey string
	// RefuseResponseFormat answers 400 to a request with a response_format or an Anthropic
	// output_config format, as providers do that
	// refuse a schema, without using up a reply.
	RefuseResponseFormat bool
	// ReasoningModel answers 400 naming the parameter, as OpenAI's reasoning models do in Chat
	// Completions, to logprobs and to tools without reasoning_effort none.
	ReasoningModel bool
	// ServedModel, when set, names the model in every answer instead of the requested one, as a
	// gateway does that maps an alias to a model.
	ServedModel string

	mu       sync.Mutex
	replies  []Reply
	next     int
	requests []Request
}

// New returns a server that answers with the replies in order and repeats
// the last one when they run out.
func New(replies ...Reply) *Server {
	return &Server{replies: replies}
}

// embed answers an OpenAI embeddings request without using up a reply: a bag of words, each word
// hashed into one of the requested dimensions (16 by default) and normalized, so texts that share
// words are near. The usage counts one token per word.
func (s *Server) embed(w http.ResponseWriter, r *http.Request, body map[string]any) {
	s.mu.Lock()
	s.requests = append(s.requests, Request{Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
	s.mu.Unlock()
	input, _ := body["input"].(string)
	dims := 16
	if d, ok := body["dimensions"].(float64); ok && d >= 1 && d <= 4096 {
		dims = int(d)
	}
	vector := make([]float64, dims)
	words := strings.FieldsFunc(strings.ToLower(input), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, word := range words {
		h := fnv.New32a()
		_, _ = h.Write([]byte(word))
		vector[h.Sum32()%uint32(dims)]++
	}
	var norm float64
	for _, v := range vector {
		norm += v * v
	}
	for i := range vector {
		if norm > 0 {
			vector[i] /= math.Sqrt(norm)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "model": body["model"],
		"data":  []any{map[string]any{"object": "embedding", "index": 0, "embedding": vector}},
		"usage": map[string]int{"prompt_tokens": len(words), "total_tokens": len(words)}})
}

// Requests returns a copy of the requests received so far.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// authorized says whether the request carries the APIKey in one of the headers providers use.
func (s *Server) authorized(r *http.Request) bool {
	return s.APIKey == "" || r.Header.Get("Authorization") == "Bearer "+s.APIKey ||
		r.Header.Get("X-Api-Key") == s.APIKey || r.Header.Get("Api-Key") == s.APIKey
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	anthropic, embeddings := strings.HasSuffix(r.URL.Path, "/messages"), strings.HasSuffix(r.URL.Path, "/embeddings")
	responses := strings.HasSuffix(r.URL.Path, "/responses")
	if !anthropic && !embeddings && !responses && !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.authorized(r) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid api key","type":"authentication_error"}}`))
		return
	}
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, anthropic, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if embeddings {
		s.embed(w, r, body)
		return
	}
	if s.ReasoningModel && !anthropic && refusedByReasoningModel(w, body) {
		return
	}
	if s.RefuseResponseFormat && (body["response_format"] != nil || body["output_config"] != nil) {
		writeError(w, anthropic, http.StatusBadRequest, "response_format is not supported")
		return
	}
	reply, n := s.record(Request{Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
	stream, _ := body["stream"].(bool)
	if responses {
		body = chatView(body)
	}

	if reply.Delay > 0 {
		select {
		case <-time.After(reply.Delay):
		case <-r.Context().Done():
			return
		}
	}
	if reply.Status != 0 && reply.Status != http.StatusOK {
		if reply.RetryAfter != "" {
			w.Header().Set("Retry-After", reply.RetryAfter)
		}
		writeError(w, anthropic, reply.Status, http.StatusText(reply.Status))
		return
	}
	reply = shape(reply, body, responses)
	model, _ := body["model"].(string)
	if s.ServedModel != "" {
		model = s.ServedModel
	}
	switch {
	case responses && stream:
		writeResponsesStream(w, reply, model, n)
		return
	case responses:
		writeJSON(w, http.StatusOK, responseObject(reply, model, n))
		return
	}
	if stream && anthropic {
		writeMessagesStream(w, messagesResponse(reply, model, n))
		return
	}
	if stream {
		options, _ := body["stream_options"].(map[string]any)
		withUsage, _ := options["include_usage"].(bool)
		writeStream(w, reply, model, n, withUsage)
		return
	}
	if anthropic {
		writeJSON(w, http.StatusOK, messagesResponse(reply, model, n))
	} else {
		writeJSON(w, http.StatusOK, chatResponse(reply, model, n))
	}
}

// shape is the scripted reply for this request: its tool calls, echoes, schema instance, and logprobs.
func shape(reply Reply, body map[string]any, responses bool) Reply {
	if reply.CallTools {
		reply = withTools(reply, body)
	}
	if responses {
		calls := slices.Clone(reply.ToolCalls)
		for i := range calls {
			calls[i].Name = offeredName(body, calls[i].Name)
		}
		reply.ToolCalls = calls
	}
	reply = withEcho(reply, body)
	if reply.FromSchema && len(reply.ToolCalls) == 0 {
		if sch, ok := requestedSchema(body); ok {
			b, _ := json.Marshal(instanceOf(sch, reply.Choose, "fake"))
			reply.Text = string(b)
		}
	}
	if asked, _ := body["logprobs"].(bool); asked && reply.TokenLogprob != 0 && len(reply.Logprobs) == 0 {
		for t := reply.Text; t != ""; {
			n := min(4, len(t))
			reply.Logprobs = append(reply.Logprobs, TokenLogprob{Token: t[:n], Logprob: reply.TokenLogprob})
			t = t[n:]
		}
	}
	return reply
}

func (s *Server) record(req Request) (Reply, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, req)
	n := len(s.requests)
	if len(s.replies) == 0 {
		return Reply{}, n
	}
	i := s.next
	if s.next < len(s.replies)-1 {
		s.next++
	}
	return s.replies[i], n
}

// Chat Completions response shapes.
type chatToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function chatFunction `json:"function"`
}

type chatFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type chatMessage struct {
	Role      string         `json:"role"`
	Content   *string        `json:"content"`
	ToolCalls []chatToolCall `json:"tool_calls,omitempty"`
}

type chatLogprobs struct {
	Content []TokenLogprob `json:"content"`
}

type chatChoice struct {
	Index        int           `json:"index"`
	Message      chatMessage   `json:"message"`
	FinishReason string        `json:"finish_reason"`
	Logprobs     *chatLogprobs `json:"logprobs,omitempty"`
}

type chatUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type chatCompletion struct {
	ID      string       `json:"id"`
	Object  string       `json:"object"`
	Created int64        `json:"created"`
	Model   string       `json:"model"`
	Choices []chatChoice `json:"choices"`
	Usage   chatUsage    `json:"usage"`
}

// Messages API response shapes.
type contentBlock struct {
	Type  string          `json:"type"`
	Text  string          `json:"text,omitempty"`
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`
}

type messagesUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

type message struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	Role       string         `json:"role"`
	Model      string         `json:"model"`
	Content    []contentBlock `json:"content"`
	StopReason string         `json:"stop_reason"`
	Usage      messagesUsage  `json:"usage"`
}

type apiError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Param   string `json:"param,omitempty"`
}

func chatResponse(r Reply, model string, n int) chatCompletion {
	text := r.Text
	msg := chatMessage{Role: "assistant", Content: &text}
	finish := "stop"
	if len(r.ToolCalls) > 0 {
		for _, c := range r.ToolCalls {
			msg.ToolCalls = append(msg.ToolCalls, chatToolCall{
				ID: c.ID, Type: "function", Function: chatFunction{Name: c.Name, Arguments: c.Arguments},
			})
		}
		if r.Text == "" {
			msg.Content = nil
		}
		finish = "tool_calls"
	}
	choice := chatChoice{Message: msg, FinishReason: finish}
	if len(r.Logprobs) > 0 {
		choice.Logprobs = &chatLogprobs{Content: r.Logprobs}
	}
	return chatCompletion{
		ID:      fmt.Sprintf("chatcmpl-fake-%d", n),
		Object:  "chat.completion",
		Model:   model,
		Choices: []chatChoice{choice},
		Usage:   chatUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
	}
}

func messagesResponse(r Reply, model string, n int) message {
	content := []contentBlock{}
	if r.Text != "" {
		content = append(content, contentBlock{Type: "text", Text: r.Text})
	}
	stop := "end_turn"
	for _, c := range r.ToolCalls {
		content = append(content, contentBlock{Type: "tool_use", ID: c.ID, Name: c.Name, Input: json.RawMessage(c.Arguments)})
		stop = "tool_use"
	}
	return message{
		ID:         fmt.Sprintf("msg_fake_%d", n),
		Type:       "message",
		Role:       "assistant",
		Model:      model,
		Content:    content,
		StopReason: stop,
		Usage:      messagesUsage{InputTokens: 10, OutputTokens: 5},
	}
}

// refusedByReasoningModel answers what OpenAI's reasoning models refuse in Chat Completions.
func refusedByReasoningModel(w http.ResponseWriter, body map[string]any) bool {
	var refused apiError
	switch {
	case body["logprobs"] == true:
		refused = apiError{Message: "With this reasoning effort, omit the listed fields", Param: "logprobs"}
	case body["tools"] != nil && body["reasoning_effort"] != "none":
		refused = apiError{Param: "reasoning_effort",
			Message: "On this model, function tools conflict with the default 'reasoning_effort'"}
	default:
		return false
	}
	refused.Type = "invalid_request_error"
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": refused})
	return true
}

func writeError(w http.ResponseWriter, anthropic bool, status int, message string) {
	e := apiError{Type: "api_error", Message: message}
	if anthropic {
		writeJSON(w, status, struct {
			Type  string   `json:"type"`
			Error apiError `json:"error"`
		}{"error", e})
		return
	}
	writeJSON(w, status, struct {
		Error apiError `json:"error"`
	}{e})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// requestedSchema is the output schema of a Chat Completions response_format or an Anthropic
// output_config format.
func requestedSchema(body map[string]any) (map[string]any, bool) {
	rf, _ := body["response_format"].(map[string]any)
	js, _ := rf["json_schema"].(map[string]any)
	if sch, ok := js["schema"].(map[string]any); ok {
		return sch, true
	}
	oc, _ := body["output_config"].(map[string]any)
	format, _ := oc["format"].(map[string]any)
	sch, ok := format["schema"].(map[string]any)
	return sch, ok
}

// writeMessagesStream answers a streaming Messages request with the events of the Anthropic API:
// message_start with the input tokens, each block's start, its text in two text_delta events or its
// tool input as input_json_delta events, its stop, then message_delta with the output tokens and
// message_stop. Every event is flushed on its own.
func writeMessagesStream(w http.ResponseWriter, m message) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(event string, data any) {
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	start := m
	start.Content, start.StopReason = []contentBlock{}, ""
	start.Usage.OutputTokens = 0
	send("message_start", map[string]any{"type": "message_start", "message": start})
	for i, b := range m.Content {
		empty := b
		empty.Text, empty.Input = "", json.RawMessage(`{}`)
		if b.Type == "text" {
			empty.Input = nil
		}
		send("content_block_start", map[string]any{"type": "content_block_start", fieldIndex: i, "content_block": empty})
		delta := func(d map[string]any) {
			send("content_block_delta", map[string]any{"type": "content_block_delta", fieldIndex: i, "delta": d})
		}
		if b.Type == "text" {
			half := len(b.Text) / 2
			delta(map[string]any{"type": "text_delta", "text": b.Text[:half]})
			delta(map[string]any{"type": "text_delta", "text": b.Text[half:]})
		} else {
			half := len(b.Input) / 2
			delta(map[string]any{"type": "input_json_delta", "partial_json": string(b.Input[:half])})
			delta(map[string]any{"type": "input_json_delta", "partial_json": string(b.Input[half:])})
		}
		send("content_block_stop", map[string]any{"type": "content_block_stop", fieldIndex: i})
	}
	send("message_delta", map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": m.StopReason},
		"usage": map[string]int{"output_tokens": m.Usage.OutputTokens}})
	send("message_stop", map[string]any{"type": "message_stop"})
}

// instanceOf returns a minimal value that matches the schema, for the schemas tests use; an enum answers
// choose if it has it.
func instanceOf(sch map[string]any, choose, text string) any {
	if enum, ok := sch["enum"].([]any); ok && len(enum) > 0 {
		if choose != "" && slices.Contains(enum, any(choose)) {
			return choose
		}
		return enum[0]
	}
	if c, ok := sch["const"]; ok {
		return c
	}
	t, _ := sch["type"].(string)
	if list, ok := sch["type"].([]any); ok && len(list) > 0 {
		t, _ = list[0].(string)
	}
	switch t {
	case "object":
		out := map[string]any{}
		props, _ := sch["properties"].(map[string]any)
		required, _ := sch["required"].([]any)
		for _, name := range required {
			n, _ := name.(string)
			p, _ := props[n].(map[string]any)
			out[n] = instanceOf(p, choose, text)
		}
		return out
	case "array":
		return []any{}
	case "integer", "number":
		if m, ok := sch["minimum"].(float64); ok {
			return m
		}
		return 0
	case "boolean":
		return false
	case "null":
		return nil
	}
	return text
}

// withTools applies CallTools to one request, in Chat Completions or Messages API shapes.
func withTools(reply Reply, body map[string]any) Reply {
	messages, _ := body["messages"].([]any)
	var results []string
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		if msg["role"] == "tool" {
			content, _ := msg["content"].(string)
			results = append(results, content)
		}
		blocks, _ := msg["content"].([]any)
		for _, b := range blocks {
			if block, _ := b.(map[string]any); block["type"] == "tool_result" {
				content, _ := block["content"].(string)
				results = append(results, content)
			}
		}
	}
	tools, _ := body["tools"].([]any)
	if reply.OnlyTools != "" {
		tools = slices.DeleteFunc(slices.Clone(tools), func(t any) bool {
			tool, _ := t.(map[string]any)
			if fn, ok := tool["function"].(map[string]any); ok {
				tool = fn
			}
			name, _ := tool["name"].(string)
			return !strings.Contains(name, reply.OnlyTools)
		})
	}
	next := 0
	if reply.CallAllTools {
		next = len(results)
	}
	if len(results) > 0 && (!reply.CallAllTools || next >= len(tools)) {
		if reply.CallAllTools {
			reply.Text += "\n" + strings.Join(results, "\n")
		} else {
			reply.Text += "\n" + results[len(results)-1]
		}
		for _, t := range tools {
			if reply.DescribeTools {
				tool, _ := t.(map[string]any)
				if fn, ok := tool["function"].(map[string]any); ok {
					tool = fn
				}
				reply.Text += fmt.Sprintf("\ntool %v: %v", tool["name"], tool["description"])
			}
		}
		return reply
	}
	if len(tools) == 0 {
		return reply
	}
	tool, _ := tools[next].(map[string]any)
	fn, _ := tool["function"].(map[string]any)
	name, _ := fn["name"].(string)
	params, _ := fn["parameters"].(map[string]any)
	if fn == nil { // Messages API: the tool itself has name and input_schema
		name, _ = tool["name"].(string)
		params, _ = tool["input_schema"].(map[string]any)
	}
	text := "fake"
	if users := userMessages(body); reply.ArgsFromUser && len(users) > 0 {
		text = users[len(users)-1]
	}
	args, _ := json.Marshal(instanceOf(params, "", text))
	reply.ToolCalls = []ToolCall{{ID: fmt.Sprintf("call_%d", next+1), Name: name, Arguments: string(args)}}
	return reply
}

// writeStream answers a streaming Chat Completions request: the text in two deltas, each tool call in
// one delta, the finish reason with any token probabilities, the usage when stream_options asks for it,
// then [DONE]; every chunk is flushed on its own.
// Chat Completions names used more than once.
const (
	typeFunction    = "function"
	finishToolCalls = "tool_calls"
	fieldIndex      = "index"
)

func writeStream(w http.ResponseWriter, reply Reply, model string, n int, withUsage bool) {
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(choices []map[string]any, extra map[string]any) {
		chunk := map[string]any{"id": fmt.Sprintf("chatcmpl-fake-%d", n), "object": "chat.completion.chunk", "model": model,
			"choices": choices}
		maps.Copy(chunk, extra)
		b, _ := json.Marshal(chunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	delta := func(d map[string]any) []map[string]any { return []map[string]any{{fieldIndex: 0, "delta": d}} }
	half := len(reply.Text) / 2
	for _, part := range []string{reply.Text[:half], reply.Text[half:]} {
		if part != "" {
			send(delta(map[string]any{"content": part}), nil)
		}
	}
	for i, c := range reply.ToolCalls {
		send(delta(map[string]any{finishToolCalls: []map[string]any{{fieldIndex: i, "id": c.ID, "type": typeFunction,
			"function": map[string]string{"name": c.Name, "arguments": c.Arguments}}}}), nil)
	}
	finish := map[string]any{fieldIndex: 0, "delta": map[string]any{}, "finish_reason": "stop"}
	if len(reply.ToolCalls) > 0 {
		finish["finish_reason"] = finishToolCalls
	}
	if len(reply.Logprobs) > 0 {
		finish["logprobs"] = chatLogprobs{Content: reply.Logprobs}
	}
	send([]map[string]any{finish}, nil)
	if withUsage {
		send([]map[string]any{}, map[string]any{"usage": chatUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15}})
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

// withEcho appends the request's user messages to a final answer, with EchoUserMessages.
func withEcho(reply Reply, body map[string]any) Reply {
	if reply.EchoUserMessages && len(reply.ToolCalls) == 0 {
		reply.Text += " " + strings.Join(userMessages(body), " | ")
	}
	return reply
}

// userMessages returns the text of a request's user messages, in order.
func userMessages(body map[string]any) []string {
	var out []string
	messages, _ := body["messages"].([]any)
	for _, m := range messages {
		msg, _ := m.(map[string]any)
		if msg["role"] != "user" {
			continue
		}
		if text, ok := msg["content"].(string); ok {
			out = append(out, text)
		}
		blocks, _ := msg["content"].([]any)
		for _, b := range blocks {
			if block, _ := b.(map[string]any); block["type"] == "text" {
				text, _ := block["text"].(string)
				out = append(out, text)
			}
		}
	}
	return out
}
