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

package fakemodel

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const (
	chatPath     = "/v1/chat/completions"
	messagesPath = "/v1/messages"
)

func post(t *testing.T, srv *httptest.Server, path, body string) (int, http.Header, map[string]any) {
	t.Helper()
	resp, err := http.Post(srv.URL+path, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode response of %s: %v", path, err)
	}
	return resp.StatusCode, resp.Header, out
}

// get walks a decoded JSON value by map keys and slice indexes.
func get(t *testing.T, v any, path ...any) any {
	t.Helper()
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("at %q: not an object: %v", k, v)
			}
			v = m[k]
		case int:
			s, ok := v.([]any)
			if !ok || k >= len(s) {
				t.Fatalf("at [%d]: not a long enough array: %v", k, v)
			}
			v = s[k]
		}
	}
	return v
}

func TestChatCompletions(t *testing.T) {
	tests := []struct {
		name   string
		reply  Reply
		check  func(t *testing.T, out map[string]any)
		finish string
	}{
		{
			name:   "text",
			reply:  Reply{Text: `{"severity":"high"}`},
			finish: "stop",
			check: func(t *testing.T, out map[string]any) {
				if got := get(t, out, "choices", 0, "message", "content"); got != `{"severity":"high"}` {
					t.Errorf("content = %v", got)
				}
				if got := get(t, out, "model"); got != "qwen3:4b" {
					t.Errorf("model = %v, want the requested model", got)
				}
				if got := get(t, out, "usage", "total_tokens"); got != float64(15) {
					t.Errorf("total_tokens = %v", got)
				}
			},
		},
		{
			name:   "tool call",
			reply:  Reply{ToolCalls: []ToolCall{{ID: "call_1", Name: "lookupOrder", Arguments: `{"id":"42"}`}}},
			finish: "tool_calls",
			check: func(t *testing.T, out map[string]any) {
				if got := get(t, out, "choices", 0, "message", "content"); got != nil {
					t.Errorf("content = %v, want null", got)
				}
				fn := get(t, out, "choices", 0, "message", "tool_calls", 0, "function")
				if get(t, fn, "name") != "lookupOrder" || get(t, fn, "arguments") != `{"id":"42"}` {
					t.Errorf("function = %v", fn)
				}
			},
		},
		{
			name:   "token probabilities",
			reply:  Reply{Text: "escalate", Logprobs: []TokenLogprob{{Token: "escalate", Logprob: -0.05}}},
			finish: "stop",
			check: func(t *testing.T, out map[string]any) {
				if got := get(t, out, "choices", 0, "logprobs", "content", 0, "logprob"); got != -0.05 {
					t.Errorf("logprob = %v", got)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(New(tt.reply))
			defer srv.Close()
			status, _, out := post(t, srv, chatPath, `{"model":"qwen3:4b","messages":[]}`)
			if status != http.StatusOK {
				t.Fatalf("status = %d", status)
			}
			if got := get(t, out, "choices", 0, "finish_reason"); got != tt.finish {
				t.Errorf("finish_reason = %v, want %s", got, tt.finish)
			}
			tt.check(t, out)
		})
	}
}

func TestChatCompletionsUnderPrefix(t *testing.T) {
	// Gemini serves the OpenAI-compatible API under /v1beta/openai/.
	srv := httptest.NewServer(New(Reply{Text: "ok"}))
	defer srv.Close()
	if status, _, _ := post(t, srv, "/v1beta/openai/chat/completions", `{}`); status != http.StatusOK {
		t.Errorf("status = %d", status)
	}
}

func TestEchoUserMessages(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "ok", EchoUserMessages: true}))
	defer srv.Close()
	_, _, out := post(t, srv, chatPath, `{"messages":[{"role":"system","content":"s"},{"role":"user","content":"one"},`+
		`{"role":"assistant","content":"a"},{"role":"user","content":[{"type":"text","text":"two"}]}]}`)
	if got := get(t, out, "choices", 0, "message", "content"); got != "ok one | two" {
		t.Errorf("answer %q", got)
	}
}

