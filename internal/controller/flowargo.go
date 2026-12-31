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
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/flow"
)

// argoWorkflow is Argo Workflows' Workflow kind; CrewKube reads and writes it unstructured, so Argo is
// no dependency and stays optional.
var argoWorkflow = schema.GroupVersionKind{Group: "argoproj.io", Version: "v1alpha1", Kind: "Workflow"}

const (
	argoResult    = "result"
	argoTokensDir = "/var/run/crewkube/tokens"
	argoOutcome   = "/out/result.json"
	argoSucceeded = "Succeeded"
	argoFailed    = "Failed"

	keyName    = "name"
	keyPath    = "path"
	keyOutputs = "outputs"

	annotationFlowSpec = "crewkube.com/flow-spec"
	keySpec            = "spec"
	keyValue           = "value"
	keyParameters      = "parameters"
)

// argo runs a FlowRun on Argo Workflows (0005 §2.4): it creates the run's Workflow once, mirrors its
// nodes into the run's status, and decides approval steps, which are suspend nodes, from the run's
// approvals. Each other step is a Pod running the gate image in step mode.
func (e *FlowEngine) argo(ctx context.Context, f *crewkubev1beta1.Flow, run *crewkubev1beta1.FlowRun,
	status *crewkubev1beta1.FlowRunStatus, now time.Time) (ctrl.Result, error) {
	wf := &unstructured.Unstructured{}
	wf.SetGroupVersionKind(argoWorkflow)
	err := e.APIReader.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Name}, wf)
	if apierrors.IsNotFound(err) {
		if wf, err = e.argoWorkflow(ctx, f, run); err != nil {
			return ctrl.Result{}, err
		}
		spec, err := json.Marshal(f.Spec)
		if err != nil {
			return ctrl.Result{}, err
		}
		wf.SetAnnotations(map[string]string{annotationFlowSpec: string(spec)}) // the Flow this run keeps
		if err := e.Create(ctx, wf); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, err
		}
		status.Phase, status.FlowGeneration = crewkubev1beta1.FlowRunRunning, f.Generation
		return ctrl.Result{RequeueAfter: e.Poll}, e.writeStatus(ctx, run, status)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if raw, ok := wf.GetAnnotations()[annotationFlowSpec]; ok && f.Generation != status.FlowGeneration {
		var spec crewkubev1beta1.FlowSpec
		if err := json.Unmarshal([]byte(raw), &spec); err != nil {
			return ctrl.Result{}, fmt.Errorf("the Flow kept on Workflow %s is unreadable: %w", wf.GetName(), err)
		}
		f.Spec = spec
	}

	steps, outcomes, changed, waiting, wait := e.mirror(f, run, status, wf, now)
	if changed {
		if err := e.Update(ctx, wf); err != nil {
			return ctrl.Result{}, err // a conflict with Argo's own update: decide again on the next pass
		}
	}
	status.Steps = steps
	status.Outputs = memoName(run)
	m, err := e.argoStepOutputs(ctx, run, outcomes)
	if err != nil {
		return ctrl.Result{}, err
	}
	load := func() error {
		if m == nil {
			m, err = e.loadMemo(ctx, run)
		}
		return err
	}

	phase, _, _ := unstructured.NestedString(wf.Object, "status", "phase")
	msg, _, _ := unstructured.NestedString(wf.Object, "status", "message")
	switch phase {
	case argoSucceeded:
		output, err := runOutput(f, flow.Vars(inputOf(run), outcomes), varsOf(outcomes))
		if err != nil {
			e.finish(status, crewkubev1beta1.FlowRunFailed, "output: "+err.Error(), now)
			break
		}
		if err := load(); err != nil {
			return ctrl.Result{}, err
		}
		m.data[outputKey], m.dirty = output, true
		e.finish(status, crewkubev1beta1.FlowRunSucceeded, "", now)
	case argoFailed, "Error":
		failure := "Argo Workflow " + strings.ToLower(phase) + ": " + msg
		for _, ss := range steps {
			if ss.Phase == crewkubev1beta1.StepFailed {
				failure = fmt.Sprintf("step %s: %s: %s", ss.Name, ss.Reason, ss.Message)
				break
			}
		}
		e.finish(status, crewkubev1beta1.FlowRunFailed, failure, now)
	default:
		status.Phase = crewkubev1beta1.FlowRunRunning
		if waiting && !anyPhase(steps, crewkubev1beta1.StepRunning) {
			status.Phase = crewkubev1beta1.FlowRunAwaitingApproval
		}
	}
	if m != nil {
		if err := e.saveMemo(ctx, run, m); err != nil { // before the status, as on the built-in engine
			return ctrl.Result{}, err
		}
	}
	if err := e.writeStatus(ctx, run, status); err != nil {
		return ctrl.Result{}, err
	}
	switch {
	case status.Phase.Finished():
		return ctrl.Result{RequeueAfter: time.Second}, nil // the retention check
	case status.Phase == crewkubev1beta1.FlowRunAwaitingApproval:
		return ctrl.Result{RequeueAfter: max(wait, time.Second)}, nil
	default:
		return ctrl.Result{RequeueAfter: e.Poll}, nil // the engine does not watch Workflows: Argo is optional
	}
}

