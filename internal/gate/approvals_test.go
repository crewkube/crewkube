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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

const approver = "system:serviceaccount:shop:console"

func approvalTool(t *testing.T, target string, timeoutSeconds int) Tool {
	tl := lookupTool(t, target)
	tl.Approval = &ToolApproval{Approvers: []string{approver}, TimeoutSeconds: timeoutSeconds}
	return tl
}

// approve posts :approve or :reject with body and answers the status and problem code.
func approve(t *testing.T, e *env, bearer, id, op, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/runs/"+id+":"+op, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	var p protocol.Problem
	_ = json.Unmarshal(b, &p)
	return resp.StatusCode, p.Code
}

func readStatus(t *testing.T, e *env, bearer, id string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.public.URL+"/v1/runs/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

func as(t *testing.T, e *env, subject string) string {
	return token(t, e.key, func(c *jwt.Claims) { c.Subject = subject })
}

// TestToolApproval: a tool with an approval is held, with the run AwaitingApproval and the call's
// arguments readable by the owner and the approver; only the approver can approve, and then the call goes on.
func TestToolApproval(t *testing.T) {
	p := &peer{status: http.StatusOK, body: `{"status":"shipped"}`}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	e := newEnv(t, options{runs: newMemStore(), pod: "pod-a", tools: []Tool{approvalTool(t, srv.URL, 0)}},
		fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "lookupOrder", Arguments: `{"orderId":"4711"}`}}},
		fakemodel.Reply{Text: "It shipped."})
	tok := token(t, e.key, nil)
	_, id, _ := asyncCall(t, e, tok, nil)
	work(t, e.gate)
	v := waitPhase(t, e, tok, id, crewkubev1beta1.RunAwaitingApproval)
	key := id + "-1"
	if a := v.Approvals[key]; a.Tool != "lookupOrder" || !strings.Contains(string(a.Arguments.Raw), "4711") || a.Decision != "" {
		t.Fatalf("waiting call: %+v", v.Approvals)
	}
	if len(p.bodies) != 0 {
		t.Fatal("the tool was called before an approval")
	}

	stranger := as(t, e, "system:serviceaccount:shop:other")
	if s := readStatus(t, e, stranger, id); s != http.StatusNotFound {
		t.Errorf("a stranger read the run: %d", s)
	}
	if s, _ := approve(t, e, stranger, id, "approve", ""); s != http.StatusNotFound {
		t.Errorf("a stranger approved: %d", s)
	}
	if s, code := approve(t, e, tok, id, "approve", ""); s != http.StatusConflict || code != protocol.ApprovalNotPending {
		t.Errorf("the run's caller, not an approver, approved: %d %s", s, code)
	}
	console := as(t, e, approver)
	if s := readStatus(t, e, console, id); s != http.StatusOK {
		t.Errorf("the approver cannot read the run: %d", s)
	}
	if s, _ := approve(t, e, console, id, "approve", `{"call":"`+id+`-9"}`); s != http.StatusConflict {
		t.Errorf("an unknown call approved: %d", s)
	}
	if s, code := approve(t, e, console, id, "approve", `{"reason":"looks fine"}`); s != http.StatusNoContent {
		t.Fatalf("approve: %d %s", s, code)
	}
	v = waitPhase(t, e, tok, id, crewkubev1beta1.RunSucceeded)
	if len(p.bodies) != 1 || v.Approvals[key].Decision != decisionApproved || v.Approvals[key].By != approver {
		t.Errorf("approved call: %d calls, %+v", len(p.bodies), v.Approvals)
	}
	var found bool
	for _, entry := range v.Timeline {
		found = found || entry.Approval == decisionApproved && entry.By == approver && entry.IdempotencyKey == key
	}
	if !found {
		t.Errorf("timeline: %+v", v.Timeline)
	}
	if m := scrape(t, e.gate); !strings.Contains(m, `crewkube_gate_approvals_total{decision="approved",tool="lookupOrder"} 1`) {
		t.Error("no approval metric:", m)
	}
	if s := readStatus(t, e, console, id); s != http.StatusNotFound {
		t.Errorf("an approver reads the run after the call was answered: %d", s)
	}
}

// TestToolApprovalRejectedOrTimedOut: a rejection and a timeout reach the model as ApprovalRejected tool
// results and the run goes on; a synchronous call's approval is rejected at once.
func TestToolApprovalRejectedOrTimedOut(t *testing.T) {
	p := &peer{status: http.StatusOK, body: `{"status":"shipped"}`}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	lookup := fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "lookupOrder", Arguments: `{"orderId":"4711"}`}}}
	e := newEnv(t, options{runs: newMemStore(), pod: "pod-a", tools: []Tool{approvalTool(t, srv.URL, 3)}},
		lookup, lookup, fakemodel.Reply{Text: "Not allowed."}, lookup, fakemodel.Reply{Text: "Sync."})
	tok := token(t, e.key, nil)
	_, id, _ := asyncCall(t, e, tok, nil)
	work(t, e.gate)
	// The first approval is rejected within its 3 s, which leaves room on a loaded machine (1 s did not).
	waitPhase(t, e, tok, id, crewkubev1beta1.RunAwaitingApproval)
	if s, _ := approve(t, e, as(t, e, approver), id, "reject", `{"reason":"refunds are frozen"}`); s != http.StatusNoContent {
		t.Fatalf("reject: %d", s)
	}
	v := waitPhase(t, e, tok, id, crewkubev1beta1.RunSucceeded) // the second call times out after 3 s
	if len(p.bodies) != 0 {
		t.Error("a rejected or timed-out call was made")
	}
	if a, b := v.Approvals[id+"-1"], v.Approvals[id+"-2"]; a.Decision != decisionRejected || b.Decision != decisionTimedOut {
		t.Errorf("approvals: %+v", v.Approvals)
	}
	results := fmt.Sprint(e.model.Requests()[1].Body["messages"], e.model.Requests()[2].Body["messages"])
	if !strings.Contains(results, "refunds are frozen") || !strings.Contains(results, "no approver answered in time") {
		t.Errorf("the model did not get the answers: %s", results)
	}

	start := time.Now()
	if resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", tok, `{"prompt":"hi"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("sync call: %d %s", resp.StatusCode, body)
	}
	last := e.model.Requests()[len(e.model.Requests())-1]
	if !strings.Contains(fmt.Sprint(last.Body["messages"]), "approval needs an asynchronous run") || time.Since(start) > 5*time.Second {
		t.Errorf("a sync call's approval waited or was not refused: %v", last.Body["messages"])
	}
}
