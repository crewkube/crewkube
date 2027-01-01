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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
	"sigs.k8s.io/yaml"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
)

// AgentEvaluation (proposal 0004): every run gets a candidate copy of the target Agent, whose tools all point
// at the run's Job, and a Job of the gate image in evaluate mode that calls the candidate once per case.
const (
	labelEvaluation        = "crewkube.com/evaluation"
	labelEvaluationJob     = "crewkube.com/evaluation-job"
	annotationRunKey       = "crewkube.com/run-key"
	annotationRunRequested = "crewkube.com/run-requested"
	condPassed             = "Passed"
	containerEvaluate      = "evaluate"
	evaluationFile         = "evaluation.json"
	evaluationDir          = "/etc/crewkube/evaluation"
	keptEvaluationJobs     = 5
	reasonEvaluationError  = "EvaluationError"
	reasonThresholdNotMet  = "ThresholdNotMet"
	reasonInvalidCase      = "InvalidCase"
	defaultEvalTimeout     = 30 * time.Minute
)

// The evaluation's ServiceAccount calls the candidate and the judge; its Service serves the Job's mocks.
func evaluationName(evaluation string) string { return evaluation + "-eval" }
func candidateName(evaluation string) string  { return evaluation + "-candidate" }

// AgentEvaluationReconciler runs each AgentEvaluation and reports its results.
type AgentEvaluationReconciler struct {
	client.Client
	// APIReader reads the Job's Pods uncached: the cache holds only agent Pods.
	APIReader client.Reader
	GateImage string
	// HTTP fetches OCI datasets; nil means a client with a 30 s timeout.
	HTTP *http.Client
}

// +kubebuilder:rbac:groups=crewkube.com,resources=agentevaluations,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=agentevaluations/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=crewkube.com,resources=agents,verbs=create;update;patch;delete
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;patch;delete

