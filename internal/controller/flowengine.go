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

package controller

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/flow"
)

// Limits of the built-in engine (0001 §3, Limits of the default engine).
const (
	maxFlowCalls     = 200
	maxFlowOutputs   = 256 << 10
	defaultRetention = 7 * 24 * time.Hour
	outputKey        = "output"
	flowKey          = "flow" // the Flow spec the run started with
	// stepKey prefixes the output of each ended step, read while the run goes on (step names have no '-').
	stepKey           = "step-"
	annotationCaller  = "crewkube.com/caller"
	reasonFlowMissing = "FlowNotFound"
	fieldDecision     = "decision"
)

// FlowEngine runs the FlowRuns of Flows with engine crewkube: a separate Deployment with leader
// election (0001 §3, Engines). Each pass replays the run from its memo, a Secret owned by the run that
// holds every call's run ID and result under the call's stable key, so a restarted engine goes on
// where it stopped and never repeats a finished call. Agents are called asynchronously with the
// call's key as idempotency key; services synchronously.
type FlowEngine struct {
	client.Client
	// APIReader reads the output Secrets uncached: the engine has no cluster-wide Secret access.
	APIReader client.Reader
	HTTP      *http.Client
	// Tokens returns a token of a Flow's ServiceAccount for an audience.
	Tokens func(ctx context.Context, namespace, serviceAccount, audience string) (string, error)
	// URL is the base address of a Service port, http://<name>.<namespace>.svc:<port> by default.
	URL func(namespace, name string, port int32) string
	Now func() time.Time
	// Poll is how often a running run's calls are read. Default 2s.
	Poll time.Duration
	// StepImage is the gate image, which runs each step of a Flow on Argo Workflows.
	StepImage string
}

// Reconcile runs one pass of a FlowRun.
func (e *FlowEngine) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var run crewkubev1beta1.FlowRun
	if err := e.Get(ctx, req.NamespacedName, &run); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	now := e.Now()
	var f crewkubev1beta1.Flow
	err := e.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Spec.Flow}, &f)
	if err != nil && !apierrors.IsNotFound(err) {
		return ctrl.Result{}, err
	}
	if run.Status.Phase.Finished() {
		keep := defaultRetention
		if err == nil && f.Spec.Retention != nil && f.Spec.Retention.Duration < keep {
			keep = f.Spec.Retention.Duration
		}
		if run.Status.CompletionTime == nil {
			return ctrl.Result{}, nil
		}
		if left := run.Status.CompletionTime.Add(keep).Sub(now); left > 0 {
			return ctrl.Result{RequeueAfter: left}, nil
		}
		return ctrl.Result{}, client.IgnoreNotFound(e.Delete(ctx, &run))
	}
	status := run.Status.DeepCopy()
	if apierrors.IsNotFound(err) {
		e.finish(status, crewkubev1beta1.FlowRunFailed, reasonFlowMissing+": Flow "+run.Spec.Flow+" does not exist", now)
		return ctrl.Result{}, e.writeStatus(ctx, &run, status)
	}
	if status.StartTime == nil {
		if ready := findCondition(f.Status.Conditions, condReady); ready == nil || ready.Status != metav1.ConditionTrue ||
			ready.ObservedGeneration != f.Generation {
			status.Phase = crewkubev1beta1.FlowRunPending
			return ctrl.Result{RequeueAfter: 10 * time.Second}, e.writeStatus(ctx, &run, status)
		}
		status.StartTime = &metav1.Time{Time: now}
	}
	if engineOf(&f) == crewkubev1beta1.EngineArgo {
		return e.argo(ctx, &f, &run, status, now)
	}

	memo, err := e.loadMemo(ctx, &run)
	if err != nil {
		return ctrl.Result{}, err
	}
	if err := pinFlow(&f, memo, status); err != nil {
		return ctrl.Result{}, err
	}
	c := &engineCaller{engine: e, run: &run, flow: &f, memo: memo, now: now}
	wait := e.pass(ctx, c, &f, &run, status, now)
	if c.err != nil {
		return ctrl.Result{}, c.err
	}
	if c.tooMany && !status.Phase.Finished() {
		e.finish(status, crewkubev1beta1.FlowRunFailed, fmt.Sprintf("TooManyCalls: a run makes at most %d calls", maxFlowCalls), now)
	}
	if memo.size() > maxFlowOutputs && !status.Phase.Finished() {
		e.finish(status, crewkubev1beta1.FlowRunFailed, fmt.Sprintf("OutputTooLarge: step outputs exceed %d KiB", maxFlowOutputs>>10), now)
		delete(memo.data, outputKey)
	}
	status.Calls = int32(memo.calls())
	status.Outputs = memoName(&run)
	if err := e.saveMemo(ctx, &run, memo); err != nil {
		return ctrl.Result{}, err
	}
	if err := e.writeStatus(ctx, &run, status); err != nil {
		return ctrl.Result{}, err
	}
	switch status.Phase {
	case crewkubev1beta1.FlowRunRunning:
		return ctrl.Result{RequeueAfter: e.Poll}, nil
	case crewkubev1beta1.FlowRunAwaitingApproval:
		return ctrl.Result{RequeueAfter: wait}, nil // an approval wakes the run earlier: it changes the FlowRun
	default:
		return ctrl.Result{RequeueAfter: time.Second}, nil // the retention check
	}
}

