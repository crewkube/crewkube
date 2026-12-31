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

package flow

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// Endpoint is how one target is called: its base URL, the Flow's token for its audience, and the
// run's user when the target trusts the Flow with it.
type Endpoint struct {
	URL   string                       `json:"url"`
	Token string                       `json:"-"`
	User  *crewkubev1beta1.FlowRunUser `json:"user,omitempty"`
}

// SetHeaders sets who calls: the Flow's token, and the run's user where the target trusts the Flow with it.
func (ep Endpoint) SetHeaders(h http.Header) {
	h.Set("Authorization", "Bearer "+ep.Token)
	if u := ep.User; u != nil {
		h.Set("Crewkube-User", u.Username)
		if u.Issuer != "" {
			h.Set("Crewkube-User-Issuer", u.Issuer)
		}
	}
}

// RunOf is the record of an agent run a call to t started.
func RunOf(t crewkubev1beta1.StepTarget, id string) crewkubev1beta1.FlowStepRun {
	return crewkubev1beta1.FlowStepRun{Agent: t.Agent, Interface: cmp.Or(t.Interface, "ask"),
		Version: cmp.Or(t.Version, "v1"), ID: id}
}

// Response is a target's answer.
type Response struct {
	Status int
	Body   []byte
}

// Send makes one request. A body goes with the idempotency key and asks agents for an async run; a
// request without one (a GET) sends neither.
func Send(ctx context.Context, hc *http.Client, ep Endpoint, method, path, key string, body []byte) (*Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, ep.URL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	ep.SetHeaders(req.Header)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		req.Header.Set("Prefer", "respond-async")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return &Response{Status: resp.StatusCode, Body: b}, err
}

// StartAgent starts an agent call as an async run and answers its ID, or the call's result when the
// agent refused it. An error means nothing answered: try again later, with the same key.
func StartAgent(ctx context.Context, hc *http.Client, ep Endpoint, c Call, key string) (string, *Result, error) {
	t := c.Target
	path := "/v1/interfaces/" + cmp.Or(t.Interface, "ask") + "/" + cmp.Or(t.Version, "v1")
	resp, err := Send(ctx, hc, ep, http.MethodPost, path, key, c.Input)
	if err != nil {
		return "", nil, err
	}
	if resp.Status != http.StatusAccepted {
		return "", ProblemResult(resp), nil
	}
	var ref struct {
		RunID string `json:"runId"`
	}
	if json.Unmarshal(resp.Body, &ref) != nil || ref.RunID == "" {
		return "", &Result{Error: protocol.Internal + ": the agent answered no run"}, nil
	}
	return ref.RunID, nil, nil
}

// ReadAgentRun answers an agent run's result once it has ended, else nil. An error means the run
// could not be read now.
func ReadAgentRun(ctx context.Context, hc *http.Client, ep Endpoint, id string) (*Result, error) {
	resp, err := Send(ctx, hc, ep, http.MethodGet, "/v1/runs/"+id, "", nil)
	if err != nil {
		return nil, err
	}
	if resp.Status != http.StatusOK {
		return nil, fmt.Errorf("reading run %s: %d", id, resp.Status)
	}
	var view struct {
		Status   crewkubev1beta1.RunPhase  `json:"status"`
		Output   json.RawMessage           `json:"output"`
		Error    *crewkubev1beta1.RunError `json:"error"`
		Revision string                    `json:"revision"`
	}
	if err := json.Unmarshal(resp.Body, &view); err != nil {
		return nil, err
	}
	if !view.Status.Finished() {
		return nil, nil
	}
	res := &Result{Revision: view.Revision}
	switch {
	case view.Status == crewkubev1beta1.RunSucceeded:
		res.Output = view.Output
	case view.Error != nil:
		res.Error = view.Error.Code + ": " + view.Error.Detail
	default:
		res.Error = string(view.Status)
	}
	return res, nil
}

// CancelAgentRun asks the agent to stop a run that took too long.
func CancelAgentRun(ctx context.Context, hc *http.Client, ep Endpoint, id string) {
	_, _ = Send(ctx, hc, ep, http.MethodPost, "/v1/runs/"+id+":cancel", "", nil)
}

// CallService makes one synchronous call of a Service operation.
func CallService(ctx context.Context, hc *http.Client, ep Endpoint, c Call, key string) *Result {
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	method, path, body := cmp.Or(c.Target.Method, http.MethodPost), c.Target.Path, []byte(c.Input)
	if method == http.MethodGet { // the input is the query, and there is no body
		q, err := protocol.Query(c.Input)
		if err != nil {
			return &Result{Error: protocol.InvalidInput + ": " + err.Error()}
		}
		path, body = path+"?"+q, nil
	}
	resp, err := Send(ctx, hc, ep, method, path, key, body)
	if err != nil {
		return &Result{Error: protocol.ToolFailed + ": " + err.Error()}
	}
	if resp.Status < 200 || resp.Status > 299 {
		return &Result{Error: fmt.Sprintf("%s: %s answered %d: %s", protocol.ToolFailed, c.Target.Service,
			resp.Status, truncate(string(resp.Body), 200))}
	}
	if len(bytes.TrimSpace(resp.Body)) == 0 {
		return &Result{Output: json.RawMessage("null")}
	}
	if !json.Valid(resp.Body) {
		return &Result{Error: protocol.InvalidOutput + ": " + c.Target.Service + " answered no JSON"}
	}
	return &Result{Output: resp.Body}
}

// ProblemResult turns a refused call into a result.
func ProblemResult(resp *Response) *Result {
	var p protocol.Problem
	if json.Unmarshal(resp.Body, &p) == nil && p.Code != "" {
		return &Result{Error: p.Code + ": " + p.Detail}
	}
	return &Result{Error: fmt.Sprintf("%s: answered %d", protocol.Internal, resp.Status)}
}

// TimedOut is the result of a call without a result within its timeout.
func TimedOut(c Call) *Result {
	return &Result{Error: fmt.Sprintf("%s: no result within %s", protocol.DeadlineExceeded, c.Timeout)}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
