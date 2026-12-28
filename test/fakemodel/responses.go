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
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
)

// The OpenAI Responses API (POST /responses), for OpenAI-native runners such as Codex. A request is
// read through chatView, so every Reply option works as with Chat Completions; answers are a response
// object, or with stream the events response.created, response.output_text.delta,
// response.output_item.done per output item, and response.completed with the usage.

// chatView is a Responses request in the Chat Completions shape: its input as messages (user and
// assistant text, function_call_output as tool messages), its function tools, those of a namespace
// named "<namespace>/<name>", and text.format as response_format.
func chatView(body map[string]any) map[string]any {
	var messages []any
	if text, ok := body["input"].(string); ok {
		messages = append(messages, map[string]any{"role": "user", "content": text})
	}
	items, _ := body["input"].([]any)
	for _, it := range items {
		item, _ := it.(map[string]any)
		switch item["type"] {
		case "function_call_output":
			messages = append(messages, map[string]any{"role": "tool", "content": itemText(item["output"])})
		case "message", nil:
			role, _ := item["role"].(string)
			messages = append(messages, map[string]any{"role": role, "content": itemText(item["content"])})
		}
	}
	var tools []any
	var add func(list []any, prefix string)
	add = func(list []any, prefix string) {
		for _, t := range list {
			tool, _ := t.(map[string]any)
			name, _ := tool["name"].(string)
			switch tool["type"] {
			case typeFunction:
				tools = append(tools, map[string]any{"type": typeFunction, "function": map[string]any{
					"name": prefix + name, "description": tool["description"], "parameters": tool["parameters"]}})
			case "namespace":
				inner, _ := tool["tools"].([]any)
				add(inner, name+"/")
			}
		}
	}
	list, _ := body["tools"].([]any)
	add(list, "")
	view := map[string]any{"model": body["model"], "messages": messages, "tools": tools}
	if text, _ := body["text"].(map[string]any); text != nil {
		if format, _ := text["format"].(map[string]any); format["type"] == "json_schema" {
			view["response_format"] = map[string]any{"type": "json_schema", "json_schema": format}
		}
	}
	return view
}

// itemText is the text of a message's content or a tool output: a string, or the text of its parts.
func itemText(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	var parts []string
	list, _ := content.([]any)
	for _, p := range list {
		part, _ := p.(map[string]any)
		if text, ok := part["text"].(string); ok {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n")
}

// responseItems are a reply's output items: a message with its text, or each function call of a
// reply that calls tools.
func responseItems(r Reply, n int) []map[string]any {
	var items []map[string]any
	if r.Text != "" && len(r.ToolCalls) == 0 {
		items = append(items, map[string]any{"type": "message", "id": fmt.Sprintf("msg_fake_%d", n), "role": "assistant",
			"status": "completed", "content": []map[string]any{{"type": "output_text", "text": r.Text, "annotations": []any{}}}})
	}
	for _, c := range r.ToolCalls {
		item := map[string]any{"type": "function_call", "id": "fc_" + c.ID, "call_id": c.ID,
			"name": c.Name, "arguments": c.Arguments, "status": "completed"}
		if ns, name, ok := strings.Cut(c.Name, "/"); ok {
			item["namespace"], item["name"] = ns, name
		}
		items = append(items, item)
	}
	return items
}

// offeredName maps a scripted tool call's name to the offered tool it names: the tool of that name,
// or else one that ends in "/<name>" or "__<name>", as a runner prefixes the tools of an MCP server.
func offeredName(view map[string]any, name string) string {
	tools, _ := view["tools"].([]any)
	var match string
	for _, t := range tools {
		fn, _ := t.(map[string]any)["function"].(map[string]any)
		offered, _ := fn["name"].(string)
		if offered == name {
			return name
		}
		if strings.HasSuffix(offered, "/"+name) || strings.HasSuffix(offered, "__"+name) {
			match = offered
		}
	}
	if match == "" {
		return name
	}
	return match
}

func responseObject(r Reply, model string, n int) map[string]any {
	return map[string]any{"id": fmt.Sprintf("resp_fake_%d", n), "object": "response", "status": "completed",
		"model": model, "output": responseItems(r, n),
		"usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}}
}

// writeResponsesStream answers a streaming Responses request; every event is flushed on its own.
func writeResponsesStream(w http.ResponseWriter, r Reply, model string, n int) {
	w.Header().Set("Content-Type", "text/event-stream")
	seq := 0
	send := func(kind string, event map[string]any) {
		event["type"], event["sequence_number"] = kind, seq
		seq++
		b, _ := json.Marshal(event)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, b)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
	created := responseObject(Reply{}, model, n)
	created["status"] = "in_progress"
	delete(created, "usage")
	send("response.created", map[string]any{"response": created})
	for i, item := range responseItems(r, n) {
		added := maps.Clone(item)
		if item["type"] == "message" {
			added["content"], added["status"] = []any{}, "in_progress"
		}
		send("response.output_item.added", map[string]any{"output_index": i, "item": added})
		if item["type"] == "message" { // only a reply without tool calls has one
			half := len(r.Text) / 2
			for _, part := range []string{r.Text[:half], r.Text[half:]} {
				if part != "" {
					send("response.output_text.delta", map[string]any{"item_id": item["id"], "output_index": i,
						"content_index": 0, "delta": part})
				}
			}
		}
		send("response.output_item.done", map[string]any{"output_index": i, "item": item})
	}
	send("response.completed", map[string]any{"response": responseObject(r, model, n)})
}
