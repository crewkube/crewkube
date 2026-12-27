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
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// Limits of the default run store (0001 §6.2).
const (
	maxRunBytes     = 256 << 10 // input, and output, of one async run
	maxQueuedRuns   = 100       // accepted or running runs per agent
	maxStoredRuns   = 1000      // runs per namespace
	claimInterval   = 2 * time.Second
	watchRetry      = 2 * time.Second // after a failed read or watch of a run
	errCodeRunStore = "the run store is unavailable"
)

// Status fields the gate writes by merge patch.
const (
	fieldTimeline   = "timeline"
	fieldCompletion = "completionTime"
	fieldPhase      = "phase"
	fieldError      = "error"
	keyMetadata     = "metadata"
	keyLabels       = "labels"
	keySpec         = "spec"
)

// errCancelled is the cause of a cancelled run's context.
var errCancelled = errors.New("the run was cancelled")

// cloudEvent answers the source and ID of a CloudEvent sent in binary mode (0001 §6.3): its data is the
// input, and it is acknowledged as an async run, since event systems cannot ask for one.
func cloudEvent(r *http.Request) (source, id string, ok bool) {
	source, id = r.Header.Get("Ce-Source"), r.Header.Get("Ce-Id")
	return source, id, r.Header.Get("Ce-Specversion") != "" && source != "" && id != ""
}

// preferAsync says whether the caller asked for an async run (RFC 7240 Prefer: respond-async), or sent a CloudEvent.
func preferAsync(r *http.Request) bool {
	if _, _, ok := cloudEvent(r); ok {
		return true
	}
	for _, v := range r.Header.Values("Prefer") {
		for p := range strings.SplitSeq(v, ",") {
			if strings.EqualFold(strings.TrimSpace(p), "respond-async") {
				return true
			}
		}
	}
	return false
}

// runRef is the answer that names an async run.
type runRef struct {
	RunID  string                    `json:"runId"`
	Status crewkubev1alpha1.RunPhase `json:"status"`
}