// pass replays every step whose dependencies have ended and sets the run's phase. It answers how long
// until the nearest approval times out.
func (e *FlowEngine) pass(ctx context.Context, c *engineCaller, f *crewkubev1beta1.Flow, run *crewkubev1beta1.FlowRun,
	status *crewkubev1beta1.FlowRunStatus, now time.Time) time.Duration {
	var input any = map[string]any{}
	if run.Spec.Input != nil {
		_ = json.Unmarshal(run.Spec.Input.Raw, &input)
	}
	stepVars := map[string]any{}
	vars := map[string]any{flow.VarFlow: map[string]any{"input": input}, flow.VarSteps: stepVars}
	prev := map[string]crewkubev1beta1.FlowStepStatus{}
	for _, s := range status.Steps {
		prev[s.Name] = s
	}
	byName := map[string]*crewkubev1beta1.FlowStepStatus{}
	steps := make([]crewkubev1beta1.FlowStepStatus, len(f.Spec.Steps))
	order, _ := flow.Order(f.Spec.Steps) // checked by the Flow's Ready condition
	wait, failure := retentionOf(f), ""
	for _, i := range order {
		s := &f.Spec.Steps[i]
		ss := prev[s.Name]
		ss.Name = s.Name
		if ss.Phase == "" {
			ss.Phase = crewkubev1beta1.StepPending
		}
		steps[i] = ss
		byName[s.Name] = &steps[i]
		stepVars[s.Name] = map[string]any{"output": nil, "outputs": nil, "errors": nil}
		ready := true
		for _, d := range s.DependsOn {
			if p := byName[d].Phase; !p.Ended() || p == crewkubev1beta1.StepFailed {
				ready = false
			}
		}
		if !ready || failure != "" && !ss.Phase.Ended() {
			continue
		}
		var o flow.Outcome
		if s.Approval != nil {
			o = e.approval(s, run, &steps[i], vars, now, f)
			if o.Phase == crewkubev1beta1.StepAwaitingApproval {
				wait = min(wait, approvalTimeout(s, f)-now.Sub(startOf(&steps[i], now)))
			}
		} else {
			var err error
			if o, err = flow.Step(ctx, c, s, vars); err != nil {
				c.err = err
				return 0
			}
		}
		o.Runs = c.memo.runs(s.Name)
		applyOutcome(&steps[i], o, now)
		c.memo.keepStepOutput(s.Name, o)
		stepVars[s.Name] = o.Vars()
		if o.Phase == crewkubev1beta1.StepFailed && failure == "" {
			failure = fmt.Sprintf("step %s: %s: %s", s.Name, o.Reason, o.Message)
		}
	}
	status.Steps = steps
	switch {
	case failure != "":
		e.finish(status, crewkubev1beta1.FlowRunFailed, failure, now)
	case allEnded(steps):
		output, err := runOutput(f, vars, stepVars)
		if err != nil {
			e.finish(status, crewkubev1beta1.FlowRunFailed, "output: "+err.Error(), now)
			break
		}
		c.memo.data[outputKey] = output
		c.memo.dirty = true
		e.finish(status, crewkubev1beta1.FlowRunSucceeded, "", now)
	case anyPhase(steps, crewkubev1beta1.StepRunning) || !anyPhase(steps, crewkubev1beta1.StepAwaitingApproval):
		status.Phase = crewkubev1beta1.FlowRunRunning
	default:
		status.Phase = crewkubev1beta1.FlowRunAwaitingApproval
	}
	return max(wait, time.Second)
}

