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
	"net/http"
	"strings"

	"github.com/crewkube/crewkube/internal/protocol"
)

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// chatChunk is one event of a streamed Chat Completions answer.
type chatChunk struct {
	Choices []struct {
		Delta struct {
			Content   *string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		Logprobs *chatLogprobs `json:"logprobs"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
}

// readChatStream assembles a streamed Chat Completions answer into the answer it stands for, passing
// each piece of text to onDelta as it arrives.
func readChatStream(body io.Reader, onDelta func(string)) (chatResponse, error) {
	var answer chatResponse
	answer.Choices = make([]chatChoice, 1)
	choice := &answer.Choices[0]
	var text strings.Builder
	sawText := false
	lines := bufio.NewScanner(body)
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data:")
		data = strings.TrimSpace(data)
		if !ok || data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk chatChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return answer, err
		}
		if u := chunk.Usage; u != nil {
			answer.Usage.PromptTokens, answer.Usage.CompletionTokens, answer.Usage.TotalTokens =
				u.PromptTokens, u.CompletionTokens, u.TotalTokens
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		c := chunk.Choices[0]
		if c.Delta.Content != nil && *c.Delta.Content != "" {
			sawText = true
			text.WriteString(*c.Delta.Content)
			onDelta(*c.Delta.Content)
		}
		for _, d := range c.Delta.ToolCalls {
			for len(choice.Message.ToolCalls) <= d.Index {
				choice.Message.ToolCalls = append(choice.Message.ToolCalls, toolCall{Type: "function"})
			}
			call := &choice.Message.ToolCalls[d.Index]
			call.ID += d.ID
			call.Function.Name += d.Function.Name
			call.Function.Arguments += d.Function.Arguments
		}
		if c.Logprobs != nil {
			if choice.Logprobs == nil {
				choice.Logprobs = c.Logprobs
			} else {
				choice.Logprobs.Content = append(choice.Logprobs.Content, c.Logprobs.Content...)
			}
		}
	}
	if sawText {
		s := text.String()
		choice.Message.Content = &s
	}
	return answer, lines.Err()
}

// eventStream writes the events of /v1/execute/stream (0002 §3.5).
type eventStream struct {
	w       http.ResponseWriter
	started bool
}

func (s *eventStream) event(name string, data any) {
	if !s.started {
		s.started = true
		s.w.Header().Set("Content-Type", "text/event-stream")
		s.w.Header().Set("Cache-Control", "no-store")
		s.w.WriteHeader(http.StatusOK)
	}
	b, _ := json.Marshal(data)
	_, _ = io.WriteString(s.w, "event: "+name+"\ndata: "+string(b)+"\n\n")
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

// fail ends the stream with an error event, or answers a plain problem before the first event.
func (s *eventStream) fail(f *failure) {
	if !s.started {
		if f.retryAfter != "" {
			s.w.Header().Set("Retry-After", f.retryAfter)
		}
		protocol.WriteProblem(s.w, f.status, f.code, f.detail)
		return
	}
	s.event("error", protocol.Problem{Title: http.StatusText(f.status), Status: f.status, Code: f.code, Detail: f.detail})
}