// Reconcile starts a run whenever the evaluation's spec, its target's revision (rerun OnRevision), or a run
// request changes, and records a run's result once its Job ends.
func (r *AgentEvaluationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var ev crewkubev1beta1.AgentEvaluation
	if err := r.Get(ctx, req.NamespacedName, &ev); err != nil {
		if apierrors.IsNotFound(err) {
			forgetEvaluation(req.NamespacedName)
		}
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	status := ev.Status.DeepCopy()
	status.ObservedGeneration = ev.Generation
	write := func() (ctrl.Result, error) {
		ev.Status = *status
		observeEvaluation(&ev)
		return ctrl.Result{}, client.IgnoreNotFound(r.Status().Update(ctx, &ev))
	}
	fail := func(phase crewkubev1beta1.EvaluationPhase, reason, msg string) {
		status.Phase = phase
		setPassed(status, &ev, metav1.ConditionFalse, reason, msg)
	}

	for _, o := range []client.Object{evaluationServiceAccount(&ev), mocksService(&ev)} {
		if err := applyOwned(ctx, r.Client, &ev, "AgentEvaluation", o); err != nil {
			if conflict, ok := errors.AsType[*ownershipConflict](err); ok {
				fail(crewkubev1beta1.EvaluationError, "OwnershipConflict", conflict.Error())
				return write()
			}
			return ctrl.Result{}, err
		}
	}
	var jobs batchv1.JobList
	if err := r.List(ctx, &jobs, client.InNamespace(ev.Namespace), client.MatchingLabels{labelEvaluationJob: ev.Name}); err != nil {
		return ctrl.Result{}, err
	}
	slices.SortFunc(jobs.Items, func(a, b batchv1.Job) int { return a.CreationTimestamp.Compare(b.CreationTimestamp.Time) })

	var target crewkubev1beta1.Agent
	err := r.Get(ctx, client.ObjectKey{Namespace: ev.Namespace, Name: ev.Spec.Target.Agent}, &target)
	if apierrors.IsNotFound(err) {
		fail(crewkubev1beta1.EvaluationError, reasonNoTarget, "Agent "+ev.Spec.Target.Agent+" does not exist in namespace "+ev.Namespace)
		return write()
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	if targetDigest(&target) == "" {
		setPassed(status, &ev, metav1.ConditionUnknown, "TargetNotReady", "waiting for Agent "+target.Name+" to record a revision")
		return write()
	}
	key := runKey(&ev, &target)

	if n := len(jobs.Items); n > 0 && jobs.Items[n-1].Annotations[annotationRunKey] == key {
		job := &jobs.Items[n-1]
		if status.Job != job.Name {
			// The run's Job exists, but the status write that named it failed (a conflict): adopt it.
			started(status, &ev, &target, job.Name)
		}
		if !jobFinished(job) || status.Phase != crewkubev1beta1.EvaluationRunning {
			return write() // running, or its result is recorded
		}
		res, err := r.jobResult(ctx, job)
		if err != nil {
			return ctrl.Result{}, err
		}
		record(status, &ev, res)
		if err := r.endRun(ctx, &ev, &target, status); err != nil {
			return ctrl.Result{}, err
		}
		return write()
	}

	// A new run: the running one, if any, is cancelled.
	for i := range jobs.Items {
		if !jobFinished(&jobs.Items[i]) {
			if err := r.Delete(ctx, &jobs.Items[i], client.PropagationPolicy(metav1.DeletePropagationBackground)); client.IgnoreNotFound(err) != nil {
				return ctrl.Result{}, err
			}
		}
	}
	if wait, err := r.notReadyToRun(ctx, &ev); err != nil || wait {
		return ctrl.Result{RequeueAfter: time.Second}, err
	}
	file, candidate, invalid, err := r.prepare(ctx, &ev, &target)
	if err != nil {
		return ctrl.Result{}, err
	}
	if invalid != nil {
		fail(crewkubev1beta1.EvaluationError, invalid.reason, invalid.message)
		return write()
	}
	b, err := json.Marshal(file)
	if err != nil {
		return ctrl.Result{}, err
	}
	if len(b) > maxConfigMap {
		fail(crewkubev1beta1.EvaluationError, reasonInvalidCase, fmt.Sprintf(
			"the cases and mocks have %d bytes; at most %d fit into the evaluation's ConfigMap", len(b), maxConfigMap))
		return write()
	}
	cm := &corev1.ConfigMap{APIVersion: "v1", Kind: kindConfigMap,
		Namespace: ev.Namespace, Name: evaluationName(ev.Name), Labels: evaluationLabels(&ev),
		Data: map[string]string{evaluationFile: string(b)}}
	job := evaluationJob(&ev, key, lastJob(jobs.Items), r.GateImage)
	for _, o := range []client.Object{candidate, cm, job} {
		if err := applyOwned(ctx, r.Client, &ev, "AgentEvaluation", o); err != nil {
			if conflict, ok := errors.AsType[*ownershipConflict](err); ok {
				fail(crewkubev1beta1.EvaluationError, "OwnershipConflict", conflict.Error())
				return write()
			}
			return ctrl.Result{}, err
		}
	}
	if err := r.pruneJobs(ctx, jobs.Items); err != nil {
		return ctrl.Result{}, err
	}
	started(status, &ev, &target, job.Name)
	return write()
}

// started records a run going in its Job on the target's configuration.
func started(status *crewkubev1beta1.AgentEvaluationStatus, ev *crewkubev1beta1.AgentEvaluation,
	target *crewkubev1beta1.Agent, job string) {
	*status = crewkubev1beta1.AgentEvaluationStatus{ObservedGeneration: ev.Generation, Conditions: status.Conditions,
		Phase: crewkubev1beta1.EvaluationRunning, Job: job, ConfigDigest: targetDigest(target),
		StartTime: &metav1.Time{Time: time.Now()}}
	what := fmt.Sprintf("the configuration %s waiting for its evaluations", target.Status.PendingDigest)
	if target.Status.PendingDigest == "" {
		status.Revision = target.Status.Revision
		what = fmt.Sprintf("revision %d", target.Status.Revision)
	}
	setPassed(status, ev, metav1.ConditionUnknown, "Running", "evaluating "+what+" of Agent "+target.Name)
}

func setPassed(status *crewkubev1beta1.AgentEvaluationStatus, ev *crewkubev1beta1.AgentEvaluation,
	s metav1.ConditionStatus, reason, msg string) {
	meta.SetStatusCondition(&status.Conditions, metav1.Condition{Type: condPassed, Status: s, Reason: reason, Message: msg,
		ObservedGeneration: ev.Generation})
}

// targetDigest is the configuration an evaluation runs on: the one waiting for its evaluations, else the
// running one.
func targetDigest(target *crewkubev1beta1.Agent) string {
	if target.Status.PendingDigest != "" {
		return target.Status.PendingDigest
	}
	return target.Status.ConfigDigest
}

// runKey changes whenever a new run is due: by configuration digest, so a configuration that passed
// while waiting is not evaluated again once it rolls out.
func runKey(ev *crewkubev1beta1.AgentEvaluation, target *crewkubev1beta1.Agent) string {
	digest := ""
	if ev.Spec.Rerun != crewkubev1beta1.RerunManual {
		digest = targetDigest(target)
	}
	return fmt.Sprintf("%d/%s/%s", ev.Generation, digest, ev.Annotations[annotationRunRequested])
}

func jobFinished(j *batchv1.Job) bool {
	return slices.ContainsFunc(j.Status.Conditions, func(c batchv1.JobCondition) bool {
		return (c.Type == batchv1.JobComplete || c.Type == batchv1.JobFailed) && c.Status == corev1.ConditionTrue
	})
}

func evaluationLabels(ev *crewkubev1beta1.AgentEvaluation) map[string]string {
	return map[string]string{labelManagedBy: managedBy, labelEvaluation: ev.Name}
}

func evaluationServiceAccount(ev *crewkubev1beta1.AgentEvaluation) *corev1.ServiceAccount {
	return &corev1.ServiceAccount{APIVersion: "v1", Kind: kindServiceAccount,
		Namespace: ev.Namespace, Name: evaluationName(ev.Name), Labels: evaluationLabels(ev)}
}

// mocksService reaches the running Job's mock server; it lives as long as the evaluation.
func mocksService(ev *crewkubev1beta1.AgentEvaluation) *corev1.Service {
	return &corev1.Service{APIVersion: "v1", Kind: kindService,
		Namespace: ev.Namespace, Name: evaluationName(ev.Name), Labels: evaluationLabels(ev),
		Spec: corev1.ServiceSpec{Selector: map[string]string{labelEvaluationJob: ev.Name},
			Ports: []corev1.ServicePort{{Name: portHTTP, Port: 80, TargetPort: intstr.FromInt32(8080)}}}}
}

// prepare checks the evaluation against its target and builds the run's file and the candidate Agent.
func (r *AgentEvaluationReconciler) prepare(ctx context.Context, ev *crewkubev1beta1.AgentEvaluation,
	target *crewkubev1beta1.Agent) (*gate.EvaluationFile, *crewkubev1beta1.Agent, *invalidSpec, error) {
	resolved, err := withContracts(ctx, r.Client, target)
	if invalid, ok := errors.AsType[*invalidSpec](err); ok {
		return nil, nil, &invalidSpec{reasonNoTarget, invalid.message}, nil
	}
	if err != nil {
		return nil, nil, nil, err
	}
	name, version := interfaceRef(ev.Spec.Target.Interface, ev.Spec.Target.Version)
	interfaces := interfacesOf(&resolved.Spec)
	i := slices.IndexFunc(interfaces, func(in crewkubev1beta1.Interface) bool { return in.Name == name && in.Version == version })
	if i < 0 {
		return nil, nil, &invalidSpec{reasonNoTarget, fmt.Sprintf("Agent %s has no interface %s/%s", target.Name, name, version)}, nil
	}
	cases, invalid, err := r.cases(ctx, ev)
	if invalid != nil || err != nil {
		return nil, nil, invalid, err
	}
	served, err := r.servedTools(ctx, target)
	if err != nil {
		return nil, nil, nil, err
	}
	toolNames := map[string]bool{}
	for _, t := range target.Spec.Tools {
		toolNames[t.Name] = true
	}
	for _, t := range served {
		toolNames[t.Name] = true
	}
	file := &gate.EvaluationFile{
		URL:         fmt.Sprintf("http://%s.%s.svc/v1/interfaces/%s/%s", candidateName(ev.Name), ev.Namespace, name, version),
		Health:      fmt.Sprintf("http://%s.%s.svc/health/ready", candidateName(ev.Name), ev.Namespace),
		Decision:    interfaces[i].Decision != nil,
		Repeat:      int(deref(ev.Spec.Repeat, 1)),
		Parallelism: int(deref(ev.Spec.Parallelism, 2)),
		Mocks:       map[string]json.RawMessage{},
		Cases:       cases,
	}
	for _, m := range ev.Spec.Tools {
		if !toolNames[m.Name] {
			return nil, nil, &invalidSpec{reasonInvalidCase, fmt.Sprintf("tools: Agent %s has no tool %s", target.Name, m.Name)}, nil
		}
		file.Mocks[m.Name] = compact(m.Output.Raw)
	}
	for _, t := range served {
		if _, ok := file.Mocks[t.Name]; !ok {
			file.Mocks[t.Name] = gate.EmptyMemoryAnswer(t.Name)
		}
	}
	if j := ev.Spec.Judge; j != nil {
		jn, jv := interfaceRef(j.Interface, j.Version)
		if j.Interface == "" {
			jn = "judge"
		}
		file.Judge = fmt.Sprintf("http://%s.%s.svc/v1/interfaces/%s/%s", j.Agent, ev.Namespace, jn, jv)
	}
	candidate, err := r.candidate(ctx, ev, target, served)
	return file, candidate, nil, err
}

// servedTools are the tools the gate serves the target for its knowledge and memory, as the model sees
// them. A candidate gets them as mocked tools instead, so a case never reads or writes live records.
func (r *AgentEvaluationReconciler) servedTools(ctx context.Context, target *crewkubev1beta1.Agent) ([]protocol.ToolDefinition, error) {
	var defs []protocol.ToolDefinition
	for _, ref := range target.Spec.Knowledge {
		var k crewkubev1beta1.AgentKnowledge
		if err := r.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: ref.Name}, &k); apierrors.IsNotFound(err) {
			continue // the target is not Ready without it
		} else if err != nil {
			return nil, err
		}
		defs = append(defs, gate.KnowledgeToolDefinition(k.Name, k.Spec.Description))
	}
	for _, ref := range target.Spec.Memory {
		var m crewkubev1beta1.AgentMemory
		if err := r.Get(ctx, client.ObjectKey{Namespace: target.Namespace, Name: ref.Name}, &m); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		write := ref.Mode == crewkubev1beta1.MemoryReadWrite && grantedMode(&m, target) == crewkubev1beta1.MemoryReadWrite
		defs = append(defs, gate.MemoryToolDefinitions(m.Name, m.Spec.Description, write)...)
	}
	return defs, nil
}

