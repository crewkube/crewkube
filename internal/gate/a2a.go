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
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"

	"github.com/crewkube/crewkube/internal/protocol"
)

// a2aPollInterval is the longest wait between two questions about a task that has not ended; the
// first comes after 100 ms, each next one twice as late.
// shortcut: polls instead of subscribing to the task's stream; subscribe when long tasks are common.
var a2aPollInterval = time.Second

// maxAgentCard bounds the agent card the gate reads.
const maxAgentCard = 1 << 20

// a2aAgent is one A2A agent the agent has tools on, with the skills its card last listed.
type a2aAgent struct {
	provider, url, cardURL, tokenFile, header string

	mu     sync.Mutex
	skills map[string]a2a.AgentSkill // nil until the first discovery succeeded
	digest string                    // of the granted skills, recorded with every run
}

func (g *Gate) a2aAgents() map[string]*a2aAgent {
	agents := map[string]*a2aAgent{}
	for _, t := range g.cfg.Tools {
		if t.A2A == nil {
			continue
		}
		if _, ok := agents[t.A2A.Provider]; !ok {
			agents[t.A2A.Provider] = &a2aAgent{provider: t.A2A.Provider, url: t.URL, cardURL: t.A2A.CardURL,
				tokenFile: t.TokenFile, header: t.A2A.CredentialHeader}
		}
	}
	return agents
}

// credentialHeaders are the headers that carry the agent's token or the ToolProvider's credential.
func (s *a2aAgent) credentialHeaders(headers http.Header) (http.Header, error) {
	h, err := tokenHeaders(headers, s.tokenFile, s.header)
	if err != nil {
		return nil, fmt.Errorf("no token for the agent: %w", err)
	}
	return h, nil
}

// tokenHeaders adds the token or credential in tokenFile to a copy of headers: unchanged in header when
// one is named, else in Authorization as a bearer token. Without a tokenFile (a ToolProvider with
// agentToken.omit) it adds nothing.
func tokenHeaders(headers http.Header, tokenFile, header string) (http.Header, error) {
	h := headers.Clone()
	if h == nil {
		h = http.Header{}
	}
	if tokenFile == "" {
		return h, nil
	}
	secret, err := os.ReadFile(tokenFile)
	if err != nil {
		return nil, err
	}
	if header != "" {
		h.Set(header, strings.TrimSpace(string(secret)))
	} else {
		h.Set(authorization, "Bearer "+strings.TrimSpace(string(secret)))
	}
	return h, nil
}

// discoverA2A reads an agent's card and reports a missing granted skill or an unreachable agent for Degraded.
func (g *Gate) discoverA2A(ctx context.Context, s *a2aAgent) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	card, err := s.card(ctx)
	dependency := "toolprovider/" + s.provider
	if err != nil {
		g.cfg.Dependencies.Observe(dependency, "the agent card could not be read: "+err.Error())
		return err
	}
	listed := map[string]a2a.AgentSkill{}
	for _, sk := range card.Skills {
		listed[sk.ID] = sk
	}
	var missing []string
	granted := map[string]a2a.AgentSkill{}
	for _, t := range g.tools {
		if t.A2A == nil || t.A2A.Provider != s.provider {
			continue
		}
		if sk, ok := listed[t.A2A.Skill]; ok {
			granted[t.A2A.Skill] = sk
		} else {
			missing = append(missing, t.A2A.Skill)
		}
	}
	defs, _ := json.Marshal(granted) // map keys are sorted, so the digest is stable
	sum := sha256.Sum256(defs)
	s.mu.Lock()
	s.skills, s.digest = granted, "sha256:"+hex.EncodeToString(sum[:])
	s.mu.Unlock()
	detail := ""
	if len(missing) > 0 {
		slices.Sort(missing)
		detail = "the agent card lists no skill " + strings.Join(missing, ", ")
	}
	g.cfg.Dependencies.Observe(dependency, detail)
	return nil
}

func (s *a2aAgent) card(ctx context.Context) (*a2a.AgentCard, error) {
	h, err := s.credentialHeaders(nil)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cardURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header = h
	req.Header.Set("Accept", "application/json")
	resp, err := toolTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the agent card answered %s", resp.Status)
	}
	var card a2a.AgentCard
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxAgentCard)).Decode(&card); err != nil {
		return nil, fmt.Errorf("the agent card is not valid JSON: %w", err)
	}
	return &card, nil
}

