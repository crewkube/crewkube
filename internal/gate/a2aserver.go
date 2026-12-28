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
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// A2AInterfaceKey is the message (or request) metadata key that names the interface an A2A message
// calls, as "<name>/<version>"; without it, a caller that may call one interface calls that one.
const A2AInterfaceKey = "crewkube.com/interface"

// a2aServer is the gate's A2A adapter (0001 §4.2): A2A 1.0 over JSON-RPC at /a2a, on the same caller
// checks as HTTP. Every method is answered by the gate's own HTTP API, in process: a message is a
// call (async when the client asks to return immediately), a task is a run (task ID = run ID), the
// context ID is the session ID, and cancelling a task cancels the run.
type a2aServer struct {
	g    *Gate
	self http.Handler // the gate's public mux
}

type a2aHeadersKey struct{}

// a2aJSON is the agent card's input and output mode: interfaces take and answer JSON.
const a2aJSON = "application/json"

// a2aEnvelope is the room the JSON-RPC request and the A2A message take beyond the input.
const a2aEnvelope = 16 << 10

// handler serves JSON-RPC, passing the request's headers (the caller's token, user, call chain) on.
func (s *a2aServer) handler() http.Handler {
	rpc := a2asrv.NewJSONRPCHandler(s)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, refused := s.g.authenticate(r); refused != "" {
			protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
			return
		}
		// The message carries the input, so the input's bound holds for the whole JSON-RPC request; the
		// call inside checks the input itself again.
		r.Body = http.MaxBytesReader(w, r.Body, s.g.cfg.MaxBody+a2aEnvelope)
		rpc.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), a2aHeadersKey{}, r.Header.Clone())))
	})
}

// card serves the agent card to authenticated callers only: one skill per interface version it may call.
func (s *a2aServer) card(w http.ResponseWriter, r *http.Request) {
	subject, refused := s.g.authenticate(r)
	if refused != "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
		return
	}
	agent := s.g.cfg.Agent.Agent
	card := &a2a.AgentCard{Name: agent.Name, Description: "CrewKube Agent " + agent.Namespace + "/" + agent.Name, Version: configVersion(s.g.cfg.Agent),
		SupportedInterfaces: []*a2a.AgentInterface{a2a.NewAgentInterface(
			"http://"+agent.Name+"."+agent.Namespace+".svc/a2a", a2a.TransportProtocolJSONRPC)},
		DefaultInputModes: []string{a2aJSON}, DefaultOutputModes: []string{a2aJSON},
		Skills: []a2a.AgentSkill{}}
	if names := s.g.callerIssuers(); len(names) > 0 && s.g.cfg.UserIssuers != nil {
		// Callers outside the cluster come with a token of these issuers (0001 §7.3, V7).
		card.SecuritySchemes = a2a.NamedSecuritySchemes{}
		for _, u := range s.g.cfg.UserIssuers.issuerURLs(names) {
			card.SecuritySchemes[a2a.SecuritySchemeName(u)] = a2a.OpenIDConnectSecurityScheme{
				OpenIDConnectURL: strings.TrimSuffix(u, "/") + "/.well-known/openid-configuration",
				Description:      "a token with the audience " + CallerAudience(agent.Namespace, agent.Name)}
		}
	}
	for _, in := range s.g.callable(r, subject) {
		card.Skills = append(card.Skills, a2a.AgentSkill{ID: in.Name + "/" + in.Version, Name: in.Name + " " + in.Version,
			Description: in.Description, Tags: []string{"interface"}})
	}
	protocol.WriteJSON(w, http.StatusOK, card)
}

// call sends one request to the gate's own HTTP API with the A2A request's headers.
func (s *a2aServer) call(ctx context.Context, method, path string, body []byte, extra http.Header) *httptest.ResponseRecorder {
	h, _ := ctx.Value(a2aHeadersKey{}).(http.Header)
	rec := callSelf(ctx, s.self, h, method, path, body, extra)
	s.g.metrics.adapters.WithLabelValues("a2a", strconv.Itoa(rec.Code)).Inc()
	return rec
}

// problemError maps a refused request to an A2A error.
func problemError(rec *httptest.ResponseRecorder, task bool) error {
	var p protocol.Problem
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	msg := strings.TrimSpace(p.Code + ": " + p.Detail)
	switch {
	case rec.Code == http.StatusUnauthorized:
		return a2a.NewError(a2a.ErrUnauthenticated, msg)
	case rec.Code == http.StatusForbidden:
		return a2a.NewError(a2a.ErrUnauthorized, msg)
	case rec.Code == http.StatusNotFound && task:
		return a2a.NewError(a2a.ErrTaskNotFound, msg)
	case rec.Code >= 400 && rec.Code < 500:
		return a2a.NewError(a2a.ErrInvalidParams, msg)
	default:
		return a2a.NewError(a2a.ErrInternalError, msg)
	}
}