func interfaceRef(name, version string) (string, string) {
	if name == "" {
		name = defaultInterface
	}
	if version == "" {
		version = "v1"
	}
	return name, version
}

func deref(p *int32, def int32) int32 {
	if p == nil {
		return def
	}
	return *p
}

// cases joins the inline cases and those of casesFrom, and checks them.
func (r *AgentEvaluationReconciler) cases(ctx context.Context, ev *crewkubev1beta1.AgentEvaluation) ([]gate.EvaluationCase, *invalidSpec, error) {
	all := slices.Clone(ev.Spec.Cases)
	if from := ev.Spec.CasesFrom; from != nil {
		data, where, invalid, err := r.casesFile(ctx, ev, from)
		if invalid != nil || err != nil {
			return nil, invalid, err
		}
		var more []crewkubev1beta1.EvaluationCase
		if err := yaml.UnmarshalStrict(data, &more); err != nil {
			return nil, &invalidSpec{reasonInvalidCase, where + ": " + err.Error()}, nil
		}
		all = append(all, more...)
	}
	if len(all) == 0 || len(all) > 500 {
		return nil, &invalidSpec{reasonInvalidCase, fmt.Sprintf("an evaluation has 1 to 500 cases, not %d", len(all))}, nil
	}
	out := make([]gate.EvaluationCase, 0, len(all))
	seen := map[string]bool{}
	for _, c := range all {
		if seen[c.Name] {
			return nil, &invalidSpec{reasonInvalidCase, "case " + c.Name + " is given twice"}, nil
		}
		seen[c.Name] = true
		if c.Expect.CEL != "" {
			if err := gate.CheckEvaluationCEL(c.Expect.CEL); err != nil {
				return nil, &invalidSpec{reasonInvalidCase, "case " + c.Name + " cel: " + err.Error()}, nil
			}
		}
		if c.Expect.Judge != "" && ev.Spec.Judge == nil {
			return nil, &invalidSpec{reasonInvalidCase, "case " + c.Name + " has a judge assertion, but the evaluation has no judge"}, nil
		}
		gc := gate.EvaluationCase{Name: c.Name, Input: compact(c.Input.Raw), User: c.User}
		gc.Expect.Decision, gc.Expect.CEL, gc.Expect.Error, gc.Expect.Judge = c.Expect.Decision, c.Expect.CEL, c.Expect.Error, c.Expect.Judge
		if c.Expect.Output != nil {
			gc.Expect.Output = compact(c.Expect.Output.Raw)
		}
		out = append(out, gc)
	}
	return out, nil, nil
}