// approval decides an approval step from the run's approvals; the webhook checked who gave them.
func (e *FlowEngine) approval(s *crewkubev1beta1.FlowStep, run *crewkubev1beta1.FlowRun,
	ss *crewkubev1beta1.FlowStepStatus, vars map[string]any, now time.Time, f *crewkubev1beta1.Flow) flow.Outcome {
	ok, err := flow.When(s, vars)
	switch {
	case err != nil:
		return flow.Outcome{Phase: crewkubev1beta1.StepFailed, Reason: flow.ReasonInvalidExpression, Message: "when: " + err.Error()}
	case !ok:
		return flow.Outcome{Phase: crewkubev1beta1.StepSkipped}
	}
	for _, a := range run.Spec.Approvals {
		if a.Step != s.Name {
			continue
		}
		ss.ApprovedBy = a.User
		output := map[string]any{fieldDecision: string(a.Decision), "user": a.User, "reason": a.Reason}
		if a.Decision == crewkubev1beta1.Reject {
			return flow.Outcome{Phase: crewkubev1beta1.StepFailed, Output: output, Reason: "Rejected",
				Message: "rejected by " + a.User + ": " + a.Reason}
		}
		return flow.Outcome{Phase: crewkubev1beta1.StepSucceeded, Output: output}
	}
	if now.Sub(startOf(ss, now)) >= approvalTimeout(s, f) {
		return flow.Outcome{Phase: crewkubev1beta1.StepFailed, Reason: "ApprovalTimeout", Message: "nobody decided in time"}
	}
	return flow.Outcome{Phase: crewkubev1beta1.StepAwaitingApproval}
}

func approvalTimeout(s *crewkubev1beta1.FlowStep, f *crewkubev1beta1.Flow) time.Duration {
	if s.Approval.Timeout != nil {
		return s.Approval.Timeout.Duration
	}
	return retentionOf(f)
}

func retentionOf(f *crewkubev1beta1.Flow) time.Duration {
	if f.Spec.Retention != nil && f.Spec.Retention.Duration < defaultRetention {
		return f.Spec.Retention.Duration
	}
	return defaultRetention
}

func startOf(ss *crewkubev1beta1.FlowStepStatus, now time.Time) time.Time {
	if ss.StartTime != nil {
		return ss.StartTime.Time
	}
	return now
}

// runOutput is the run's output: the Flow's output template, or the last step's output.
func runOutput(f *crewkubev1beta1.Flow, vars, stepVars map[string]any) ([]byte, error) {
	if f.Spec.Output != nil {
		return flow.Input(f.Spec.Output.Raw, vars)
	}
	last := stepVars[f.Spec.Steps[len(f.Spec.Steps)-1].Name].(map[string]any)
	if outputs, _ := last["outputs"].([]any); outputs != nil {
		return json.Marshal(outputs)
	}
	return json.Marshal(last["output"])
}

func applyOutcome(ss *crewkubev1beta1.FlowStepStatus, o flow.Outcome, now time.Time) {
	ss.Phase, ss.Case, ss.Items, ss.Attempts, ss.Accepted = o.Phase, o.Case, o.Items, o.Attempts, o.Accepted
	ss.Revisions, ss.Runs, ss.Reason, ss.Message = o.Revisions, o.Runs, o.Reason, o.Message
	if ss.StartTime == nil && o.Phase != crewkubev1beta1.StepSkipped && o.Phase != crewkubev1beta1.StepPending {
		ss.StartTime = &metav1.Time{Time: now}
	}
	if ss.CompletionTime == nil && o.Phase.Ended() {
		ss.CompletionTime = &metav1.Time{Time: now}
	}
}

func allEnded(steps []crewkubev1beta1.FlowStepStatus) bool {
	for _, s := range steps {
		if !s.Phase.Ended() {
			return false
		}
	}
	return true
}

func anyPhase(steps []crewkubev1beta1.FlowStepStatus, p crewkubev1beta1.StepPhase) bool {
	for _, s := range steps {
		if s.Phase == p {
			return true
		}
	}
	return false
}

func (e *FlowEngine) finish(status *crewkubev1beta1.FlowRunStatus, phase crewkubev1beta1.FlowRunPhase, msg string, now time.Time) {
	status.Phase, status.Error = phase, msg
	if status.CompletionTime == nil {
		status.CompletionTime = &metav1.Time{Time: now}
	}
}