// argoStepOutputs keeps the output of each step that succeeded since the last pass in the memo, which
// it reads only then; nil when there is none.
func (e *FlowEngine) argoStepOutputs(ctx context.Context, run *crewkubev1beta1.FlowRun,
	outcomes map[string]flow.Outcome) (*memo, error) {
	before := map[string]crewkubev1beta1.StepPhase{}
	for _, ss := range run.Status.Steps {
		before[ss.Name] = ss.Phase
	}
	var m *memo
	for name, o := range outcomes {
		if o.Phase != crewkubev1beta1.StepSucceeded || before[name] == crewkubev1beta1.StepSucceeded {
			continue
		}
		if m == nil {
			var err error
			if m, err = e.loadMemo(ctx, run); err != nil {
				return nil, err
			}
		}
		m.keepStepOutput(name, o)
	}
	return m, nil
}

// mirror reads the Workflow's nodes into the run's steps, and decides approval steps waiting at a
// suspend node; changed says whether it decided one, which the caller writes back to the Workflow.
func (e *FlowEngine) mirror(f *crewkubev1beta1.Flow, run *crewkubev1beta1.FlowRun, status *crewkubev1beta1.FlowRunStatus,
	wf *unstructured.Unstructured, now time.Time) (steps []crewkubev1beta1.FlowStepStatus, outcomes map[string]flow.Outcome,
	changed, waiting bool, wait time.Duration) {
	nodes := argoNodes(wf)
	prev := map[string]crewkubev1beta1.FlowStepStatus{}
	for _, s := range status.Steps {
		prev[s.Name] = s
	}
	outcomes = map[string]flow.Outcome{}
	steps = make([]crewkubev1beta1.FlowStepStatus, len(f.Spec.Steps))
	order, _ := flow.Order(f.Spec.Steps)
	wait = retentionOf(f)
	for _, i := range order {
		s := &f.Spec.Steps[i]
		ss := prev[s.Name]
		ss.Name = s.Name
		if ss.Phase == "" {
			ss.Phase = crewkubev1beta1.StepPending
		}
		n, ok := nodes[s.Name]
		if ok && ss.StartTime == nil && n.started != nil {
			ss.StartTime = n.started
		}
		var o flow.Outcome
		switch {
		case !ok || n.phase == "Omitted" || n.phase == "Skipped": // not reached, or after a failure
			o.Phase = crewkubev1beta1.StepPending
		case n.kind == "Suspend" && (n.phase == "Running" || n.phase == "Pending"):
			o = e.approval(s, run, &ss, flow.Vars(inputOf(run), outcomes), now, f)
			switch o.Phase {
			case crewkubev1beta1.StepAwaitingApproval:
				waiting = true
				wait = min(wait, approvalTimeout(s, f)-now.Sub(startOf(&ss, now)))
			default:
				setArgoNode(wf, n.id, o, now)
				changed = true
			}
		case n.phase == "Pending" || n.phase == "Running":
			o.Phase = crewkubev1beta1.StepRunning
		default: // Succeeded, Failed, Error
			if err := json.Unmarshal([]byte(n.result), &o); err != nil || o.Phase == "" {
				o = flow.Outcome{Phase: crewkubev1beta1.StepFailed, Reason: flow.ReasonCallFailed, Message: n.message}
			}
		}
		applyOutcome(&ss, o, now)
		if o.Phase.Ended() && n.finished != nil && ss.CompletionTime != nil {
			ss.CompletionTime = n.finished
		}
		steps[i] = ss
		outcomes[s.Name] = o
	}
	return steps, outcomes, changed, waiting, wait
}