// casesFile reads cases.yaml from the ConfigMap or the OCI dataset casesFrom names, and says where it
// came from for messages.
func (r *AgentEvaluationReconciler) casesFile(ctx context.Context, ev *crewkubev1beta1.AgentEvaluation,
	from *crewkubev1beta1.CasesSource) ([]byte, string, *invalidSpec, error) {
	if from.OCI == nil {
		var cm corev1.ConfigMap
		err := r.Get(ctx, client.ObjectKey{Namespace: ev.Namespace, Name: from.ConfigMapRef.Name}, &cm)
		if apierrors.IsNotFound(err) {
			return nil, "", &invalidSpec{"CasesNotFound", "ConfigMap " + from.ConfigMapRef.Name + " does not exist"}, nil
		}
		return []byte(cm.Data[casesKey]), "ConfigMap " + cm.Name + " key " + casesKey, nil, err
	}
	c, ref, reason, problem, err := ociClient(ctx, r.APIReader, r.HTTP, ev.Namespace, from.OCI, "agentevaluation/"+ev.Name)
	if c == nil {
		if reason != "" {
			return nil, "", &invalidSpec{reason, problem}, nil
		}
		return nil, "", nil, err
	}
	files, err := c.Fetch(ctx, ref, casesKey)
	if err != nil {
		return nil, "", &invalidSpec{reasonPullFailed, fmt.Sprintf("cannot fetch %s: %v", from.OCI.Reference, err)}, nil
	}
	data, ok := files[casesKey]
	if !ok {
		return nil, "", &invalidSpec{"CasesNotFound", "dataset " + from.OCI.Reference + " has no " + casesKey}, nil
	}
	return data, "dataset " + from.OCI.Reference + " " + casesKey, nil, nil
}

