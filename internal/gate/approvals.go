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
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

const (
	fieldApprovals = "approvals"

	decisionApproved = "approved"
	decisionRejected = "rejected"
	decisionTimedOut = "timedOut"

	// maxApprovalReason bounds an approver's reason, which the model reads.
	maxApprovalReason = 1024
)

// approvalAnswer is the part of a ToolCallApproval an answer merges into the run, leaving the call's tool,
// arguments, and expiry as they are.
type approvalAnswer struct {
	Decision string       `json:"decision"`
	By       string       `json:"by,omitempty"`
	Reason   string       `json:"reason,omitempty"`
	Time     *metav1.Time `json:"time,omitempty"`
}

// awaitApproval holds a tool call until an approver answers or its time runs out (0001 §3, Tools): the
// run is AwaitingApproval and records the call with its arguments. It returns "" when the call was
// approved, else what the model gets with ApprovalRejected.
func (g *Gate) awaitApproval(ctx context.Context, current *run, t *tool, n int64, args json.RawMessage) string {
	a := current.stored
	if a == nil {
		return "approval needs an asynchronous run"
	}
	key := fmt.Sprintf("%s-%d", current.id, n)
	expires := current.deadline
	if s := t.Approval.TimeoutSeconds; s > 0 && time.Now().Add(time.Duration(s)*time.Second).Before(expires) {
		expires = time.Now().Add(time.Duration(s) * time.Second)
	}
	a.mu.Lock()
	a.awaiting++
	a.mu.Unlock()
	pending := crewkubev1alpha1.ToolCallApproval{Tool: t.Name, Arguments: apiextensionsv1.JSON{Raw: args},
		Expires: metav1.NewTime(expires)}
	err := a.write(ctx, g.cfg.Runs, &crewkubev1alpha1.TimelineEntry{Phase: crewkubev1alpha1.RunAwaitingApproval},
		map[string]any{fieldPhase: crewkubev1alpha1.RunAwaitingApproval, fieldApprovals: map[string]any{key: pending}})
	got := crewkubev1alpha1.ToolCallApproval{}
	if err == nil {
		got = g.waitDecision(ctx, current.id, key, expires)
	}
	if got.Decision == "" {
		got = crewkubev1alpha1.ToolCallApproval{Decision: decisionTimedOut, Time: new(metav1.Now())}
	}
	a.mu.Lock()
	a.awaiting--
	status := map[string]any{fieldApprovals: map[string]any{key: approvalAnswer{got.Decision, got.By, got.Reason, got.Time}}}
	if a.awaiting == 0 {
		status[fieldPhase] = crewkubev1alpha1.RunRunning
	}
	a.mu.Unlock()
	g.metrics.approvals.WithLabelValues(t.Name, got.Decision).Inc()
	entry := crewkubev1alpha1.TimelineEntry{Tool: t.Name, IdempotencyKey: key, Approval: got.Decision, By: got.By}
	if err := a.write(context.WithoutCancel(ctx), g.cfg.Runs, &entry, status); err != nil {
		slog.Warn("approval not stored", "runId", current.id, "error", err)
	}
	g.cfg.Audit.Info("approval", "agent", g.cfg.Agent.Agent.Namespace+"/"+g.cfg.Agent.Agent.Name,
		"runId", current.id, "tool", t.Name, "idempotencyKey", key, "decision", got.Decision, "approver", got.By,
		"user", userHash(current.userIssuer, current.user))
	switch got.Decision {
	case decisionApproved:
		return ""
	case decisionRejected:
		if got.Reason != "" {
			return "an approver rejected the call: " + got.Reason
		}
		return "an approver rejected the call"
	}
	return "no approver answered in time"
}

// userHash names a user in the audit line without the name (0001 §7.3: never in default telemetry).
func userHash(issuer, user string) string {
	if user == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(issuer + "\n" + user))
	return hex.EncodeToString(sum[:8])
}

// waitDecision follows the stored run until the call has an answer, its time ran out, or the run ended.
func (g *Gate) waitDecision(ctx context.Context, id, key string, expires time.Time) crewkubev1alpha1.ToolCallApproval {
	ctx, cancel := context.WithDeadline(ctx, expires)
	defer cancel()
	var got crewkubev1alpha1.ToolCallApproval
	decided := func(r *crewkubev1alpha1.AgentRun) bool {
		got = r.Status.Approvals[key]
		return got.Decision != ""
	}
	for ctx.Err() == nil {
		r, err := g.cfg.Runs.Get(ctx, id)
		if err == nil && decided(r) {
			return got
		}
		if err == nil {
			if _, err = g.cfg.Runs.Watch(ctx, id, r.ResourceVersion, decided); err == nil && got.Decision != "" {
				return got
			}
		}
		if err != nil {
			select { // a store that fails is read again a second later
			case <-ctx.Done():
			case <-time.After(time.Second):
			}
		}
	}
	// An answer can arrive just as the time runs out; the waiting gate's write is the final word.
	if r, err := g.cfg.Runs.Get(context.WithoutCancel(ctx), id); err == nil {
		got = r.Status.Approvals[key]
	}
	return got
}

// answerApproval serves POST /v1/runs/{id}:approve and :reject. Only an approver of the waiting call's
// tool may answer; for anyone else the run is NotFound. The body may name the call and give a reason:
// {"call": "<idempotency key>", "reason": "..."}; without call, the run's only waiting call is meant.
func (g *Gate) answerApproval(w http.ResponseWriter, r *http.Request, id, decision string) {
	run, subject := g.findRun(w, r, id, true)
	if run == nil {
		return
	}
	var body struct {
		Call   string `json:"call"`
		Reason string `json:"reason"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&body); err != nil && err != io.EOF {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "the body must be JSON: {\"call\", \"reason\"}")
		return
	}
	if len(body.Reason) > maxApprovalReason {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "the reason is longer than 1024 bytes")
		return
	}
	waiting := g.waitingCalls(run, subject)
	if body.Call == "" && len(waiting) == 1 {
		body.Call = waiting[0]
	}
	if !slices.Contains(waiting, body.Call) {
		protocol.WriteProblem(w, http.StatusConflict, protocol.ApprovalNotPending,
			"no call of the run waits for your approval; name one with call when several wait")
		return
	}
	answer := approvalAnswer{decision, subject, body.Reason, new(metav1.Now())}
	if err := g.cfg.Runs.PatchStatus(r.Context(), id, map[string]any{fieldApprovals: map[string]any{body.Call: answer}}); err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// waitingCalls lists the run's unanswered, unexpired calls the subject may approve.
func (g *Gate) waitingCalls(run *crewkubev1alpha1.AgentRun, subject string) []string {
	var keys []string
	if phaseOf(run).Finished() {
		return nil
	}
	for key, p := range run.Status.Approvals {
		t := g.tools[p.Tool]
		if p.Decision == "" && time.Now().Before(p.Expires.Time) && t != nil && t.Approval != nil &&
			slices.Contains(t.Approval.Approvers, subject) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	return keys
}