func TestMessages(t *testing.T) {
	srv := httptest.NewServer(New(
		Reply{Text: "hello"},
		Reply{ToolCalls: []ToolCall{{ID: "toolu_1", Name: "lookupOrder", Arguments: `{"id":"42"}`}}},
	))
	defer srv.Close()

	_, _, out := post(t, srv, messagesPath, `{"model":"claude-sonnet-5-5"}`)
	if get(t, out, "stop_reason") != "end_turn" || get(t, out, "content", 0, "text") != "hello" {
		t.Errorf("text reply = %v", out)
	}

	_, _, out = post(t, srv, messagesPath, `{"model":"claude-sonnet-5-5"}`)
	if get(t, out, "stop_reason") != "tool_use" {
		t.Errorf("stop_reason = %v", get(t, out, "stop_reason"))
	}
	block := get(t, out, "content", 0)
	if get(t, block, "type") != "tool_use" || get(t, block, "input", "id") != "42" {
		t.Errorf("tool_use block = %v", block)
	}
}

func TestErrorReply(t *testing.T) {
	for _, path := range []string{chatPath, messagesPath} {
		t.Run(path, func(t *testing.T) {
			srv := httptest.NewServer(New(Reply{Status: http.StatusTooManyRequests, RetryAfter: "2"}))
			defer srv.Close()
			status, header, out := post(t, srv, path, `{}`)
			if status != http.StatusTooManyRequests {
				t.Errorf("status = %d", status)
			}
			if header.Get("Retry-After") != "2" {
				t.Errorf("Retry-After = %q", header.Get("Retry-After"))
			}
			if get(t, out, "error", "message") == nil {
				t.Errorf("no error message: %v", out)
			}
		})
	}
}

func TestRepliesInOrderThenRepeatLast(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "first"}, Reply{Text: "second"}))
	defer srv.Close()
	for i, want := range []string{"first", "second", "second"} {
		_, _, out := post(t, srv, chatPath, `{}`)
		if got := get(t, out, "choices", 0, "message", "content"); got != want {
			t.Errorf("reply %d = %v, want %s", i, got, want)
		}
	}
}

func TestRecordsRequests(t *testing.T) {
	fake := New(Reply{Text: "ok"})
	srv := httptest.NewServer(fake)
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodPost, srv.URL+chatPath, strings.NewReader(`{"model":"m","temperature":0}`))
	req.Header.Set("Authorization", "Bearer run-token")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	got := fake.Requests()
	if len(got) != 1 {
		t.Fatalf("requests = %d, want 1", len(got))
	}
	if got[0].Path != chatPath || got[0].Header.Get("Authorization") != "Bearer run-token" || got[0].Body["model"] != "m" {
		t.Errorf("recorded request = %+v", got[0])
	}
}

func TestDelayStopsWhenClientGivesUp(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "late", Delay: 5 * time.Second}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+chatPath, strings.NewReader(`{}`))
	start := time.Now()
	_, err := http.DefaultClient.Do(req)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want deadline exceeded", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Errorf("waited %v; the delay should end with the client", time.Since(start))
	}
}

func TestRejectsOtherRequests(t *testing.T) {
	srv := httptest.NewServer(New())
	defer srv.Close()

	resp, err := http.Get(srv.URL + chatPath)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET status = %d, want 405", resp.StatusCode)
	}

	if status, _, _ := post(t, srv, chatPath, `not json`); status != http.StatusBadRequest {
		t.Errorf("invalid JSON status = %d, want 400", status)
	}

	resp, err = http.Post(srv.URL+"/v1/completions", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown path status = %d, want 404", resp.StatusCode)
	}
}