const casesKey = "cases.yaml"

// candidate is the target Agent again, callable only by the evaluation, with every tool answered by the
// Job's mocks (its knowledge and memory too, as the served tools), one replica, and no sessions. It keeps the target's labels, so policies, model provider
// access, and guards that admit callers by label treat it as the target.
func (r *AgentEvaluationReconciler) candidate(ctx context.Context, ev *crewkubev1beta1.AgentEvaluation,
	target *crewkubev1beta1.Agent, served []protocol.ToolDefinition) (*crewkubev1beta1.Agent, error) {
	spec := target.Spec.DeepCopy()
	caller := []crewkubev1beta1.Caller{{ServiceAccount: evaluationName(ev.Name), AssertsUser: true}}
	for i := range spec.Interfaces {
		in := &spec.Interfaces[i]
		// shortcut: verified user tokens are not sent; evaluate such interfaces with a plain user context.
		in.AllowedCallers, in.Session, in.RequireVerifiedUser = caller, nil, false
	}
	if len(spec.Callers) > 0 {
		spec.Callers = caller
	}
	spec.ApplicationRef = nil
	w := crewkubev1beta1.Workload{}
	if spec.Workload != nil {
		w.Resources = spec.Workload.Resources
	}
	w.Replicas = new(int32(1))
	spec.Workload = &w
	for i := range spec.Tools {
		mock, err := r.mockTarget(ctx, ev, target.Namespace, &spec.Tools[i])
		if err != nil {
			return nil, err
		}
		spec.Tools[i].Target = crewkubev1beta1.ToolTarget{Service: mock}
	}
	spec.Knowledge, spec.Memory = nil, nil
	for _, d := range served {
		description := []rune(d.Description)
		// shortcut: cut at the Tool's 1024 characters; only a description over about 940 characters reads shorter.
		description = description[:min(len(description), 1024)]
		spec.Tools = append(spec.Tools, crewkubev1beta1.Tool{Name: d.Name, Description: string(description),
			Target: crewkubev1beta1.ToolTarget{Service: &crewkubev1beta1.ServiceTarget{
				ServiceRef: crewkubev1beta1.ServiceRef{Name: evaluationName(ev.Name), Port: intstr.FromInt32(80)},
				Method:     "POST", Path: "/tools/" + d.Name, InputSchema: apiextensionsv1.JSON{Raw: d.InputSchema}}}})
	}
	labels := maps.Clone(target.Labels)
	if labels == nil {
		labels = map[string]string{}
	}
	labels[labelEvaluation] = ev.Name
	return &crewkubev1beta1.Agent{
		APIVersion: crewkubev1beta1.GroupVersion.String(), Kind: "Agent",
		Namespace: ev.Namespace, Name: candidateName(ev.Name), Labels: labels,
		Spec: *spec,
	}, nil
}

var anyObject = apiextensionsv1.JSON{Raw: []byte(`{"type":"object"}`)}

// mockTarget is a tool's target redirected to the mocks, with the schemas the model saw for it.
func (r *AgentEvaluationReconciler) mockTarget(ctx context.Context, ev *crewkubev1beta1.AgentEvaluation, namespace string,
	t *crewkubev1beta1.Tool) (*crewkubev1beta1.ServiceTarget, error) {
	mock := &crewkubev1beta1.ServiceTarget{ServiceRef: crewkubev1beta1.ServiceRef{Name: evaluationName(ev.Name), Port: intstr.FromInt32(80)},
		Method: "POST", Path: "/tools/" + t.Name, InputSchema: anyObject}
	switch {
	case t.Target.Service != nil:
		s := t.Target.Service
		mock.Contract, mock.InputSchema, mock.OutputSchema = s.Contract, s.InputSchema, s.OutputSchema
	case t.Target.ToolProvider != nil:
		if p := t.Target.ToolProvider; p.InputSchema != nil {
			mock.InputSchema, mock.OutputSchema = *p.InputSchema, p.OutputSchema
		}
	case t.Target.Agent != nil:
		var peer crewkubev1beta1.Agent
		err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: t.Target.Agent.Name}, &peer)
		if apierrors.IsNotFound(err) {
			return mock, nil
		}
		if err != nil {
			return nil, err
		}
		resolved, err := withContracts(ctx, r.Client, &peer)
		if err != nil {
			return mock, nil //nolint:nilerr // the peer's own status reports its contracts; the mock keeps any object
		}
		name, version := interfaceRef(t.Target.Agent.Interface, t.Target.Agent.Version)
		for _, in := range interfacesOf(&resolved.Spec) {
			if in.Name == name && in.Version == version {
				mock.InputSchema = in.InputSchema
				if in.Decision == nil {
					mock.OutputSchema = in.OutputSchema
				}
			}
		}
	}
	if len(mock.InputSchema.Raw) == 0 && mock.Contract == nil {
		mock.InputSchema = anyObject
	}
	return mock, nil
}