// accept stores an async call as an Accepted run and answers 202 (0001 §6.2); any replica runs it. It
// answers the status and code for the audit line.
func (g *Gate) accept(w http.ResponseWriter, r *http.Request, iface protocol.Interface, subject string, current *run,
	body []byte) (int, string) {
	ctx := r.Context()
	fail := func(s int, c, detail string) (int, string) {
		protocol.WriteProblem(w, s, c, detail)
		return s, c
	}
	if len(body) > maxRunBytes {
		return fail(http.StatusRequestEntityTooLarge, protocol.PayloadTooLarge, "an async run's input is at most 256 KiB")
	}
	agentSel := crewkubev1alpha1.RunLabelAgent + "=" + g.cfg.Agent.Agent.Name
	labels := map[string]string{crewkubev1alpha1.RunLabelAgent: g.cfg.Agent.Agent.Name, RunLabelPhase: string(crewkubev1alpha1.RunAccepted)}
	key := r.Header.Get("Idempotency-Key")
	if source, id, ok := cloudEvent(r); ok && key == "" {
		key = "cloudevent\n" + source + "\n" + id // a redelivered event returns its run
	}
	if key != "" {
		sum := sha256.Sum256([]byte(subject + "\n" + iface.Name + "/" + iface.Version + "\n" + key))
		labels[crewkubev1alpha1.RunLabelIdempotency] = hex.EncodeToString(sum[:20])
		same, err := g.cfg.Runs.List(ctx, agentSel+","+crewkubev1alpha1.RunLabelIdempotency+"="+labels[crewkubev1alpha1.RunLabelIdempotency])
		if err != nil {
			return fail(http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
		}
		if len(same) > 0 {
			current.id = same[0].Name
			return g.accepted(w, same[0].Name, crewkubev1alpha1.RunPhase(same[0].Labels[RunLabelPhase]))
		}
	}
	queued, err := g.cfg.Runs.List(ctx, agentSel+","+RunLabelPhase+" in (Accepted,Running)")
	if err != nil {
		return fail(http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
	}
	stored, err := g.cfg.Runs.List(ctx, crewkubev1alpha1.RunLabelAgent)
	if err != nil {
		return fail(http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
	}
	if len(queued) >= maxQueuedRuns || len(stored) >= maxStoredRuns {
		w.Header().Set("Retry-After", "5")
		return fail(http.StatusTooManyRequests, protocol.RateLimited, "the agent's run queue is full")
	}
	current.id = randomHex(16)
	err = g.cfg.Runs.Create(ctx, &crewkubev1alpha1.AgentRun{
		Name: current.id, Labels: labels,
		Spec: crewkubev1alpha1.AgentRunSpec{
			Agent: g.cfg.Agent.Agent.Name, Interface: iface.Name, Version: iface.Version, Caller: subject,
			User: current.user, UserIssuer: current.userIssuer, CallChain: r.Header.Get(callChainHeader),
			Budget: r.Header.Get(budgetHeader), Input: apiextensionsv1.JSON{Raw: body},
		},
	})
	if err != nil {
		slog.Warn("async run not stored", "error", err)
		return fail(http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
	}
	g.wake()
	return g.accepted(w, current.id, crewkubev1alpha1.RunAccepted)
}

func (g *Gate) accepted(w http.ResponseWriter, id string, phase crewkubev1alpha1.RunPhase) (int, string) {
	w.Header().Set("Crewkube-Run-Id", id)
	w.Header().Set("Location", "/v1/runs/"+id)
	protocol.WriteJSON(w, http.StatusAccepted, runRef{RunID: id, Status: phase})
	return http.StatusAccepted, "Accepted"
}

// wake makes the worker look for queued runs now.
func (g *Gate) wake() {
	select {
	case g.wakeup <- struct{}{}:
	default:
	}
}

// Work runs queued async runs until ctx ends: first it marks the runs this Pod had claimed before a
// restart as Interrupted, then it claims the oldest Accepted run whenever a concurrency slot is free.
func (g *Gate) Work(ctx context.Context) {
	if g.cfg.Runs == nil || g.cfg.AcceptOnly {
		return
	}
	g.interruptOwn(ctx, "the gate restarted during the run")
	tick := time.NewTicker(claimInterval)
	defer tick.Stop()
	for {
		for ctx.Err() == nil && !g.draining.Load() && g.claim(ctx) {
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-g.wakeup:
		}
	}
}

// RunOne claims the run name and runs it to its end: the gate of a Job mode agent's run, which the
// operator started for it (0001 §9). It returns at once when the run is no longer queued (cancelled, or
// claimed by an earlier attempt), and when ctx ends before it could claim it.
func (g *Gate) RunOne(ctx context.Context, name string) {
	tick := time.NewTicker(claimInterval)
	defer tick.Stop()
	for {
		run, err := g.cfg.Runs.Get(ctx, name)
		if errors.Is(err, errRunNotFound) || (err == nil && phaseOf(run) != crewkubev1alpha1.RunAccepted) {
			return
		}
		if err == nil && g.runnerOK(ctx, "/health/ready") == nil && g.slot() {
			err = g.cfg.Runs.SetPhase(ctx, name, run.ResourceVersion, crewkubev1alpha1.RunRunning,
				map[string]string{RunAnnotationPod: g.cfg.Pod})
			if err == nil {
				g.runAsync(context.WithoutCancel(ctx), name)
				return
			}
			g.release() // changed meanwhile: the next look sees how
		}
		if err != nil && !errors.Is(err, errRunConflict) {
			slog.Warn("the Job's run not claimed", "run", name, "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// claim takes the oldest Accepted run with a conditional update, so two replicas never take the same one,
// and starts it. It answers whether it started one.
func (g *Gate) claim(ctx context.Context) bool {
	queued, err := g.cfg.Runs.List(ctx, crewkubev1alpha1.RunLabelAgent+"="+g.cfg.Agent.Agent.Name+","+RunLabelPhase+"=Accepted")
	if err != nil {
		slog.Warn("async runs not listed", "error", err)
		return false
	}
	g.metrics.queued.Set(float64(len(queued))) // listed even when busy: queue depth is a scaling signal
	// A runner that is not ready would only hand the run back: leave it to the other replicas.
	if len(queued) == 0 || g.runnerOK(ctx, "/health/ready") != nil || !g.slot() {
		return false
	}
	slices.SortFunc(queued, func(a, b RunMeta) int {
		if a.Created != b.Created {
			return int(a.Created - b.Created)
		}
		return strings.Compare(a.Name, b.Name)
	})
	for _, m := range queued {
		err := g.cfg.Runs.SetPhase(ctx, m.Name, m.ResourceVersion, crewkubev1alpha1.RunRunning,
			map[string]string{RunAnnotationPod: g.cfg.Pod})
		if errors.Is(err, errRunConflict) || errors.Is(err, errRunNotFound) {
			continue // another replica took it, or it was cancelled
		}
		if err != nil {
			break
		}
		go g.runAsync(context.WithoutCancel(ctx), m.Name)
		return true
	}
	g.release()
	return false
}

// timelineInterval is how often a tool call reaches the stored timeline at most (0001 §6.1).
var timelineInterval = time.Second

// asyncRun is the stored state of a run this gate executes; tool calls append to its timeline.
type asyncRun struct {
	name string

	mu       sync.Mutex
	timeline []crewkubev1alpha1.TimelineEntry
	last     time.Time   // last timeline write
	flush    *time.Timer // a delayed write of tool calls, when one is due
	awaiting int         // tool calls waiting for an approval

	wmu sync.Mutex // writes go one at a time, each with the whole timeline, so none overwrites a newer one
}

// write appends e (when not nil) and stores status with the whole timeline. Phase changes and results
// are written at once; they also carry any tool calls still waiting for a delayed write.
func (a *asyncRun) write(ctx context.Context, runs RunStore, e *crewkubev1alpha1.TimelineEntry, status map[string]any) error {
	a.wmu.Lock()
	defer a.wmu.Unlock()
	a.mu.Lock()
	if e != nil {
		e.Time = metav1.Now()
		a.timeline = append(a.timeline, *e)
	}
	if a.flush != nil {
		a.flush.Stop()
		a.flush = nil
	}
	a.last = time.Now()
	status[fieldTimeline] = slices.Clone(a.timeline)
	a.mu.Unlock()
	return runs.PatchStatus(ctx, a.name, status)
}

// recordToolCall adds a tool call to a stored run's timeline. It is written at most once per
// timelineInterval, so a Pod that dies loses at most the last second of tool calls (0001 §6.1).
func (g *Gate) recordToolCall(ctx context.Context, current *run, e crewkubev1alpha1.TimelineEntry) {
	a := current.stored
	if a == nil {
		return
	}
	ctx = context.WithoutCancel(ctx) // a delayed write outlives the tool request
	a.mu.Lock()
	e.Time = metav1.Now()
	a.timeline = append(a.timeline, e)
	if a.flush != nil { // the due write takes this entry too
		a.mu.Unlock()
		return
	}
	wait := time.Until(a.last.Add(timelineInterval))
	if wait > 0 {
		a.flush = time.AfterFunc(wait, func() { g.storeTimeline(ctx, current) })
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	g.storeTimeline(ctx, current)
}

func (g *Gate) storeTimeline(ctx context.Context, current *run) {
	if err := current.stored.write(ctx, g.cfg.Runs, nil, map[string]any{}); err != nil {
		slog.Warn("run timeline not stored", "runId", current.id, "error", err)
	}
}

// runAsync executes a claimed run and stores its result. It holds the slot claim took.
func (g *Gate) runAsync(ctx context.Context, name string) {
	defer g.release()
	start := time.Now()
	current := &run{id: name, stored: &asyncRun{name: name}}
	g.trackAsync(current, true)
	defer g.trackAsync(current, false)
	finish := func(phase crewkubev1alpha1.RunPhase, output json.RawMessage, code, detail string) {
		status := map[string]any{fieldPhase: phase, fieldCompletion: metav1.Now()}
		if output != nil {
			status["output"] = output
		}
		if served := current.servedModel(); served != "" {
			status["servedModel"] = served
		}
		if code != "" {
			status[fieldError] = crewkubev1alpha1.RunError{Code: code, Detail: detail}
		}
		if err := current.stored.write(ctx, g.cfg.Runs, &crewkubev1alpha1.TimelineEntry{Phase: phase}, status); err != nil {
			slog.Warn("run result not stored", "runId", name, "error", err)
		}
		if err := g.cfg.Runs.SetPhase(ctx, name, "", phase, nil); err != nil {
			slog.Warn("run phase not stored", "runId", name, "error", err)
		}
	}

	stored, err := g.cfg.Runs.Get(ctx, name)
	if err != nil {
		finish(crewkubev1alpha1.RunFailed, nil, protocol.Internal, errCodeRunStore)
		return
	}
	if err := g.resumeFrom(ctx, current, stored); err != nil {
		finish(crewkubev1alpha1.RunFailed, nil, protocol.ResumeUnsupported, err.Error())
		return
	}
	s := stored.Spec
	iface := protocol.Interface{Name: s.Interface, Version: s.Version}
	code, answered := "OK", http.StatusOK
	defer func() { g.audit(iface, s.Caller, current, answered, code, time.Since(start)) }()
	_ = current.stored.write(ctx, g.cfg.Runs, &crewkubev1alpha1.TimelineEntry{Phase: crewkubev1alpha1.RunRunning},
		map[string]any{fieldPhase: crewkubev1alpha1.RunRunning, "pod": g.cfg.Pod, "revision": g.cfg.Revision, "startTime": metav1.Now()})

	sc, ok := g.interfaces[iface]
	current.user, current.userIssuer, current.caller = s.User, s.UserIssuer, s.Caller
	chain, _ := g.callChain(s.CallChain)
	current.chain = chain
	in, err := parseBudget(s.Budget)
	if !ok || err != nil {
		code, answered = protocol.InvalidInput, http.StatusBadRequest
		finish(crewkubev1alpha1.RunFailed, nil, code, "the interface or budget is no longer valid")
		return
	}
	current.budget = g.newRunBudget(in)
	timeout := g.timeout()
	if in.duration > 0 {
		timeout = min(timeout, in.duration)
	}

	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go g.watchCancel(runCtx, name, cancel)
	res := g.runOnce(runCtx, current, iface, sc, s.Input.Raw, timeout)
	switch {
	case errors.Is(context.Cause(runCtx), errCancelled):
		code, answered = "Cancelled", http.StatusOK
		finish(crewkubev1alpha1.RunCancelled, nil, "Cancelled", "the caller cancelled the run")
	case res.notStarted:
		// The runner never saw the run (it is stopping or not up yet): back into the queue for another replica.
		code, answered = "Requeued", http.StatusServiceUnavailable
		_ = g.cfg.Runs.PatchStatus(ctx, name, map[string]any{fieldPhase: crewkubev1alpha1.RunAccepted})
		if err := g.cfg.Runs.SetPhase(ctx, name, "", crewkubev1alpha1.RunAccepted, nil); err != nil {
			finish(crewkubev1alpha1.RunInterrupted, nil, "Interrupted", "the runner was not reachable")
		}
	case res.broken:
		code, answered = protocol.Internal, http.StatusInternalServerError
		finish(crewkubev1alpha1.RunInterrupted, nil, "Interrupted", res.detail)
	case res.code != "":
		code, answered = res.code, res.status
		finish(crewkubev1alpha1.RunFailed, nil, res.code, res.detail)
	case len(res.output) > maxRunBytes:
		code, answered = protocol.PayloadTooLarge, http.StatusRequestEntityTooLarge
		finish(crewkubev1alpha1.RunFailed, nil, code, "an async run's output is at most 256 KiB")
	default:
		finish(crewkubev1alpha1.RunSucceeded, res.output, "", "")
	}
}

// watchCancel stops the run when its caller requests cancellation, which may arrive at any replica.
func (g *Gate) watchCancel(ctx context.Context, name string, cancel context.CancelCauseFunc) {
	g.followRun(ctx, name, func(r *crewkubev1alpha1.AgentRun) bool {
		if r.Spec.CancelRequested {
			cancel(errCancelled)
		}
		return r.Spec.CancelRequested
	})
}

// followRun calls changed with the stored run and then with every change to it, until changed answers
// true, the run is gone, or ctx ends. A watch that ends or fails starts again from a fresh read.
func (g *Gate) followRun(ctx context.Context, name string, changed func(*crewkubev1alpha1.AgentRun) bool) {
	for ctx.Err() == nil {
		r, err := g.cfg.Runs.Get(ctx, name)
		if errors.Is(err, errRunNotFound) {
			return
		}
		if err == nil {
			if changed(r) {
				return
			}
			var done bool
			if done, err = g.cfg.Runs.Watch(ctx, name, r.ResourceVersion, changed); done {
				return
			}
		}
		if err != nil {
			select {
			case <-ctx.Done():
			case <-time.After(watchRetry):
			}
		}
	}
}

func (g *Gate) trackAsync(r *run, add bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if add {
		g.async[r.id] = r
	} else {
		delete(g.async, r.id)
	}
}

// WaitAsync waits until the async runs executing here finish, or ctx ends.
func (g *Gate) WaitAsync(ctx context.Context) {
	for {
		g.mu.Lock()
		n := len(g.async)
		g.mu.Unlock()
		if n == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// Interrupt marks the async runs still executing here as Interrupted; the gate calls it when it stops.
func (g *Gate) Interrupt(ctx context.Context) {
	g.mu.Lock()
	running := slices.Collect(maps.Values(g.async))
	g.mu.Unlock()
	for _, r := range running {
		g.markInterrupted(ctx, r.id, r.stored, "the Pod stopped during the run")
	}
}

// interruptOwn marks the runs this Pod claimed before the gate restarted as Interrupted.
func (g *Gate) interruptOwn(ctx context.Context, detail string) {
	running, err := g.cfg.Runs.List(ctx, crewkubev1alpha1.RunLabelAgent+"="+g.cfg.Agent.Agent.Name+","+RunLabelPhase+"=Running")
	if err != nil {
		slog.Warn("async runs not listed", "error", err)
		return
	}
	for _, m := range running {
		if r, err := g.cfg.Runs.Get(ctx, m.Name); err == nil && r.Annotations[RunAnnotationPod] == g.cfg.Pod {
			g.markInterrupted(ctx, m.Name, &asyncRun{name: m.Name, timeline: r.Status.Timeline}, detail)
		}
	}
}

func (g *Gate) markInterrupted(ctx context.Context, name string, a *asyncRun, detail string) {
	phase := crewkubev1alpha1.RunInterrupted
	_ = a.write(ctx, g.cfg.Runs, &crewkubev1alpha1.TimelineEntry{Phase: phase}, map[string]any{fieldPhase: phase,
		fieldCompletion: metav1.Now(), fieldError: crewkubev1alpha1.RunError{Code: string(phase), Detail: detail}})
	_ = g.cfg.Runs.SetPhase(ctx, name, "", phase, nil)
}

// runView is the answer of GET /v1/runs/{id}.
type runView struct {
	runRef
	Interface      string                                       `json:"interface"`
	Version        string                                       `json:"version"`
	Output         json.RawMessage                              `json:"output,omitempty"`
	Error          *crewkubev1alpha1.RunError                   `json:"error,omitempty"`
	Timeline       []crewkubev1alpha1.TimelineEntry             `json:"timeline,omitempty"`
	Approvals      map[string]crewkubev1alpha1.ToolCallApproval `json:"approvals,omitempty"`
	CreatedAt      metav1.Time                                  `json:"createdAt"`
	CompletionTime *metav1.Time                                 `json:"completionTime,omitempty"`
	Revision       string                                       `json:"revision,omitempty"`
}

// ownRun authenticates the caller and reads the run it names. Another caller's run, or another user's,
// is NotFound, like a run that does not exist.
func (g *Gate) ownRun(w http.ResponseWriter, r *http.Request, id string) *crewkubev1alpha1.AgentRun {
	run, _ := g.findRun(w, r, id, false)
	return run
}

// findRun is ownRun that, with approvers, also serves an approver of one of the run's waiting tool calls.
func (g *Gate) findRun(w http.ResponseWriter, r *http.Request, id string, approvers bool) (*crewkubev1alpha1.AgentRun, string) {
	subject, refused := g.authenticate(r)
	if refused != "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
		return nil, ""
	}
	notFound := func() (*crewkubev1alpha1.AgentRun, string) {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "unknown run")
		return nil, ""
	}
	if g.cfg.Runs == nil {
		return notFound()
	}
	run, err := g.cfg.Runs.Get(r.Context(), id)
	switch {
	case errors.Is(err, errRunNotFound):
		return notFound()
	case err != nil:
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
		return nil, ""
	}
	if run.Spec.Agent != g.cfg.Agent.Agent.Name {
		return notFound()
	}
	if approvers && len(g.waitingCalls(run, subject)) > 0 {
		return run, subject
	}
	user, _, _, _, refusedUser, _ := g.requestUser(r)
	if refusedUser != "" || run.Spec.Caller != subject || run.Spec.User != user {
		return notFound()
	}
	return run, subject
}

func phaseOf(run *crewkubev1alpha1.AgentRun) crewkubev1alpha1.RunPhase {
	if p := crewkubev1alpha1.RunPhase(run.Labels[RunLabelPhase]); p.Finished() {
		return p
	}
	if run.Status.Phase != "" {
		return run.Status.Phase
	}
	return crewkubev1alpha1.RunAccepted
}

func viewOf(run *crewkubev1alpha1.AgentRun) runView {
	v := runView{RunID: run.Name, Status: phaseOf(run), Interface: run.Spec.Interface,
		Version: run.Spec.Version, Error: run.Status.Error, Timeline: run.Status.Timeline,
		CreatedAt: run.CreationTimestamp, CompletionTime: run.Status.CompletionTime, Revision: run.Status.Revision,
		Approvals: run.Status.Approvals}
	if run.Status.Output != nil {
		v.Output = run.Status.Output.Raw
	}
	return v
}

// getRun serves GET /v1/runs/{id}: status, output or error, timeline, and approvals, also to an
// approver of a waiting call.
func (g *Gate) getRun(w http.ResponseWriter, r *http.Request) {
	if run, _ := g.findRun(w, r, r.PathValue("id"), true); run != nil {
		protocol.WriteJSON(w, http.StatusOK, viewOf(run))
	}
}

// maxListedRuns bounds GET /v1/runs: the newest runs of the agent that are read for their owner.
const maxListedRuns = 100

// listRuns serves GET /v1/runs: the caller's own runs of this agent (and user's, with a user context),
// newest first, among the agent's newest maxListedRuns; status and times only, no input or output.
func (g *Gate) listRuns(w http.ResponseWriter, r *http.Request) {
	subject, refused := g.authenticate(r)
	if refused != "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
		return
	}
	user, _, _, status, code, detail := g.requestUser(r)
	if code != "" {
		protocol.WriteProblem(w, status, code, detail)
		return
	}
	views := []runView{}
	if g.cfg.Runs != nil {
		metas, err := g.cfg.Runs.List(r.Context(), crewkubev1alpha1.RunLabelAgent+"="+g.cfg.Agent.Agent.Name)
		if err != nil {
			protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
			return
		}
		slices.SortFunc(metas, func(a, b RunMeta) int { return int(b.Created - a.Created) })
		for _, m := range metas[:min(len(metas), maxListedRuns)] {
			run, err := g.cfg.Runs.Get(r.Context(), m.Name)
			if err != nil || run.Spec.Caller != subject || run.Spec.User != user {
				continue
			}
			v := viewOf(run)
			v.Output, v.Timeline = nil, nil
			views = append(views, v)
		}
	}
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"runs": views})
}

// runEvents serves GET /v1/runs/{id}/events (0001 §6.1): the run's timeline as a stream, one timeline
// event per entry with its position as id, then one result event with the run's status and output or
// error. Last-Event-ID continues after that entry. Any replica serves it by watching the stored run.
func (g *Gate) runEvents(w http.ResponseWriter, r *http.Request) {
	first := g.ownRun(w, r, r.PathValue("id"))
	if first == nil {
		return
	}
	sent, _ := strconv.Atoi(r.Header.Get("Last-Event-ID"))
	sent = max(sent, 0)
	stream := &callerStream{w: w}
	emit := func(run *crewkubev1alpha1.AgentRun) bool {
		for ; sent < len(run.Status.Timeline); sent++ {
			b, _ := json.Marshal(run.Status.Timeline[sent])
			stream.event("timeline", strconv.Itoa(sent+1), b)
		}
		if !phaseOf(run).Finished() {
			stream.open() // the caller sees the stream begin before the run's next change
			return false
		}
		v := viewOf(run)
		v.Timeline = nil
		b, _ := json.Marshal(v)
		stream.event("result", "", b)
		return true
	}
	g.followRun(r.Context(), first.Name, emit)
}

// cancelRun serves POST /v1/runs/{id}:cancel, and :resume (resumeRun). A queued run is cancelled at once;
// a running one is stopped by the replica that runs it. A finished run stays as it is.
func (g *Gate) cancelRun(w http.ResponseWriter, r *http.Request) {
	op := r.PathValue("op")
	if id, ok := strings.CutSuffix(op, ":resume"); ok {
		g.resumeRun(w, r, id)
		return
	}
	if id, ok := strings.CutSuffix(op, ":approve"); ok {
		g.answerApproval(w, r, id, decisionApproved)
		return
	}
	if id, ok := strings.CutSuffix(op, ":reject"); ok {
		g.answerApproval(w, r, id, decisionRejected)
		return
	}
	id, ok := strings.CutSuffix(r.PathValue("op"), ":cancel")
	if !ok {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "unknown run operation")
		return
	}
	run := g.ownRun(w, r, id)
	if run == nil {
		return
	}
	ctx := r.Context()
	phase := phaseOf(run)
	switch {
	case phase.Finished():
	case phase == crewkubev1alpha1.RunAccepted &&
		g.cfg.Runs.SetPhase(ctx, id, run.ResourceVersion, crewkubev1alpha1.RunCancelled, nil) == nil:
		phase = crewkubev1alpha1.RunCancelled
		_ = g.cfg.Runs.PatchStatus(ctx, id, map[string]any{fieldPhase: phase, fieldCompletion: metav1.Now(),
			fieldError:    crewkubev1alpha1.RunError{Code: string(phase), Detail: "the caller cancelled the run"},
			fieldTimeline: []crewkubev1alpha1.TimelineEntry{{Time: metav1.Now(), Phase: phase}}})
	default: // running, or claimed meanwhile
		if err := g.cfg.Runs.RequestCancel(ctx, id); err != nil {
			protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
			return
		}
	}
	protocol.WriteJSON(w, http.StatusAccepted, runRef{RunID: id, Status: phase})
}