func (e *FlowEngine) writeStatus(ctx context.Context, run *crewkubev1beta1.FlowRun, status *crewkubev1beta1.FlowRunStatus) error {
	if equality.Semantic.DeepEqual(&run.Status, status) {
		return nil
	}
	run.Status = *status
	return client.IgnoreNotFound(e.Status().Update(ctx, run))
}

func findCondition(conds []metav1.Condition, t string) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == t {
			return &conds[i]
		}
	}
	return nil
}

// memo is a run's Secret: one entry per call key, and the run's output.
type memo struct {
	data   map[string][]byte
	secret *corev1.Secret // as read; nil before the first save
	dirty  bool
}

// memoEntry is one call: its run ID once an agent accepted it, when it started, and how it ended.
type memoEntry struct {
	RunID   string                       `json:"runId,omitempty"`
	Run     *crewkubev1beta1.FlowStepRun `json:"run,omitempty"`
	Started time.Time                    `json:"started"`
	Result  *flow.Result                 `json:"result,omitempty"`
}

func (m *memo) get(key string) (memoEntry, bool) {
	var e memoEntry
	raw, ok := m.data[key]
	if !ok || json.Unmarshal(raw, &e) != nil {
		return e, false
	}
	return e, true
}

func (m *memo) set(key string, e memoEntry) {
	raw, _ := json.Marshal(e)
	m.data[key] = raw
	m.dirty = true
}

func (m *memo) calls() int {
	n := 0
	for k := range m.data {
		if k != outputKey && k != flowKey && !strings.HasPrefix(k, stepKey) {
			n++
		}
	}
	return n
}

// size counts the calls' results and the run's output, not the Flow kept with them nor the steps'
// outputs, which repeat the results of their calls.
func (m *memo) size() int {
	n := 0
	for k, v := range m.data {
		if k != flowKey && !strings.HasPrefix(k, stepKey) {
			n += len(v)
		}
	}
	return n
}

// runs lists the agent runs a step's calls started, oldest first. Call keys start with the step's name
// and a dot.
func (m *memo) runs(step string) []crewkubev1beta1.FlowStepRun {
	type started struct {
		at  time.Time
		key string
		run crewkubev1beta1.FlowStepRun
	}
	var all []started
	for k := range m.data {
		if e, ok := m.get(k); ok && e.Run != nil && strings.HasPrefix(k, step+".") {
			all = append(all, started{e.Started, k, *e.Run})
		}
	}
	slices.SortFunc(all, func(a, b started) int { return cmp.Or(a.at.Compare(b.at), cmp.Compare(a.key, b.key)) })
	if len(all) == 0 {
		return nil // as the status reads back, so an unchanged pass writes nothing
	}
	runs := make([]crewkubev1beta1.FlowStepRun, 0, len(all))
	for _, s := range all {
		runs = append(runs, s.run)
	}
	return runs
}

// stepOutput is what GET answers for a step that succeeded, as CEL reads it.
type stepOutput struct {
	Output  any   `json:"output,omitempty"`
	Outputs []any `json:"outputs,omitempty"`
	Errors  []any `json:"errors,omitempty"`
}

// keepStepOutput stores a succeeded step's output, so callers read it while the run goes on.
func (m *memo) keepStepOutput(step string, o flow.Outcome) {
	if o.Phase != crewkubev1beta1.StepSucceeded {
		return
	}
	b, err := json.Marshal(stepOutput{o.Output, o.Outputs, o.Errors})
	if err != nil || bytes.Equal(m.data[stepKey+step], b) {
		return
	}
	m.data[stepKey+step], m.dirty = b, true
}

// pinFlow keeps a run on the Flow it started with: the first pass stores the spec with the run's
// outputs; later passes use it once the Flow has changed.
func pinFlow(f *crewkubev1beta1.Flow, m *memo, status *crewkubev1beta1.FlowRunStatus) error {
	raw, ok := m.data[flowKey]
	if !ok {
		b, err := json.Marshal(f.Spec)
		if err != nil {
			return err
		}
		m.data[flowKey], m.dirty, status.FlowGeneration = b, true, f.Generation
		return nil
	}
	if f.Generation == status.FlowGeneration {
		return nil
	}
	var spec crewkubev1beta1.FlowSpec
	if err := json.Unmarshal(raw, &spec); err != nil {
		return fmt.Errorf("the Flow kept with run outputs is unreadable: %w", err)
	}
	f.Spec = spec
	return nil
}

func memoName(run *crewkubev1beta1.FlowRun) string { return run.Name + "-outputs" }