func TestFromSchema(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "plain", FromSchema: true}))
	defer srv.Close()

	schema := `{"type":"object","required":["decision","n","tags","ok","limit","kind","maybe"],"properties":{` +
		`"decision":{"enum":["escalate","ignore"]},"n":{"type":"integer"},"tags":{"type":"array"},"ok":{"type":"boolean"},` +
		`"limit":{"type":"number","minimum":2},"kind":{"const":"k"},"maybe":{"type":["null","string"]},` +
		`"nested":{"type":"object"}}}`
	_, _, out := post(t, srv, "/v1/chat/completions",
		`{"model":"m","messages":[],"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":`+schema+`}}}`)
	want := `{"decision":"escalate","kind":"k","limit":2,"maybe":null,"n":0,"ok":false,"tags":[]}`
	if got := get(t, out, "choices", 0, "message", "content"); got != want {
		t.Errorf("content = %v, want %s", got, want)
	}

	_, _, out = post(t, srv, "/v1/chat/completions", `{"model":"m","messages":[]}`)
	if got := get(t, out, "choices", 0, "message", "content"); got != "plain" {
		t.Errorf("without a schema: %v", got)
	}

	chosen := httptest.NewServer(New(Reply{FromSchema: true, Choose: "ignore"}))
	defer chosen.Close()
	_, _, out = post(t, chosen, "/v1/chat/completions",
		`{"model":"m","messages":[],"response_format":{"type":"json_schema","json_schema":{"name":"x","schema":`+schema+`}}}`)
	if got, _ := get(t, out, "choices", 0, "message", "content").(string); !strings.Contains(got, `"decision":"ignore"`) ||
		!strings.Contains(got, `"kind":"k"`) {
		t.Errorf("Choose picks the enum value: %v", got)
	}
}

func TestCallTools(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "Done.", CallTools: true}))
	defer srv.Close()
	tools := `"tools":[{"type":"function","function":{"name":"load_skill",` +
		`"parameters":{"type":"object","required":["name"],"properties":{"name":{"enum":["triage"]}}}}}]`

	_, _, out := post(t, srv, "/v1/chat/completions", `{"model":"m","messages":[{"role":"user","content":"x"}],`+tools+`}`)
	if got := get(t, out, "choices", 0, "message", "tool_calls", 0, "function", "arguments"); got != `{"name":"triage"}` {
		t.Errorf("arguments = %v", got)
	}
	_, _, out = post(t, srv, "/v1/chat/completions", `{"model":"m","messages":[{"role":"user","content":"x"},`+
		`{"role":"tool","tool_call_id":"call_1","content":"Rate the severity."}],`+tools+`}`)
	if got := get(t, out, "choices", 0, "message", "content"); got != "Done.\nRate the severity." {
		t.Errorf("content = %q", got)
	}
	_, _, out = post(t, srv, "/v1/chat/completions", `{"model":"m","messages":[]}`)
	if got := get(t, out, "choices", 0, "message", "content"); got != "Done." {
		t.Errorf("without tools: %v", got)
	}
}

func TestCallAllTools(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "Done.", CallTools: true, CallAllTools: true}))
	defer srv.Close()
	tools := `"tools":[{"type":"function","function":{"name":"a"}},{"type":"function","function":{"name":"b"}}]`
	_, _, out := post(t, srv, "/v1/chat/completions", `{"model":"m","messages":[{"role":"tool","content":"1"}],`+tools+`}`)
	if got := get(t, out, "choices", 0, "message", "tool_calls", 0, "function", "name"); got != "b" {
		t.Errorf("second call = %v", got)
	}
	_, _, out = post(t, srv, "/v1/chat/completions",
		`{"model":"m","messages":[{"role":"tool","content":"1"},{"role":"tool","content":"2"}],`+tools+`}`)
	if got := get(t, out, "choices", 0, "message", "content"); got != "Done.\n1\n2" {
		t.Errorf("content = %q", got)
	}
}

func TestArgsFromUser(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "Done.", CallTools: true, ArgsFromUser: true}))
	defer srv.Close()
	_, _, out := post(t, srv, "/v1/chat/completions", `{"model":"m","messages":[{"role":"user","content":"first"},`+
		`{"role":"user","content":"Prefers German"}],"tools":[{"type":"function","function":{"name":"save","parameters":`+
		`{"type":"object","required":["text","kind"],"properties":{"text":{"type":"string"},"kind":{"enum":["fact"]}}}}}]}`)
	got := get(t, out, "choices", 0, "message", "tool_calls", 0, "function", "arguments")
	if got != `{"kind":"fact","text":"Prefers German"}` {
		t.Errorf("arguments = %v", got)
	}
}

