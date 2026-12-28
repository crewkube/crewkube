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

package gate

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/crewkube/crewkube/internal/protocol"
)

const (
	eventStreamType = "text/event-stream"
	eventError      = "error" // the last event of a failed stream
)

// wantsStream reports whether the caller asks for a stream (0001 §6.8).
func wantsStream(r *http.Request) bool {
	for accept := range strings.SplitSeq(r.Header.Get("Accept"), ",") {
		if t, _, err := mime.ParseMediaType(strings.TrimSpace(accept)); err == nil && t == eventStreamType {
			return true
		}
	}
	return false
}

// openStream starts a caller's stream, if the caller asks for one, and lets the run's text deltas
// into it when the interface allows them.
func (g *Gate) openStream(w http.ResponseWriter, r *http.Request, iface protocol.Interface, sc schemas, current *run) *callerStream {
	if !wantsStream(r) {
		return nil
	}
	stream := &callerStream{w: w}
	if g.streamsDeltas(iface, sc) {
		current.onDelta = stream.delta
	}
	return stream
}

// streamsDeltas reports whether a stream of the interface may carry text deltas: not for a decision,
// whose answer the gate may still change, and not when an output guardrail may block or redact,
// since text already streamed cannot be taken back (0001 §7.4).
func (g *Gate) streamsDeltas(iface protocol.Interface, sc schemas) bool {
	if sc.decision != nil {
		return false
	}
	for _, rule := range g.guardsOf(iface, sc).output {
		if rule.action != "flag" {
			return false
		}
	}
	return true
}

// callerStream writes a stream to the caller: delta events, then one output or error event. The
// response starts with the first event, so a call that fails before it gets a plain problem.
type callerStream struct {
	w       http.ResponseWriter
	started bool
}

// open sends the stream's headers, once.
func (s *callerStream) open() {
	if s.started {
		return
	}
	s.started = true
	s.w.Header().Set("Content-Type", eventStreamType)
	s.w.Header().Set("Cache-Control", "no-store")
	s.w.WriteHeader(http.StatusOK)
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *callerStream) event(name, id string, data []byte) {
	s.open()
	var b bytes.Buffer
	b.WriteString("event: " + name + "\n")
	if id != "" {
		b.WriteString("id: " + id + "\n")
	}
	b.WriteString("data: ")
	b.Write(data)
	b.WriteString("\n\n")
	_, _ = s.w.Write(b.Bytes())
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *callerStream) delta(text string) {
	b, _ := json.Marshal(map[string]string{"text": text})
	s.event("delta", "", b)
}

func (s *callerStream) fail(status int, code, detail string) {
	b, _ := json.Marshal(protocol.Problem{Title: http.StatusText(status), Status: status, Code: code, Detail: detail})
	s.event(eventError, "", b)
}

// executeStream calls the runner's stream route (0002 §3.5), passing its deltas on, and answers like
// execute: the result event as a 200 answer, the error event as the problem's status and body.
func (g *Gate) executeStream(ctx context.Context, body []byte, onDelta func(string)) (*http.Response, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.cfg.RunnerURL+"/v1/execute/stream", bytes.NewReader(body))
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", eventStreamType)
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if t, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); resp.StatusCode != http.StatusOK || t != eventStreamType {
		out, err := io.ReadAll(resp.Body) // a plain answer: a problem before the first event
		return resp, out, err
	}
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(make([]byte, 64<<10), int(g.cfg.MaxBody)+64<<10)
	var name string
	var data bytes.Buffer
	for lines.Scan() {
		line := lines.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		case line == "":
			switch name {
			case "delta":
				var d struct {
					Text string `json:"text"`
				}
				if json.Unmarshal(data.Bytes(), &d) == nil && d.Text != "" {
					onDelta(d.Text)
				}
			case "result":
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}}, data.Bytes(), nil
			case eventError:
				var p protocol.Problem
				_ = json.Unmarshal(data.Bytes(), &p)
				return &http.Response{StatusCode: p.Status, Header: http.Header{}}, data.Bytes(), nil
			}
			name = ""
			data.Reset()
		}
	}
	if err := lines.Err(); err != nil {
		return nil, nil, err
	}
	return nil, nil, errors.New("the runner's stream ended without a result")
}

// streamUsage charges a streamed model answer's tokens to the budget once the answer has passed: the
// usage of its events in either protocol (OpenAI's last chunk, Anthropic's message_start and
// message_delta), read as the events go through unchanged.
type streamUsage struct {
	io.ReadCloser
	current  *run
	gate     *Gate
	reported string // a model gateway's cost header
	pending  []byte
	usage    usage
	model    string
	once     sync.Once
}

func (s *streamUsage) Read(p []byte) (int, error) {
	n, err := s.ReadCloser.Read(p)
	s.pending = append(s.pending, p[:n]...)
	for {
		i := bytes.IndexByte(s.pending, '\n')
		if i < 0 {
			break
		}
		s.line(s.pending[:i])
		s.pending = s.pending[i+1:]
	}
	if err != nil {
		s.finish()
	}
	return n, err
}

func (s *streamUsage) Close() error {
	s.finish()
	return s.ReadCloser.Close()
}

func (s *streamUsage) line(line []byte) {
	data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:"))
	if !ok || !bytes.Contains(data, []byte(`"usage"`)) && !bytes.Contains(data, []byte(`"model"`)) {
		return
	}
	var event struct {
		Model   string `json:"model"`
		Usage   *usage `json:"usage"`
		Message *struct {
			Model string `json:"model"`
			Usage *usage `json:"usage"`
		} `json:"message"`
		// Responses API events carry the response, with its usage on response.completed.
		Response *struct {
			Model string `json:"model"`
			Usage *usage `json:"usage"`
		} `json:"response"`
	}
	if json.Unmarshal(bytes.TrimSpace(data), &event) != nil {
		return
	}
	u := event.Usage
	if event.Message != nil {
		event.Model, u = event.Message.Model, event.Message.Usage
	}
	if event.Response != nil {
		event.Model, u = event.Response.Model, event.Response.Usage
	}
	if event.Model != "" {
		s.model = event.Model
	}
	if u != nil {
		// Anthropic's output_tokens is a running total; take the largest of each.
		a := &s.usage
		a.TotalTokens, a.PromptTokens, a.CompletionTokens = max(a.TotalTokens, u.TotalTokens), max(a.PromptTokens, u.PromptTokens), max(a.CompletionTokens, u.CompletionTokens)
		a.InputTokens, a.OutputTokens = max(a.InputTokens, u.InputTokens), max(a.OutputTokens, u.OutputTokens)
	}
}

func (s *streamUsage) finish() {
	s.once.Do(func() {
		s.gate.chargeAnswer(s.current, s.usage, s.reported)
		s.current.setServedModel(s.model)
	})
}