func (e *FlowEngine) loadMemo(ctx context.Context, run *crewkubev1beta1.FlowRun) (*memo, error) {
	var s corev1.Secret
	err := e.APIReader.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: memoName(run)}, &s)
	switch {
	case apierrors.IsNotFound(err):
		return &memo{data: map[string][]byte{}}, nil
	case err != nil:
		return nil, err
	}
	if s.Data == nil {
		s.Data = map[string][]byte{}
	}
	return &memo{data: s.Data, secret: &s}, nil
}

// saveMemo writes the memo before the status, so a recorded step always has its outputs.
func (e *FlowEngine) saveMemo(ctx context.Context, run *crewkubev1beta1.FlowRun, m *memo) error {
	if !m.dirty {
		return nil
	}
	if m.secret != nil {
		m.secret.Data = m.data
		return e.Update(ctx, m.secret)
	}
	s := &corev1.Secret{Namespace: run.Namespace, Name: memoName(run),
		Labels: map[string]string{labelManagedBy: managedBy, labelFlow: run.Spec.Flow}, Data: m.data}
	if err := controllerutil.SetControllerReference(run, s, e.Scheme()); err != nil {
		return err
	}
	return e.Create(ctx, s)
}

// engineCaller makes a run's calls through its memo.
type engineCaller struct {
	engine  *FlowEngine
	run     *crewkubev1beta1.FlowRun
	flow    *crewkubev1beta1.Flow
	memo    *memo
	now     time.Time
	tooMany bool
	err     error
}

// Do answers a call from the memo, or starts or follows it.
func (c *engineCaller) Do(ctx context.Context, call flow.Call, start bool) (*flow.Result, bool, error) {
	m, ok := c.memo.get(call.Key)
	switch {
	case ok && m.Result != nil:
		return m.Result, true, nil
	case !ok && !start:
		return nil, false, nil
	case !ok && c.memo.calls() >= maxFlowCalls:
		c.tooMany = true
		return nil, false, nil
	case !ok:
		m.Started = c.now
	}
	ep, err := c.endpoint(ctx, call.Target)
	if err != nil {
		return nil, false, err
	}
	key := string(c.run.UID) + "/" + call.Key
	var res *flow.Result
	if call.Target.Service != "" {
		res = flow.CallService(ctx, c.engine.HTTP, ep, call, key)
	} else {
		res = c.agent(ctx, ep, call, key, &m)
	}
	if res == nil && c.now.Sub(m.Started) > call.Timeout {
		res = flow.TimedOut(call)
		if m.RunID != "" {
			flow.CancelAgentRun(ctx, c.engine.HTTP, ep, m.RunID)
		}
	}
	m.Result = res
	c.memo.set(call.Key, m)
	return res, true, nil
}

// agent starts the call as an async run, or reads the run it started. A refused start that may pass
// later (overload, a starting agent) is tried again on the next pass, until the call's timeout.
func (c *engineCaller) agent(ctx context.Context, ep flow.Endpoint, call flow.Call, key string, m *memoEntry) *flow.Result {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if m.RunID == "" {
		id, res, err := flow.StartAgent(ctx, c.engine.HTTP, ep, call, key)
		if err != nil {
			return nil // unreachable or restarting agents are tried again
		}
		m.RunID = id
		if id != "" {
			r := flow.RunOf(call.Target, id)
			m.Run = &r
		}
		return res
	}
	if m.Run == nil { // runs started before 0.7 have none
		r := flow.RunOf(call.Target, m.RunID)
		m.Run = &r
	}
	res, _ := flow.ReadAgentRun(ctx, c.engine.HTTP, ep, m.RunID) // read again on the next pass, until the timeout
	return res
}

// endpoint is where and how the engine calls a target: the Flow's token for its audience, and the run's
// user if the target trusts the Flow with it.
func (c *engineCaller) endpoint(ctx context.Context, t crewkubev1beta1.StepTarget) (flow.Endpoint, error) {
	ns := c.run.Namespace
	ep, audience, err := c.engine.target(ctx, c.flow, c.run, t)
	if err != nil {
		return ep, err
	}
	ep.Token, err = c.engine.Tokens(ctx, ns, flowServiceAccount(c.flow.Name), audience)
	return ep, err
}