// evaluationJob runs the gate image in evaluate mode once; it is not retried: a failed run ends Error.
// lastJob names the newest of the Jobs, sorted by creation, or is empty.
func lastJob(jobs []batchv1.Job) string {
	if len(jobs) == 0 {
		return ""
	}
	return jobs[len(jobs)-1].Name
}

// evaluationJob is a run's Job. Its name follows from the run key and the previous Job: unique even when
// a run key comes back, such as an Agent returning to an evaluated configuration, and the same name when
// a reconcile repeats before the cache has the new Job.
func evaluationJob(ev *crewkubev1beta1.AgentEvaluation, key, previous, gateImage string) *batchv1.Job {
	sum := sha256.Sum256([]byte(key + "\n" + previous))
	timeout := defaultEvalTimeout
	if ev.Spec.Timeout != nil {
		timeout = ev.Spec.Timeout.Duration
	}
	podLabels := map[string]string{labelManagedBy: managedBy, labelEvaluationJob: ev.Name}
	return &batchv1.Job{
		APIVersion: "batch/v1", Kind: "Job",
		Namespace: ev.Namespace, Name: ev.Name + "-" + hex.EncodeToString(sum[:])[:8],
		Labels: podLabels, Annotations: map[string]string{annotationRunKey: key},
		Spec: batchv1.JobSpec{
			BackoffLimit:          new(int32(0)),
			ActiveDeadlineSeconds: new(int64(timeout.Seconds())),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: podLabels},
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyNever,
					ServiceAccountName:           evaluationName(ev.Name),
					AutomountServiceAccountToken: new(false),
					SecurityContext:              restrictedPod(),
					Containers: []corev1.Container{{
						Name: containerEvaluate, Image: gateImage,
						Args: []string{"-evaluate=" + evaluationDir + "/" + evaluationFile, "-listen=:8080",
							"-call-token=" + triggerTokenDir + "/" + tokenFile},
						Ports: []corev1.ContainerPort{{Name: portHTTP, ContainerPort: 8080}},
						VolumeMounts: []corev1.VolumeMount{{Name: tokenFile, MountPath: triggerTokenDir, ReadOnly: true},
							{Name: containerEvaluate, MountPath: evaluationDir, ReadOnly: true}},
						Resources:       resources("10m", "32Mi"),
						SecurityContext: hardened(),
					}},
					Volumes: []corev1.Volume{
						{Name: tokenFile, Projected: &corev1.ProjectedVolumeSource{
							Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
								Path: tokenFile, Audience: "crewkube.com/" + ev.Namespace, ExpirationSeconds: new(int64(3600))}}},
						}},
						{Name: containerEvaluate, ConfigMap: &corev1.ConfigMapVolumeSource{
							Name: evaluationName(ev.Name)}},
					},
				},
			},
		},
	}
}

// jobResult reads a finished Job's counts from its Pod's termination message.
func (r *AgentEvaluationReconciler) jobResult(ctx context.Context, job *batchv1.Job) (gate.EvaluationResult, error) {
	var pods corev1.PodList
	if err := r.APIReader.List(ctx, &pods, client.InNamespace(job.Namespace), client.MatchingLabels{labelCronJobName: job.Name}); err != nil {
		return gate.EvaluationResult{}, err
	}
	for _, p := range pods.Items {
		for _, cs := range p.Status.ContainerStatuses {
			if cs.Name != containerEvaluate || cs.State.Terminated == nil {
				continue
			}
			var res gate.EvaluationResult
			if err := json.Unmarshal([]byte(cs.State.Terminated.Message), &res); err != nil {
				return gate.EvaluationResult{Error: "the Job's Pod ended without a result: " + cs.State.Terminated.Reason}, nil
			}
			return res, nil
		}
	}
	for _, c := range job.Status.Conditions {
		if c.Type == batchv1.JobFailed && c.Status == corev1.ConditionTrue {
			return gate.EvaluationResult{Error: "the Job failed: " + c.Reason + ": " + c.Message}, nil
		}
	}
	return gate.EvaluationResult{Error: "the Job ended without a result"}, nil
}