func inputOf(run *crewkubev1beta1.FlowRun) json.RawMessage {
	if run.Spec.Input == nil {
		return nil
	}
	return run.Spec.Input.Raw
}

func varsOf(outcomes map[string]flow.Outcome) map[string]any {
	steps := map[string]any{}
	for name, o := range outcomes {
		steps[name] = o.Vars()
	}
	return steps
}

// argoNode is what the engine reads of a Workflow node.
type argoNode struct {
	id, kind, phase, message, result string
	started, finished                *metav1.Time
}

// argoNodes maps the Workflow's DAG tasks, named as the Flow's steps, to their nodes.
func argoNodes(wf *unstructured.Unstructured) map[string]argoNode {
	raw, _, _ := unstructured.NestedMap(wf.Object, "status", "nodes")
	nodes := map[string]argoNode{}
	for id, v := range raw {
		m, ok := v.(map[string]any)
		if !ok || m["type"] == "DAG" {
			continue
		}
		n := argoNode{id: id}
		name, _ := m["displayName"].(string)
		n.kind, _ = m["type"].(string)
		n.phase, _ = m["phase"].(string)
		n.message, _ = m["message"].(string)
		n.started, n.finished = argoTime(m["startedAt"]), argoTime(m["finishedAt"])
		params, _, _ := unstructured.NestedSlice(m, keyOutputs, keyParameters)
		for _, p := range params {
			if pm, ok := p.(map[string]any); ok && pm["name"] == argoResult {
				n.result, _ = pm["value"].(string)
			}
		}
		nodes[name] = n
	}
	return nodes
}

func argoTime(v any) *metav1.Time {
	s, _ := v.(string)
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	return &metav1.Time{Time: t}
}

// setArgoNode decides a suspend node, as argo resume and argo node set do: its outcome is its output
// parameter; a skipped or approved step succeeds, a rejected or timed-out one fails the Workflow.
func setArgoNode(wf *unstructured.Unstructured, id string, o flow.Outcome, now time.Time) {
	b, _ := json.Marshal(o)
	phase, msg := argoSucceeded, ""
	if o.Phase == crewkubev1beta1.StepFailed {
		phase, msg = argoFailed, o.Reason+": "+o.Message
	}
	path := []string{"status", "nodes", id}
	_ = unstructured.SetNestedField(wf.Object, phase, append(path, "phase")...)
	_ = unstructured.SetNestedField(wf.Object, msg, append(path, "message")...)
	_ = unstructured.SetNestedField(wf.Object, now.UTC().Format(time.RFC3339), append(path, "finishedAt")...)
	_ = unstructured.SetNestedSlice(wf.Object, []any{map[string]any{keyName: argoResult, keyValue: string(b)}},
		append(path, keyOutputs, keyParameters)...)
}