// callA2A sends a tool call to an A2A agent as a data part and follows the task until it ends. It
// answers like callMCP: a problem ends the run, a failed task goes back to the model. When ctx ends
// first (the run's deadline), the task is cancelled.
func (g *Gate) callA2A(ctx context.Context, t *tool, current *run, n int64, args json.RawMessage) (json.RawMessage, string, string, error) {
	s := g.a2a[t.A2A.Provider]
	s.mu.Lock()
	known := s.skills != nil
	s.mu.Unlock()
	if !known {
		if err := g.discoverA2A(ctx, s); err != nil {
			return nil, "", "", err
		}
	}
	s.mu.Lock()
	_, granted := s.skills[t.A2A.Skill]
	current.recordTools(s.provider, s.digest)
	s.mu.Unlock()
	if !granted {
		return nil, protocol.ToolFailed, "the agent card lists no skill " + t.A2A.Skill, nil
	}
	var data any
	if err := json.Unmarshal(args, &data); err != nil {
		return nil, protocol.InvalidInput, "the arguments must be JSON", nil
	}
	headers := http.Header{}
	headers.Set(callChainHeader, current.chain)
	current.setUser(headers)
	headers.Set("Idempotency-Key", fmt.Sprintf("%s-%d", current.id, n))
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(headers))
	h, err := s.credentialHeaders(headers)
	if err != nil {
		return nil, "", "", err
	}
	// The ToolProvider's url is the endpoint; the card's interfaces are never followed (they may name
	// addresses the agent Pod must not reach).
	client, err := a2aclient.NewFromEndpoints(ctx, []*a2a.AgentInterface{a2a.NewAgentInterface(s.url, a2a.TransportProtocolJSONRPC)},
		a2aclient.WithJSONRPCTransport(&http.Client{Transport: headerTransport{h}}))
	if err != nil {
		return nil, "", "", err
	}
	defer func() { _ = client.Destroy() }()

	// Returning at once gives the gate the task's ID, so it can cancel the task at the run's deadline.
	res, err := client.SendMessage(ctx, &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(data)),
		Config: &a2a.SendMessageConfig{ReturnImmediately: true}})
	if code, detail, answered := a2aAnswered(err); answered {
		return nil, code, detail, nil
	}
	if err != nil {
		return nil, "", "", err
	}
	var task *a2a.Task
	switch r := res.(type) {
	case *a2a.Message:
		return a2aOutput(r.Parts)
	case *a2a.Task:
		task = r
	default:
		return nil, protocol.ToolFailed, "the agent answered neither a message nor a task", nil
	}
	wait := min(100*time.Millisecond, a2aPollInterval)
	for !task.Status.State.Terminal() {
		if st := task.Status.State; st == a2a.TaskStateInputRequired || st == a2a.TaskStateAuthRequired {
			cancelTask(ctx, client, task.ID)
			return nil, protocol.ToolFailed, "the agent asks for more input (" + string(st) + "), which a tool call cannot give", nil
		}
		select {
		case <-ctx.Done():
			cancelTask(ctx, client, task.ID)
			return nil, "", "", ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, a2aPollInterval)
		next, err := client.GetTask(ctx, &a2a.GetTaskRequest{ID: task.ID})
		if ctx.Err() != nil {
			cancelTask(ctx, client, task.ID)
			return nil, "", "", ctx.Err()
		}
		if code, detail, answered := a2aAnswered(err); answered {
			return nil, code, detail, nil
		}
		if err != nil {
			return nil, "", "", err
		}
		task = next
	}
	if task.Status.State != a2a.TaskStateCompleted {
		detail := "the agent's task ended " + string(task.Status.State)
		if m := task.Status.Message; m != nil {
			if text := partsText(m.Parts); text != "" {
				detail += ": " + text
			}
		}
		return nil, protocol.ToolFailed, detail, nil
	}
	var parts []*a2a.Part
	for _, art := range task.Artifacts {
		parts = append(parts, art.Parts...)
	}
	if task.Status.Message != nil {
		parts = append(parts, task.Status.Message.Parts...)
	}
	return a2aOutput(parts)
}

// a2aAnswered maps an error the agent sent back; a transport error is not answered.
func a2aAnswered(err error) (code, detail string, answered bool) {
	var e *a2a.Error
	if !errors.As(err, &e) || e.ServiceParams == nil {
		return "", "", false
	}
	if errors.Is(err, a2a.ErrInvalidParams) {
		return protocol.InvalidInput, "the agent refused the arguments: " + e.Message, true
	}
	return protocol.ToolFailed, "the agent answered with an error: " + e.Message, true
}

// cancelTask asks the agent to stop a task, also after the run's context ended.
func cancelTask(ctx context.Context, client *a2aclient.Client, id a2a.TaskID) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, _ = client.CancelTask(ctx, &a2a.CancelTaskRequest{ID: id})
}

// a2aOutput is the first data part, else the text parts as {"text": …}.
func a2aOutput(parts []*a2a.Part) (json.RawMessage, string, string, error) {
	for _, p := range parts {
		if d := p.Data(); d != nil {
			out, err := json.Marshal(d)
			return out, "", "", err
		}
	}
	out, err := json.Marshal(struct {
		Text string `json:"text"`
	}{partsText(parts)})
	return out, "", "", err
}

func partsText(parts []*a2a.Part) string {
	text := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := p.Text(); s != "" {
			text = append(text, s)
		}
	}
	return strings.Join(text, "\n")
}