// record writes a run's counts and metrics into the status and checks the thresholds.
func record(status *crewkubev1beta1.AgentEvaluationStatus, ev *crewkubev1beta1.AgentEvaluation, res gate.EvaluationResult) {
	status.CompletionTime = &metav1.Time{Time: time.Now()}
	if res.Error != "" {
		status.Phase = crewkubev1beta1.EvaluationError
		setPassed(status, ev, metav1.ConditionFalse, reasonEvaluationError, res.Error)
		return
	}
	share := func(n, of int) *float64 {
		if of == 0 {
			return nil
		}
		return new(float64(int(float64(n)/float64(of)*1000+0.5)) / 1000)
	}
	m := &crewkubev1beta1.EvaluationMetrics{PassRate: share(res.Passed, res.Total), SchemaCompliance: share(res.SchemaValid, res.Answered),
		Accuracy: share(res.Correct, res.Decisions), P95Latency: &metav1.Duration{Duration: time.Duration(res.P95Millis) * time.Millisecond},
		Tokens: res.Tokens}
	if res.Cost > 0 {
		m.Cost = protocol.FormatAmount(res.Cost)
	}
	status.Metrics = m
	status.Cases = &crewkubev1beta1.EvaluationCounts{Total: int32(res.Total), Passed: int32(res.Passed), Failed: int32(res.Total - res.Passed)}
	status.Confusion = nil
	for want, got := range res.Confusion {
		if status.Confusion == nil {
			status.Confusion = map[string]map[string]int32{}
		}
		status.Confusion[want] = map[string]int32{}
		for answered, n := range got {
			status.Confusion[want][answered] = int32(n)
		}
	}
	status.Failed = nil
	for _, f := range res.Failed {
		status.Failed = append(status.Failed, crewkubev1beta1.EvaluationFailure{Case: f.Case, Reason: f.Reason})
	}
	if missed := thresholdsMissed(ev.Spec.Thresholds, m); len(missed) > 0 {
		status.Phase = crewkubev1beta1.EvaluationFailed
		setPassed(status, ev, metav1.ConditionFalse, reasonThresholdNotMet, strings.Join(missed, "; "))
		return
	}
	status.Phase = crewkubev1beta1.EvaluationPassed
	setPassed(status, ev, metav1.ConditionTrue, "ThresholdsMet", fmt.Sprintf("%d of %d cases passed", res.Passed, res.Total))
}

// thresholdsMissed lists every threshold the metrics miss; without thresholds every case must pass.
func thresholdsMissed(t *crewkubev1beta1.EvaluationThresholds, m *crewkubev1beta1.EvaluationMetrics) []string {
	if t == nil {
		t = &crewkubev1beta1.EvaluationThresholds{PassRate: new(1.0)}
	}
	var missed []string
	least := func(name string, want, got *float64) {
		if want != nil && got != nil && *got < *want {
			missed = append(missed, fmt.Sprintf("%s %g < %g", name, *got, *want))
		}
	}
	least("passRate", t.PassRate, m.PassRate)
	least("schemaCompliance", t.SchemaCompliance, m.SchemaCompliance)
	least("accuracy", t.Accuracy, m.Accuracy)
	if t.P95Latency != nil && m.P95Latency.Duration > t.P95Latency.Duration {
		missed = append(missed, fmt.Sprintf("p95Latency %s > %s", m.P95Latency.Duration, t.P95Latency.Duration))
	}
	if t.MaxTokens != nil && m.Tokens > *t.MaxTokens {
		missed = append(missed, fmt.Sprintf("tokens %d > %d", m.Tokens, *t.MaxTokens))
	}
	if t.MaxCost != "" {
		limit, _ := protocol.ParseAmount(t.MaxCost) // the CRD's pattern admits only amounts
		if cost, _ := protocol.ParseAmount(m.Cost); m.Cost != "" && cost > limit {
			missed = append(missed, fmt.Sprintf("cost %s > %s", m.Cost, t.MaxCost))
		}
	}
	return missed
}

// notReadyToRun tells whether a new run must wait: for a candidate an earlier run left, and for the mocks
// Service, from which the candidate's egress policy is built, to be in the cache.
func (r *AgentEvaluationReconciler) notReadyToRun(ctx context.Context, ev *crewkubev1beta1.AgentEvaluation) (bool, error) {
	if left, err := r.leftoverCandidate(ctx, ev); err != nil || left {
		return true, err
	}
	err := r.Get(ctx, client.ObjectKey{Namespace: ev.Namespace, Name: evaluationName(ev.Name)}, &corev1.Service{})
	return err != nil, client.IgnoreNotFound(err)
}