// target resolves a step target: its URL, audience, and whether the run's user goes with the calls.
func (e *FlowEngine) target(ctx context.Context, f *crewkubev1beta1.Flow, run *crewkubev1beta1.FlowRun,
	t crewkubev1beta1.StepTarget) (flow.Endpoint, string, error) {
	ns := run.Namespace
	host, port, audience := t.Agent, int32(80), "crewkube.com/"+ns
	if t.Service != "" {
		host, audience = t.Service, "crewkube.com/"+ns+"/"+t.Service
		p, err := e.port(ctx, ns, t)
		if err != nil {
			return flow.Endpoint{}, "", err
		}
		port = p
	}
	ep := flow.Endpoint{URL: e.URL(ns, host, port)}
	if run.Spec.User != nil && e.trustsUser(ctx, f, ns, t) {
		ep.User = run.Spec.User
	}
	return ep, audience, nil
}

// trustsUser says whether an agent target accepts the run's user from the Flow: its allowedCallers
// entry for the Flow has assertsUser. A gate refuses a user context from any other caller, so the run's
// user goes only where it is trusted; services always get it, as from a gate (0001 §7.3).
func (e *FlowEngine) trustsUser(ctx context.Context, f *crewkubev1beta1.Flow, ns string, t crewkubev1beta1.StepTarget) bool {
	if t.Agent == "" {
		return true
	}
	var a crewkubev1beta1.Agent
	if e.Get(ctx, client.ObjectKey{Namespace: ns, Name: t.Agent}, &a) != nil {
		return false
	}
	for _, in := range interfacesOf(&a.Spec) {
		if in.Name == cmp.Or(t.Interface, defaultInterface) && in.Version == cmp.Or(t.Version, "v1") {
			return slices.ContainsFunc(in.AllowedCallers, func(cl crewkubev1beta1.Caller) bool {
				return cl.Flow == f.Name && cl.AssertsUser
			})
		}
	}
	return false
}

// port resolves a named Service port.
func (e *FlowEngine) port(ctx context.Context, ns string, t crewkubev1beta1.StepTarget) (int32, error) {
	if t.Port == nil {
		return 80, nil
	}
	if n, err := strconv.Atoi(t.Port.String()); err == nil {
		return int32(n), nil
	}
	var svc corev1.Service
	if err := e.APIReader.Get(ctx, client.ObjectKey{Namespace: ns, Name: t.Service}, &svc); err != nil {
		return 0, err
	}
	for _, p := range svc.Spec.Ports {
		if p.Name == t.Port.String() {
			return p.Port, nil
		}
	}
	return 0, fmt.Errorf("service %s has no port %s", t.Service, t.Port.String())
}

// TokenSource mints tokens of Flow ServiceAccounts with the TokenRequest API and keeps each until it
// has ten minutes left.
func TokenSource(c client.Client) func(ctx context.Context, namespace, serviceAccount, audience string) (string, error) {
	var mu sync.Mutex
	type cached struct {
		token   string
		expires time.Time
	}
	cache := map[string]cached{}
	return func(ctx context.Context, namespace, serviceAccount, audience string) (string, error) {
		key := namespace + "/" + serviceAccount + "/" + audience
		mu.Lock()
		hit, ok := cache[key]
		mu.Unlock()
		if ok && time.Until(hit.expires) > 10*time.Minute {
			return hit.token, nil
		}
		sa := &corev1.ServiceAccount{Namespace: namespace, Name: serviceAccount}
		tr := &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{
			Audiences: []string{audience}, ExpirationSeconds: new(int64(3600))}}
		if err := c.SubResource("token").Create(ctx, sa, tr); err != nil {
			return "", err
		}
		mu.Lock()
		cache[key] = cached{token: tr.Status.Token, expires: tr.Status.ExpirationTimestamp.Time}
		mu.Unlock()
		return tr.Status.Token, nil
	}
}

// ServiceURL is the in-cluster address of a Service port.
func ServiceURL(namespace, name string, port int32) string {
	if port == 80 {
		return "http://" + name + "." + namespace + ".svc"
	}
	return "http://" + name + "." + namespace + ".svc:" + strconv.Itoa(int(port))
}

// SetupWithManager runs FlowRuns, several at once: a service step holds its worker for its call.
func (e *FlowEngine) SetupWithManager(mgr ctrl.Manager) error {
	if e.Now == nil {
		e.Now = time.Now
	}
	if e.Poll == 0 {
		e.Poll = 2 * time.Second
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1beta1.FlowRun{}).
		WithOptions(controller.Options{MaxConcurrentReconciles: 8}).
		Named("flowengine").
		Complete(e)
}