func TestDescribeTools(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "Done.", CallTools: true, DescribeTools: true}))
	defer srv.Close()
	_, _, out := post(t, srv, "/v1/chat/completions", `{"model":"m","messages":[{"role":"tool","content":"ok"}],`+
		`"tools":[{"type":"function","function":{"name":"lookup","description":"Look up."}}]}`)
	if got := get(t, out, "choices", 0, "message", "content"); got != "Done.\nok\ntool lookup: Look up." {
		t.Errorf("content = %q", got)
	}
}

func TestAPIKey(t *testing.T) {
	s := New(Reply{Text: "ok"})
	s.APIKey = "k1"
	srv := httptest.NewServer(s)
	defer srv.Close()
	for header, want := range map[string]int{"": 401, "Authorization: Bearer k1": 200, "Authorization: Bearer k2": 401,
		"X-Api-Key: k1": 200, "Api-Key: k1": 200} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/chat/completions",
			strings.NewReader(`{"model":"m","messages":[]}`))
		if name, value, ok := strings.Cut(header, ": "); ok {
			req.Header.Set(name, value)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%q: %d, want %d", header, resp.StatusCode, want)
		}
	}
}

func TestStream(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "Hello"},
		Reply{ToolCalls: []ToolCall{{ID: "call_1", Name: "lookupOrder", Arguments: `{"id":"42"}`}}}))
	defer srv.Close()
	stream := func(req string) (string, string) {
		resp, err := http.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader(req))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.Header.Get("Content-Type"), string(body)
	}
	kind, body := stream(`{"model":"m","stream":true,"messages":[]}`)
	if kind != "text/event-stream" || strings.Count(body, "data: ") != 4 || strings.Contains(body, "usage") ||
		!strings.Contains(body, `"delta":{"content":"He"}`) || !strings.Contains(body, `"finish_reason":"stop"`) ||
		!strings.HasSuffix(body, "data: [DONE]\n\n") {
		t.Errorf("text stream: %s", body)
	}
	_, body = stream(`{"model":"m","stream":true,"stream_options":{"include_usage":true},"messages":[]}`)
	call := `"tool_calls":[{"function":{"arguments":"{\"id\":\"42\"}","name":"lookupOrder"},"id":"call_1","index":0`
	if !strings.Contains(body, call) ||
		!strings.Contains(body, `"finish_reason":"tool_calls"`) || !strings.Contains(body, `"total_tokens":15`) {
		t.Errorf("tool call stream: %s", body)
	}
}

func TestCallToolsMessagesAPI(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "Done.", CallTools: true}))
	defer srv.Close()
	tools := `"tools":[{"name":"load_skill","input_schema":{"type":"object","required":["name"],` +
		`"properties":{"name":{"enum":["triage"]}}}}]`

	_, _, out := post(t, srv, messagesPath, `{"model":"m","messages":[{"role":"user","content":"x"}],`+tools+`}`)
	block := get(t, out, "content", 1)
	if get(t, block, "name") != "load_skill" || get(t, block, "input", "name") != "triage" {
		t.Errorf("tool_use block = %v", block)
	}
	_, _, out = post(t, srv, messagesPath, `{"model":"m","messages":[{"role":"user","content":"x"},`+
		`{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":"Rate it."}]}],`+tools+`}`)
	if got := get(t, out, "content", 0, "text"); got != "Done.\nRate it." {
		t.Errorf("text = %q", got)
	}
}

func TestRefuseResponseFormat(t *testing.T) {
	s := New(Reply{Text: "first"})
	s.RefuseResponseFormat = true
	srv := httptest.NewServer(s)
	defer srv.Close()
	status, _, out := post(t, srv, chatPath, `{"model":"m","messages":[],"response_format":{"type":"json_schema"}}`)
	if status != http.StatusBadRequest || len(s.Requests()) != 0 {
		t.Errorf("with response_format: %d %v, %d requests recorded", status, out, len(s.Requests()))
	}
	_, _, out = post(t, srv, chatPath, `{"model":"m","messages":[]}`)
	if get(t, out, "choices", 0, "message", "content") != "first" {
		t.Errorf("without response_format, the first reply is still there: %v", out)
	}
}