// leftoverCandidate deletes a candidate an earlier run left (a cancelled run, or one whose Job is still
// being written) and reports whether it, or its Deployment, still exists. Updated in place, it would keep
// its ready Pod on the earlier configuration until the new one replaced it, and the new run's Job, which
// waits only for a ready candidate, would evaluate that Pod.
func (r *AgentEvaluationReconciler) leftoverCandidate(ctx context.Context, ev *crewkubev1beta1.AgentEvaluation) (bool, error) {
	key := client.ObjectKey{Namespace: ev.Namespace, Name: candidateName(ev.Name)}
	var agent crewkubev1beta1.Agent
	err := r.Get(ctx, key, &agent)
	if err == nil {
		if agent.DeletionTimestamp == nil {
			err = r.Delete(ctx, &agent, client.PropagationPolicy(metav1.DeletePropagationBackground))
		}
		return true, client.IgnoreNotFound(err)
	}
	if !apierrors.IsNotFound(err) {
		return false, err
	}
	// Deleted too, not only collected with the Agent: nothing collects it where no garbage collector runs.
	var d appsv1.Deployment
	if err := r.Get(ctx, key, &d); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if d.DeletionTimestamp == nil {
		err = r.Delete(ctx, &d, client.PropagationPolicy(metav1.DeletePropagationBackground))
	}
	return true, client.IgnoreNotFound(err)
}

// endRun removes the candidate and tells the Agent's readers when its revision did not pass.
func (r *AgentEvaluationReconciler) endRun(ctx context.Context, ev *crewkubev1beta1.AgentEvaluation,
	target *crewkubev1beta1.Agent, status *crewkubev1beta1.AgentEvaluationStatus) error {
	candidate := &crewkubev1beta1.Agent{Namespace: ev.Namespace, Name: candidateName(ev.Name)}
	if err := r.Delete(ctx, candidate); client.IgnoreNotFound(err) != nil {
		return err
	}
	if status.Phase == crewkubev1beta1.EvaluationPassed {
		return nil
	}
	c := meta.FindStatusCondition(status.Conditions, condPassed)
	note := fmt.Sprintf("AgentEvaluation %s of revision %d: %s: %s", ev.Name, status.Revision, c.Reason, c.Message)
	return r.Create(ctx, &eventsv1.Event{
		Namespace: ev.Namespace, GenerateName: target.Name + "-evaluation-",
		EventTime: metav1.MicroTime{Time: time.Now()}, ReportingController: "crewkube.com/operator",
		ReportingInstance: "crewkube-operator", Action: "Evaluate", Reason: "Evaluation" + string(status.Phase),
		Type: corev1.EventTypeWarning, Note: note[:min(len(note), 1024)],
		Regarding: corev1.ObjectReference{APIVersion: crewkubev1beta1.GroupVersion.String(), Kind: "Agent",
			Namespace: target.Namespace, Name: target.Name, UID: target.UID},
	})
}

// pruneJobs keeps the newest keptEvaluationJobs Jobs, counting the one just created.
func (r *AgentEvaluationReconciler) pruneJobs(ctx context.Context, jobs []batchv1.Job) error {
	for i := 0; i < len(jobs)-(keptEvaluationJobs-1); i++ {
		if err := r.Delete(ctx, &jobs[i], client.PropagationPolicy(metav1.DeletePropagationBackground)); client.IgnoreNotFound(err) != nil {
			return err
		}
	}
	return nil
}

// SetupWithManager reconciles an evaluation when it, its objects, or an Agent of its namespace change.
func (r *AgentEvaluationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1beta1.AgentEvaluation{}).
		Owns(&batchv1.Job{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&corev1.Service{}).
		Watches(&crewkubev1beta1.Agent{}, handler.EnqueueRequestsFromMapFunc(r.evaluationsOf)).
		Watches(&corev1.ConfigMap{}, handler.EnqueueRequestsFromMapFunc(r.evaluationsOf)).
		Named("agentevaluation").
		Complete(r)
}

// evaluationsOf maps an Agent (target or candidate) or a ConfigMap to the evaluations that use it.
func (r *AgentEvaluationReconciler) evaluationsOf(ctx context.Context, o client.Object) []reconcile.Request {
	var list crewkubev1beta1.AgentEvaluationList
	if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	_, isAgent := o.(*crewkubev1beta1.Agent)
	var reqs []reconcile.Request
	for _, ev := range list.Items {
		uses := ev.Spec.CasesFrom != nil && ev.Spec.CasesFrom.ConfigMapRef != nil && ev.Spec.CasesFrom.ConfigMapRef.Name == o.GetName()
		if isAgent {
			uses = ev.Spec.Target.Agent == o.GetName() || candidateName(ev.Name) == o.GetName()
		}
		if uses {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&ev)})
		}
	}
	return reqs
}