// SendMessage calls an interface with the message's data part, or its text as {"prompt": …}.
func (s *a2aServer) SendMessage(ctx context.Context, req *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
	m := req.Message
	if m == nil {
		return nil, a2a.NewError(a2a.ErrInvalidParams, "the request has no message")
	}
	if m.TaskID != "" {
		return nil, a2a.NewError(a2a.ErrUnsupportedOperation, "a task is one call and takes one message; send a new message without a task ID")
	}
	iface, err := s.pick(ctx, m.Metadata, req.Metadata)
	if err != nil {
		return nil, err
	}
	var input any
	for _, p := range m.Parts {
		if d := p.Data(); d != nil {
			input = d
			break
		}
	}
	if input == nil {
		input = map[string]string{"prompt": partsText(m.Parts)}
	}
	body, err := json.Marshal(input)
	if err != nil {
		return nil, a2a.NewError(a2a.ErrInvalidParams, "the message's data is not JSON")
	}
	async := req.Config != nil && req.Config.ReturnImmediately
	extra := http.Header{}
	if async {
		if m.ContextID != "" {
			return nil, a2a.NewError(a2a.ErrInvalidParams, "a session turn is synchronous: send a message with a context ID without returnImmediately")
		}
		extra.Set("Prefer", "respond-async")
	} else if m.ContextID != "" {
		extra.Set(sessionHeader, m.ContextID)
	}
	rec := s.call(ctx, http.MethodPost, "/v1/interfaces/"+iface, body, extra)
	runID := rec.Header().Get("Crewkube-Run-Id")
	switch {
	case rec.Code == http.StatusAccepted:
		return &a2a.Task{ID: a2a.TaskID(runID), ContextID: runID, Status: a2a.TaskStatus{State: a2a.TaskStateSubmitted}}, nil
	case rec.Code == http.StatusOK:
		var out any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			return nil, a2a.NewError(a2a.ErrInternalError, "the agent's answer is not JSON")
		}
		return &a2a.Task{ID: a2a.TaskID(runID), ContextID: contextOf(rec.Header().Get(sessionHeader), runID),
			Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted},
			Artifacts: []*a2a.Artifact{{ID: keyOutput, Name: keyOutput, Parts: a2a.ContentParts{a2a.NewDataPart(out)}}}}, nil
	case rec.Code >= 500 && runID != "":
		// The run started and failed: a failed task, like an async run that failed.
		var p protocol.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		return &a2a.Task{ID: a2a.TaskID(runID), ContextID: contextOf(rec.Header().Get(sessionHeader), runID),
			Status: a2a.TaskStatus{State: a2a.TaskStateFailed, Message: a2a.NewMessage(a2a.MessageRoleAgent,
				a2a.NewTextPart(strings.TrimSpace(p.Code+": "+p.Detail)))}}, nil
	default:
		return nil, problemError(rec, false)
	}
}

func contextOf(session, runID string) string {
	if session != "" {
		return session
	}
	return runID
}

// pick returns "<name>/<version>" of the interface a message calls.
func (s *a2aServer) pick(ctx context.Context, metadata ...map[string]any) (string, error) {
	for _, md := range metadata {
		if v, ok := md[A2AInterfaceKey].(string); ok && v != "" {
			return v, nil
		}
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
	if err != nil {
		return "", err
	}
	r.Header, _ = ctx.Value(a2aHeadersKey{}).(http.Header)
	subject, _ := s.g.authenticate(r)
	callable := s.g.callable(r, subject)
	if len(callable) == 1 {
		return callable[0].Name + "/" + callable[0].Version, nil
	}
	names := make([]string, 0, len(callable))
	for _, in := range callable {
		names = append(names, in.Name+"/"+in.Version)
	}
	return "", a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("name the interface in the metadata key %s: one of %s",
		A2AInterfaceKey, strings.Join(names, ", ")))
}

// GetTask reads the run of an async task.
func (s *a2aServer) GetTask(ctx context.Context, req *a2a.GetTaskRequest) (*a2a.Task, error) {
	rec := s.call(ctx, http.MethodGet, "/v1/runs/"+string(req.ID), nil, nil)
	if rec.Code != http.StatusOK {
		return nil, problemError(rec, true)
	}
	var v runView
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		return nil, a2a.NewError(a2a.ErrInternalError, "the run cannot be read")
	}
	return taskOf(&v), nil
}