func TestTokenLogprob(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "abcdefghij", TokenLogprob: -0.5}))
	defer srv.Close()
	_, _, out := post(t, srv, chatPath, `{"model":"m","messages":[],"logprobs":true}`)
	tokens, _ := get(t, out, "choices", 0, "logprobs", "content").([]any)
	if len(tokens) != 3 || get(t, tokens[2], "token") != "ij" || get(t, tokens[0], "logprob") != -0.5 {
		t.Errorf("the text in tokens of four bytes: %v", tokens)
	}
	_, _, out = post(t, srv, chatPath, `{"model":"m","messages":[]}`)
	if get(t, out, "choices", 0).(map[string]any)["logprobs"] != nil {
		t.Error("no logprobs unless asked")
	}
}

func TestEmbeddings(t *testing.T) {
	s := New(Reply{Text: "unused"})
	srv := httptest.NewServer(s)
	defer srv.Close()
	vector := func(text string) []float64 {
		_, _, out := post(t, srv, "/v1/embeddings", `{"model":"e","input":"`+text+`","dimensions":8}`)
		raw := get(t, out, "data", 0, "embedding").([]any)
		v := make([]float64, 0, len(raw))
		for _, x := range raw {
			v = append(v, x.(float64))
		}
		return v
	}
	dot := func(a, b []float64) (d float64) {
		for i := range a {
			d += a[i] * b[i]
		}
		return d
	}
	german, query, tea := vector("Prefers German"), vector("german"), vector("tea")
	if len(german) != 8 || dot(german, query) <= dot(tea, query) {
		t.Errorf("shared words are nearer: %v %v %v", german, query, tea)
	}
	if len(s.Requests()) != 3 || s.next != 0 {
		t.Errorf("embeddings are recorded and use up no reply: %d %d", len(s.Requests()), s.next)
	}
}

func TestMessagesStream(t *testing.T) {
	s := New(Reply{Text: "Hello"},
		Reply{ToolCalls: []ToolCall{{ID: "call_1", Name: "lookupOrder", Arguments: `{"id":"42"}`}}},
		Reply{FromSchema: true})
	srv := httptest.NewServer(s)
	defer srv.Close()
	stream := func(req string) string {
		resp, err := http.Post(srv.URL+messagesPath, "application/json", strings.NewReader(req))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.Header.Get("Content-Type") != "text/event-stream" {
			t.Errorf("content type %s", resp.Header.Get("Content-Type"))
		}
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	body := stream(`{"model":"m","stream":true,"messages":[]}`)
	for _, want := range []string{"event: message_start\ndata: ", `"input_tokens":10`, `"text":"He","type":"text_delta"`,
		`"text":"llo","type":"text_delta"`, "event: content_block_stop", `"stop_reason":"end_turn"`, `"output_tokens":5`,
		"event: message_stop"} {
		if !strings.Contains(body, want) {
			t.Errorf("text stream has no %q: %s", want, body)
		}
	}
	body = stream(`{"model":"m","stream":true,"messages":[]}`)
	if !strings.Contains(body, `"content_block":{"type":"tool_use","id":"call_1","name":"lookupOrder","input":{}}`) ||
		!strings.Contains(body, `"partial_json":"{\"id`) || !strings.Contains(body, `"stop_reason":"tool_use"`) {
		t.Errorf("tool stream: %s", body)
	}
	// An Anthropic output_config format asks for structured output like response_format.
	_, _, out := post(t, srv, messagesPath, `{"model":"m","messages":[],"output_config":{"format":{"type":"json_schema",`+
		`"schema":{"type":"object","properties":{"state":{"enum":["open"]}},"required":["state"]}}}}`)
	if text := get(t, out, "content", 0, "text"); text != `{"state":"open"}` {
		t.Errorf("structured answer %v", out)
	}
	s.RefuseResponseFormat = true
	status, _, _ := post(t, srv, messagesPath, `{"model":"m","messages":[],"output_config":{"format":{}}}`)
	if status != http.StatusBadRequest {
		t.Errorf("a refused output_config: %d", status)
	}
}