// argoWorkflow renders the run's Workflow: one DAG task per step, depending as the steps do. A call or
// route step runs the gate image in step mode with the step's configuration, the outcomes of every
// earlier step it may read, and the Flow's tokens for its targets' audiences, projected into the Pod.
func (e *FlowEngine) argoWorkflow(ctx context.Context, f *crewkubev1beta1.Flow,
	run *crewkubev1beta1.FlowRun) (*unstructured.Unstructured, error) {
	audiences := map[string]string{} // audience -> token file
	var sources []any
	tokenFile := func(audience string) string {
		if p, ok := audiences[audience]; ok {
			return p
		}
		p := fmt.Sprintf("t%d", len(audiences))
		audiences[audience] = argoTokensDir + "/" + p
		sources = append(sources, map[string]any{"serviceAccountToken": map[string]any{
			"audience": audience, keyPath: p, "expirationSeconds": int64(3600)}})
		return audiences[audience]
	}
	byName := map[string]*crewkubev1beta1.FlowStep{}
	for i := range f.Spec.Steps {
		byName[f.Spec.Steps[i].Name] = &f.Spec.Steps[i]
	}
	tasks, templates := []any{}, []any{}
	for i := range f.Spec.Steps {
		s := &f.Spec.Steps[i]
		task := map[string]any{keyName: s.Name, "template": s.Name}
		if len(s.DependsOn) > 0 {
			task["depends"] = strings.Join(s.DependsOn, " && ")
		}
		if s.Approval != nil {
			tasks = append(tasks, task)
			templates = append(templates, map[string]any{keyName: s.Name, "suspend": map[string]any{},
				keyOutputs: map[string]any{keyParameters: []any{map[string]any{keyName: argoResult,
					"valueFrom": map[string]any{"supplied": map[string]any{}}}}}})
			continue
		}
		cfg := flow.StepConfig{Step: *s, Run: string(run.UID), Input: inputOf(run), Needs: ancestors(s, byName),
			MaxCalls: maxFlowCalls}
		for _, t := range flow.Targets(s) {
			ep, audience, err := e.target(ctx, f, run, t)
			if err != nil {
				return nil, err
			}
			cfg.Targets = append(cfg.Targets, flow.TargetEndpoint{Target: t, Endpoint: ep, TokenFile: tokenFile(audience)})
		}
		b, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		// base64: Argo replaces {{...}} anywhere in a template, and inputs or expressions may contain it.
		env := []any{map[string]any{keyName: "CREWKUBE_FLOW_STEP", keyValue: base64.StdEncoding.EncodeToString(b)}}
		var params, inputs []any
		for _, n := range cfg.Needs {
			params = append(params, map[string]any{keyName: n, keyValue: "{{tasks." + n + ".outputs.parameters." + argoResult + "}}"})
			inputs = append(inputs, map[string]any{keyName: n})
			env = append(env, map[string]any{keyName: "CREWKUBE_STEP_" + n, keyValue: "{{inputs.parameters." + n + "}}"})
		}
		if params != nil {
			task["arguments"] = map[string]any{keyParameters: params}
		}
		tasks = append(tasks, task)
		templates = append(templates, map[string]any{
			keyName:    s.Name,
			"inputs":   map[string]any{keyParameters: orEmpty(inputs)},
			keyOutputs: map[string]any{keyParameters: []any{map[string]any{keyName: argoResult, "valueFrom": map[string]any{keyPath: argoOutcome}}}},
			"container": map[string]any{
				"image":   e.StepImage,
				"command": []any{"/app"},
				"args":    []any{"-flow-step=" + argoOutcome},
				"env":     env,
				"volumeMounts": []any{
					map[string]any{keyName: "tokens", "mountPath": argoTokensDir, "readOnly": true},
					map[string]any{keyName: "out", "mountPath": "/out"},
				},
				"resources": map[string]any{"requests": map[string]any{"cpu": "10m", "memory": "32Mi"}},
				"securityContext": map[string]any{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true,
					"runAsNonRoot": true, "capabilities": map[string]any{"drop": []any{"ALL"}}},
			},
		})
	}
	templates = append([]any{map[string]any{keyName: "flow", "dag": map[string]any{"tasks": tasks}}}, templates...)
	volumes := make([]any, 0, 2)
	volumes = append(volumes, map[string]any{keyName: "out", "emptyDir": map[string]any{}})
	if sources == nil { // a Flow of approvals only
		sources = []any{map[string]any{"serviceAccountToken": map[string]any{"audience": "crewkube.com/" + run.Namespace, keyPath: "t0"}}}
	}
	volumes = append(volumes, map[string]any{keyName: "tokens", "projected": map[string]any{"sources": sources}})

	wf := &unstructured.Unstructured{Object: map[string]any{keySpec: map[string]any{
		"entrypoint":         "flow",
		"serviceAccountName": flowServiceAccount(f.Name),
		"volumes":            volumes,
		"templates":          templates,
	}}}
	wf.SetGroupVersionKind(argoWorkflow)
	wf.SetNamespace(run.Namespace)
	wf.SetName(run.Name)
	wf.SetLabels(map[string]string{labelManagedBy: managedBy, labelFlow: f.Name, "crewkube.com/flowrun": run.Name})
	wf.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: crewkubev1beta1.GroupVersion.String(), Kind: "FlowRun",
		Name: run.Name, UID: run.UID, Controller: new(true)}})
	return wf, nil
}

// ancestors are the steps a step comes after, directly or not: the only ones its expressions may read.
func ancestors(s *crewkubev1beta1.FlowStep, byName map[string]*crewkubev1beta1.FlowStep) []string {
	seen := map[string]bool{}
	var visit func(names []string)
	visit = func(names []string) {
		for _, n := range names {
			if !seen[n] {
				seen[n] = true
				if d := byName[n]; d != nil {
					visit(d.DependsOn)
				}
			}
		}
	}
	visit(s.DependsOn)
	return slices.Sorted(maps.Keys(seen))
}

func orEmpty(s []any) []any {
	if s == nil {
		return []any{}
	}
	return s
}