// taskOf maps a run onto a task.
func taskOf(v *runView) *a2a.Task {
	t := &a2a.Task{ID: a2a.TaskID(v.RunID), ContextID: v.RunID}
	text := func(s string) *a2a.Message { return a2a.NewMessage(a2a.MessageRoleAgent, a2a.NewTextPart(s)) }
	switch v.Status {
	case crewkubev1alpha1.RunAccepted, "":
		t.Status.State = a2a.TaskStateSubmitted
	case crewkubev1alpha1.RunRunning:
		t.Status.State = a2a.TaskStateWorking
	case crewkubev1alpha1.RunAwaitingApproval:
		t.Status = a2a.TaskStatus{State: a2a.TaskStateWorking, Message: text("waiting for an approval of a tool call")}
	case crewkubev1alpha1.RunSucceeded:
		var out any
		_ = json.Unmarshal(v.Output, &out)
		t.Status.State = a2a.TaskStateCompleted
		t.Artifacts = []*a2a.Artifact{{ID: keyOutput, Name: keyOutput, Parts: a2a.ContentParts{a2a.NewDataPart(out)}}}
	case crewkubev1alpha1.RunCancelled:
		t.Status.State = a2a.TaskStateCanceled
	default: // Failed, Interrupted
		detail := string(v.Status)
		if v.Error != nil {
			detail = strings.TrimSpace(v.Error.Code + ": " + v.Error.Detail)
		}
		t.Status = a2a.TaskStatus{State: a2a.TaskStateFailed, Message: text(detail)}
	}
	return t
}

// CancelTask cancels the run of an async task.
func (s *a2aServer) CancelTask(ctx context.Context, req *a2a.CancelTaskRequest) (*a2a.Task, error) {
	rec := s.call(ctx, http.MethodPost, "/v1/runs/"+string(req.ID)+":cancel", nil, nil)
	if rec.Code != http.StatusAccepted {
		return nil, problemError(rec, true)
	}
	var ref runRef
	_ = json.Unmarshal(rec.Body.Bytes(), &ref)
	if ref.Status.Finished() && ref.Status != crewkubev1alpha1.RunCancelled {
		return nil, a2a.NewError(a2a.ErrTaskNotCancelable, "the task has ended: "+string(ref.Status))
	}
	return s.GetTask(ctx, &a2a.GetTaskRequest{ID: req.ID})
}

var errA2AUnsupported = a2a.NewError(a2a.ErrUnsupportedOperation, "not offered by CrewKube's A2A adapter")

// ListTasks is not offered; GET /v1/runs lists a caller's runs.
func (s *a2aServer) ListTasks(context.Context, *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	return nil, errA2AUnsupported
}

// SubscribeToTask is not offered: the card says the agent does not stream.
func (s *a2aServer) SubscribeToTask(context.Context, *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) { yield(nil, errA2AUnsupported) }
}

// SendStreamingMessage is not offered: the card says the agent does not stream.
func (s *a2aServer) SendStreamingMessage(context.Context, *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) { yield(nil, errA2AUnsupported) }
}

var errA2ANoPush = a2a.NewError(a2a.ErrPushNotificationNotSupported, "push notifications are not offered")

// GetTaskPushConfig is not offered.
func (s *a2aServer) GetTaskPushConfig(context.Context, *a2a.GetTaskPushConfigRequest) (*a2a.PushConfig, error) {
	return nil, errA2ANoPush
}

// ListTaskPushConfigs is not offered.
func (s *a2aServer) ListTaskPushConfigs(context.Context, *a2a.ListTaskPushConfigRequest) (*a2a.ListTaskPushConfigResponse, error) {
	return nil, errA2ANoPush
}

// CreateTaskPushConfig is not offered.
func (s *a2aServer) CreateTaskPushConfig(context.Context, *a2a.PushConfig) (*a2a.PushConfig, error) {
	return nil, errA2ANoPush
}

// DeleteTaskPushConfig is not offered.
func (s *a2aServer) DeleteTaskPushConfig(context.Context, *a2a.DeleteTaskPushConfigRequest) error {
	return errA2ANoPush
}

// GetExtendedAgentCard is not offered: the card served to an authenticated caller already lists what it may call.
func (s *a2aServer) GetExtendedAgentCard(context.Context, *a2a.GetExtendedAgentCardRequest) (*a2a.AgentCard, error) {
	return nil, errA2AUnsupported
}
