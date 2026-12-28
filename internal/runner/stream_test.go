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
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

func executeStream(t *testing.T, url, iface, input string) (int, string, string) {
	t.Helper()
	name, version, _ := strings.Cut(iface, "/")
	body := `{"runId":"r1","executionToken":"tok","interface":{"name":"` + name + `","version":"` + version + `"},"input":` + input + `}`
	resp, err := http.Post(url+"/v1/execute/stream", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
}

func TestExecuteStream(t *testing.T) {
	srv, model, _ := serve(t, fakemodel.Reply{Text: "Order 4711 is on its way."})
	status, kind, body := executeStream(t, srv.URL, "ask/v1", `{"prompt":"Where is 4711?"}`)
	want := "event: delta\ndata: {\"text\":\"Order 4711 i\"}\n\nevent: delta\ndata: {\"text\":\"s on its way.\"}\n\n" +
		"event: result\ndata: {\"output\":{\"text\":\"Order 4711 is on its way.\"}}\n\n"
	if status != http.StatusOK || kind != "text/event-stream" || body != want {
		t.Fatalf("got %d %s %q", status, kind, body)
	}
	req := model.Requests()[0].Body
	if req["stream"] != true || req["stream_options"] == nil {
		t.Errorf("the model call does not stream: %v", req)
	}
}

func TestExecuteStreamFailures(t *testing.T) {
	// Before the first event, a failure is a plain problem.
	srv, _, _ := serve(t, fakemodel.Reply{Status: http.StatusServiceUnavailable})
	if status, kind, body := executeStream(t, srv.URL, "ask/v1", `{"prompt":"hi"}`); status != http.StatusServiceUnavailable ||
		kind != "application/problem+json" || !strings.Contains(body, "ModelUnavailable") {
		t.Errorf("model down: %d %s %s", status, kind, body)
	}
	// After deltas, it is the stream's last event.
	srv, _, _ = serve(t, fakemodel.Reply{Text: "not json"})
	status, _, body := executeStream(t, srv.URL, "lookup/v2", `{"id":"4711"}`)
	if status != http.StatusOK || !strings.Contains(body, "event: delta") ||
		!strings.HasSuffix(body, "\n\n") || !strings.Contains(body, "event: error\ndata: {\"title\":\"Bad Gateway\",\"status\":502") ||
		!strings.Contains(body, `"code":"InvalidOutput"`) || strings.Contains(body, "event: result") {
		t.Errorf("invalid output: %d %s", status, body)
	}
}

func TestReadChatStream(t *testing.T) {
	stream := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"Let me "}}]}`,
		`data: {"choices":[{"delta":{"content":"look."},"logprobs":{"content":[{"token":"look","logprob":-0.1}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"lookup","arguments":"{\"id\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"42\"}"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_2","function":{"name":"other","arguments":"{}"}}]}}]}`,
		`: a comment`,
		`data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		`data: [DONE]`,
	}, "\n\n")
	var deltas []string
	answer, err := readChatStream(strings.NewReader(stream), func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatal(err)
	}
	reply, u, ok := answer.reply()
	if !ok || reply.Content != "Let me look." || len(deltas) != 2 || u.total != 15 || len(answer.Choices[0].Logprobs.Content) != 1 {
		t.Fatalf("reply %+v usage %+v deltas %v", reply, u, deltas)
	}
	if c := reply.ToolCalls; len(c) != 2 || c[0].ID != "call_1" || c[0].Function.Arguments != `{"id":"42"}` || c[1].Function.Name != "other" {
		t.Errorf("tool calls %+v", c)
	}
	if _, err := readChatStream(strings.NewReader("data: {broken"), func(string) {}); err == nil {
		t.Error("a broken chunk must fail")
	}
}

// TestExecuteStreamAnthropic streams over the Messages API: text deltas pass on, a tool call's input
// arrives in pieces, and a refused output_config falls back to the system prompt.
func TestExecuteStreamAnthropic(t *testing.T) {
	model := fakemodel.New(fakemodel.Reply{Text: "Order 4711 is on its way."},
		fakemodel.Reply{Text: "Severity: critical.", CallTools: true})
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	cfg := config(modelSrv.URL)
	cfg.Model.Protocol = protocol.AnthropicMessages
	withSkill(t, cfg)
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(n.Handler())
	t.Cleanup(srv.Close)
	if !slices.Contains(n.capabilities(), protocol.Streaming) {
		t.Error("streaming is not offered over the Messages API")
	}
	status, _, body := executeStream(t, srv.URL, "ask/v1", `{"prompt":"Where is 4711?"}`)
	want := "event: delta\ndata: {\"text\":\"Order 4711 i\"}\n\nevent: delta\ndata: {\"text\":\"s on its way.\"}\n\n" +
		"event: result\ndata: {\"output\":{\"text\":\"Order 4711 is on its way.\"}}\n\n"
	if status != http.StatusOK || body != want {
		t.Fatalf("got %d %q", status, body)
	}
	if model.Requests()[0].Body["stream"] != true {
		t.Error("the model call does not stream")
	}
	// The second answer calls load_skill: its input arrives in pieces and is joined.
	status, _, body = executeStream(t, srv.URL, "ask/v1", `{"prompt":"DB down"}`)
	if status != http.StatusOK || !strings.Contains(body, "Severity: critical.") {
		t.Fatalf("tool call: %d %s", status, body)
	}
	msgs, _ := json.Marshal(model.Requests()[2].Body["messages"])
	if !strings.Contains(string(msgs), `"input":{"name":"incident-triage"}`) {
		t.Errorf("streamed tool input: %s", msgs)
	}
}

func TestReadAnthropicStream(t *testing.T) {
	stream := strings.Join([]string{
		`event: message_start`, `data: {"type":"message_start","message":{"usage":{"input_tokens":10}}}`, ``,
		`event: content_block_start`, `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, ``,
		`event: content_block_delta`, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Let me "}}`, ``,
		`event: ping`, `data: {"type":"ping"}`, ``,
		`event: content_block_delta`, `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"look."}}`, ``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"t1","name":"lookup","input":{}}}`, ``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"id\":"}}`, ``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"42\"}"}}`, ``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"t2","name":"other","input":{}}}`, ``,
		`event: message_delta`, `data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`, ``,
		`event: message_stop`, `data: {"type":"message_stop"}`,
	}, "\n")
	var deltas []string
	answer, err := readAnthropicStream(strings.NewReader(stream), func(s string) { deltas = append(deltas, s) })
	if err != nil {
		t.Fatal(err)
	}
	reply, u, ok := answer.reply()
	if !ok || reply.Content != "Let me look." || len(deltas) != 2 || u.total != 15 {
		t.Fatalf("reply %+v usage %+v deltas %v", reply, u, deltas)
	}
	if c := reply.ToolCalls; len(c) != 2 || c[0].ID != "t1" || c[0].Function.Arguments != `{"id":"42"}` ||
		c[1].Function.Arguments != "{}" {
		t.Errorf("tool calls %+v", c)
	}
	for _, bad := range []string{"data: {broken", `data: {"type":"error","error":{"type":"overloaded_error"}}`} {
		if _, err := readAnthropicStream(strings.NewReader(bad), func(string) {}); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}
