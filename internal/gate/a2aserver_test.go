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
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/crewkube/crewkube/test/fakemodel"
)

// a2aCaller is an A2A client of the env's gate, as the caller with bearer.
func a2aCaller(t *testing.T, e *env, bearer string) *a2aclient.Client {
	t.Helper()
	h := http.Header{}
	if bearer != "" {
		h.Set("Authorization", "Bearer "+bearer)
	}
	c, err := a2aclient.NewFromEndpoints(t.Context(),
		[]*a2a.AgentInterface{a2a.NewAgentInterface(e.public.URL+"/a2a", a2a.TransportProtocolJSONRPC)},
		a2aclient.WithJSONRPCTransport(&http.Client{Transport: headerTransport{h}}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func a2aMessage(iface string, data map[string]any) *a2a.SendMessageRequest {
	m := a2a.NewMessage(a2a.MessageRoleUser, a2a.NewDataPart(data))
	if iface != "" {
		m.Metadata = map[string]any{A2AInterfaceKey: iface}
	}
	return &a2a.SendMessageRequest{Message: m}
}

func TestA2AAdapterCard(t *testing.T) {
	e := newEnv(t, options{})
	get := func(bearer string) (int, a2a.AgentCard) {
		req, _ := http.NewRequest(http.MethodGet, e.public.URL+"/.well-known/agent-card.json", nil)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var c a2a.AgentCard
		_ = json.NewDecoder(resp.Body).Decode(&c)
		return resp.StatusCode, c
	}
	if status, _ := get(""); status != http.StatusUnauthorized {
		t.Errorf("the card goes to authenticated callers only: %d", status)
	}
	status, c := get(token(t, e.key, nil))
	if status != http.StatusOK || len(c.Skills) != 2 || c.Skills[0].ID != "ask/v1" ||
		len(c.SupportedInterfaces) != 1 || !strings.HasSuffix(c.SupportedInterfaces[0].URL, ".svc/a2a") {
		t.Errorf("card: %d %+v", status, c)
	}
}

func TestA2AAdapterSync(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Text: "hello over A2A"})
	c := a2aCaller(t, e, token(t, e.key, nil))
	res, err := c.SendMessage(t.Context(), a2aMessage("ask/v1", map[string]any{"prompt": "hi"}))
	if err != nil {
		t.Fatal(err)
	}
	task, ok := res.(*a2a.Task)
	if !ok || task.Status.State != a2a.TaskStateCompleted || task.ID == "" || len(task.Artifacts) != 1 {
		t.Fatalf("answer: %#v", res)
	}
	if d := task.Artifacts[0].Parts[0].Data(); !strings.Contains(toJSON(t, d), "hello over A2A") {
		t.Errorf("output: %v", d)
	}
	if m := scrape(t, e.gate); !strings.Contains(m, `crewkube_gate_adapter_calls_total{adapter="a2a",status="200"} 1`) {
		t.Errorf("no adapter metric: %s", m)
	}

	// Two interfaces the caller may call: the message must name one.
	_, err = c.SendMessage(t.Context(), a2aMessage("", map[string]any{"prompt": "hi"}))
	if !errors.Is(err, a2a.ErrInvalidParams) || !strings.Contains(err.Error(), "ask/v1, classify/v1") {
		t.Errorf("no interface: %v", err)
	}
	// The same input check as over HTTP.
	_, err = c.SendMessage(t.Context(), a2aMessage("ask/v1", map[string]any{"wrong": 1}))
	if !errors.Is(err, a2a.ErrInvalidParams) || !strings.Contains(err.Error(), "InvalidInput") {
		t.Errorf("invalid input: %v", err)
	}
	// The same caller check as over HTTP.
	stranger := a2aCaller(t, e, token(t, e.key, func(c *jwt.Claims) { c.Subject = "system:serviceaccount:other:x" }))
	if _, err := stranger.SendMessage(t.Context(), a2aMessage("ask/v1", map[string]any{"prompt": "hi"})); !errors.Is(err, a2a.ErrUnauthorized) {
		t.Errorf("a caller the interface does not allow: %v", err)
	}
	if _, err := a2aCaller(t, e, "").SendMessage(t.Context(), a2aMessage("ask/v1", map[string]any{"prompt": "hi"})); err == nil {
		t.Error("a call without a token")
	}
}

func TestA2AAdapterAsync(t *testing.T) {
	store := newMemStore()
	e := newEnv(t, options{runs: store, pod: "pod-a"}, fakemodel.Reply{Text: "done"}, fakemodel.Reply{Text: "late", Delay: time.Minute})
	work(t, e.gate)
	c := a2aCaller(t, e, token(t, e.key, nil))
	async := func() a2a.TaskID {
		req := a2aMessage("ask/v1", map[string]any{"prompt": "x"})
		req.Config = &a2a.SendMessageConfig{ReturnImmediately: true}
		res, err := c.SendMessage(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		task, ok := res.(*a2a.Task)
		if !ok || task.Status.State != a2a.TaskStateSubmitted {
			t.Fatalf("accepted: %#v", res)
		}
		return task.ID
	}
	until := func(id a2a.TaskID, want a2a.TaskState) *a2a.Task {
		deadline := time.Now().Add(10 * time.Second)
		for {
			task, err := c.GetTask(t.Context(), &a2a.GetTaskRequest{ID: id})
			if err == nil && task.Status.State == want {
				return task
			}
			if time.Now().After(deadline) {
				t.Fatalf("task %s: %+v %v, want %s", id, task, err, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	done := async()
	if task := until(done, a2a.TaskStateCompleted); !strings.Contains(toJSON(t, task.Artifacts[0].Parts[0].Data()), "done") {
		t.Errorf("output: %+v", task)
	}
	if _, err := c.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: done}); !errors.Is(err, a2a.ErrTaskNotCancelable) {
		t.Errorf("cancel an ended task: %v", err)
	}

	// The task ID is the run ID: cancelling the task cancels the run.
	running := async()
	until(running, a2a.TaskStateWorking)
	if _, err := c.CancelTask(t.Context(), &a2a.CancelTaskRequest{ID: running}); err != nil {
		t.Fatal(err)
	}
	until(running, a2a.TaskStateCanceled)
	if _, v := getRunView(t, e, token(t, e.key, nil), string(running)); v.Status != "Cancelled" {
		t.Errorf("run: %+v", v)
	}
	if _, err := c.GetTask(t.Context(), &a2a.GetTaskRequest{ID: "missing"}); !errors.Is(err, a2a.ErrTaskNotFound) {
		t.Errorf("missing task: %v", err)
	}
}

func toJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The context ID is the session ID: a message without one starts a session, one with it continues it.
func TestA2AAdapterSession(t *testing.T) {
	e, _, _ := sessionEnv(t, SessionConfig{TTLSeconds: 3600, MaxTurns: 50, Owner: "caller"}, "",
		fakemodel.Reply{Text: "one"}, fakemodel.Reply{Text: "two"})
	c := a2aCaller(t, e, token(t, e.key, nil))
	turn := func(contextID string) (*a2a.Task, error) {
		req := a2aMessage("ask/v1", map[string]any{"prompt": "x"})
		req.Message.ContextID = contextID
		res, err := c.SendMessage(t.Context(), req)
		task, _ := res.(*a2a.Task)
		return task, err
	}
	first, err := turn("")
	if err != nil || first.ContextID == "" || first.ContextID == string(first.ID) {
		t.Fatalf("first turn: %+v %v", first, err)
	}
	second, err := turn(first.ContextID)
	if err != nil || second.ContextID != first.ContextID || !strings.Contains(toJSON(t, second.Artifacts[0].Parts[0].Data()), "two") {
		t.Fatalf("second turn: %+v %v", second, err)
	}
	if _, err := turn("no-such-session"); !errors.Is(err, a2a.ErrInvalidParams) || !strings.Contains(err.Error(), "SessionNotFound") {
		t.Errorf("unknown context: %v", err)
	}
}
