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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResponses(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "Done.", CallTools: true, OnlyTools: "lookup"}))
	defer srv.Close()
	tools := `"tools":[{"type":"function","name":"shell","parameters":{"type":"object"}},` +
		`{"type":"custom","name":"apply_patch"},` +
		`{"type":"function","name":"crewkube__lookupOrder",` +
		`"parameters":{"type":"object","required":["id"],"properties":{"id":{"type":"string"}}}}]`

	_, _, out := post(t, srv, "/v1/responses", `{"model":"m","input":[{"type":"message","role":"user",`+
		`"content":[{"type":"input_text","text":"find it"}]}],`+tools+`}`)
	if get(t, out, "output", 0, "type") != "function_call" ||
		get(t, out, "output", 0, "name") != "crewkube__lookupOrder" ||
		get(t, out, "output", 0, "arguments") != `{"id":"fake"}` || get(t, out, "usage", "input_tokens") != float64(10) {
		t.Errorf("tool call: %v", out)
	}
	_, _, out = post(t, srv, "/v1/responses", `{"model":"m","input":[{"role":"user","content":"find it"},`+
		`{"type":"function_call","call_id":"call_1","name":"crewkube__lookupOrder","arguments":"{}"},`+
		`{"type":"function_call_output","call_id":"call_1","output":"shipped"}],`+tools+`}`)
	if get(t, out, "output", 0, "content", 0, "text") != "Done.\nshipped" {
		t.Errorf("after the tool result: %v", out)
	}

	schema := New(Reply{FromSchema: true})
	srv2 := httptest.NewServer(schema)
	defer srv2.Close()
	_, _, out = post(t, srv2, "/v1/responses", `{"model":"m","input":"x",`+
		`"text":{"format":{"type":"json_schema","name":"o",`+
		`"schema":{"type":"object","required":["text"],"properties":{"text":{"type":"string"}}}}}}`)
	if get(t, out, "output", 0, "content", 0, "text") != `{"text":"fake"}` {
		t.Errorf("structured output: %v", out)
	}

	// A scripted call by the tool's plain name goes to the tool a runner groups in a namespace.
	scripted := httptest.NewServer(New(Reply{ToolCalls: []ToolCall{{ID: "c1", Name: "lookupOrder", Arguments: "{}"}}}))
	defer scripted.Close()
	_, _, out = post(t, scripted, "/v1/responses", `{"model":"m","input":"x","tools":[{"type":"namespace",`+
		`"name":"mcp__crewkube","tools":[{"type":"function","name":"lookupOrder","parameters":{"type":"object"}}]}]}`)
	if get(t, out, "output", 0, "namespace") != "mcp__crewkube" || get(t, out, "output", 0, "name") != "lookupOrder" {
		t.Errorf("namespaced tool call: %v", out)
	}
}

func TestResponsesStream(t *testing.T) {
	srv := httptest.NewServer(New(Reply{Text: "Hello"}))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/v1/responses", "application/json",
		strings.NewReader(`{"model":"m","input":"x","stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	body := string(b)
	for _, want := range []string{"event: response.created\n", `"delta":"He"`, "event: response.output_item.done\n",
		"event: response.completed\n", `"output_tokens":5`} {
		if !strings.Contains(body, want) {
			t.Errorf("stream lacks %q:\n%s", want, body)
		}
	}
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Errorf("content type %q", resp.Header.Get("Content-Type"))
	}
}
