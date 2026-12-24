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
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/schema"
)

const (
	defaultInterface = "ask"
	tokenFile        = "token"
	reasonNoTarget   = "TargetNotFound"
	labelTrigger     = "crewkube.com/trigger"
	triggerTokenDir  = "/var/run/secrets/crewkube"
	containerCall    = "call"
	labelCronJobName = "batch.kubernetes.io/job-name"
)

// triggerServiceAccount is the ServiceAccount an AgentTrigger calls with.
func triggerServiceAccount(trigger string) string { return "trigger-" + trigger }

// AgentTriggerReconciler generates each AgentTrigger's ServiceAccount and CronJob and reports its last run.
type AgentTriggerReconciler struct {
	client.Client
	// APIReader lists the trigger's Pods uncached: the cache holds only agent Pods.
	APIReader client.Reader
	GateImage string
}

// +kubebuilder:rbac:groups=crewkube.com,resources=agenttriggers,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=agenttriggers/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=batch,resources=cronjobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch

// Reconcile checks the trigger's target and input, applies its ServiceAccount and CronJob (suspended while
// the trigger is not ready), and reports the last run.
func (r *AgentTriggerReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var t crewkubev1alpha1.AgentTrigger
	if err := r.Get(ctx, req.NamespacedName, &t); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	reason, msg, err := r.check(ctx, &t)
	if err != nil {
		return ctrl.Result{}, err
	}
	sa := &corev1.ServiceAccount{APIVersion: "v1", Kind: "ServiceAccount", Namespace: t.Namespace,
		Name: triggerServiceAccount(t.Name), Labels: map[string]string{labelManagedBy: managedBy, labelTrigger: t.Name}}
	for _, o := range []client.Object{sa, cronJob(&t, r.GateImage, reason == "")} {
		if err := applyOwned(ctx, r.Client, &t, "AgentTrigger", o); err != nil {
			if conflict, ok := errors.AsType[*ownershipConflict](err); ok {
				reason, msg = "OwnershipConflict", conflict.Error()
				break
			}
			return ctrl.Result{}, err
		}
	}

	status := t.Status.DeepCopy()
	status.ObservedGeneration = t.Generation
	var cj batchv1.CronJob
	if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: t.Name}, &cj); err == nil {
		status.LastScheduleTime = cj.Status.LastScheduleTime
	}
	if last, err := r.lastRun(ctx, &t); err != nil {
		return ctrl.Result{}, err
	} else if last != nil {
		status.LastRun = last
	}
	ready := metav1.Condition{Type: condReady, Status: metav1.ConditionTrue, Reason: condReady,
		Message: "calls " + target(&t) + " on schedule " + t.Spec.Schedule, ObservedGeneration: t.Generation}
	if reason != "" {
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reason, msg
	}
	meta.SetStatusCondition(&status.Conditions, ready)
	t.Status = *status
	return ctrl.Result{}, client.IgnoreNotFound(r.Status().Update(ctx, &t))
}

func targetOf(t *crewkubev1alpha1.AgentTrigger) (agent, name, version string) {
	name, version = t.Spec.Target.Interface, t.Spec.Target.Version
	if name == "" {
		name = defaultInterface
	}
	if version == "" {
		version = "v1"
	}
	return t.Spec.Target.Agent, name, version
}

func target(t *crewkubev1alpha1.AgentTrigger) string {
	agent, name, version := targetOf(t)
	return "Agent " + agent + " interface " + name + "/" + version
}

// check answers why the trigger cannot call its target yet, or "".
func (r *AgentTriggerReconciler) check(ctx context.Context, t *crewkubev1alpha1.AgentTrigger) (reason, msg string, err error) {
	agentName, name, version := targetOf(t)
	var a crewkubev1alpha1.Agent
	if err := r.Get(ctx, client.ObjectKey{Namespace: t.Namespace, Name: agentName}, &a); err != nil {
		if apierrors.IsNotFound(err) {
			return reasonNoTarget, fmt.Sprintf("Agent %s does not exist in namespace %s", agentName, t.Namespace), nil
		}
		return "", "", err
	}
	resolved, err := withContracts(ctx, r.Client, &a)
	if invalid, ok := errors.AsType[*invalidSpec](err); ok {
		return reasonNoTarget, target(t) + ": " + invalid.message, nil
	}
	if err != nil {
		return "", "", err
	}
	interfaces := interfacesOf(&resolved.Spec)
	i := slices.IndexFunc(interfaces, func(in crewkubev1alpha1.Interface) bool { return in.Name == name && in.Version == version })
	if i < 0 {
		return reasonNoTarget, target(t) + " does not exist", nil
	}
	in := interfaces[i]
	if !slices.ContainsFunc(in.AllowedCallers, func(c crewkubev1alpha1.Caller) bool { return c.Trigger == t.Name }) {
		return "CallerNotAllowed", target(t) + " has no allowedCallers entry trigger: " + t.Name, nil
	}
	if in.RequireUserContext || in.RequireVerifiedUser {
		return "CallerNotAllowed", target(t) + " requires a user context, which a trigger does not send", nil
	}
	var raw []byte
	if t.Spec.Input != nil {
		raw = t.Spec.Input.Raw
	}
	expressions, err := gate.CheckTriggerInput(raw)
	if err != nil {
		return "InvalidInput", err.Error(), nil
	}
	if expressions {
		return "", "", nil // shortcut: input with expressions is checked by the gate at call time, check its literal parts when Flows need the same
	}
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	s, err := schema.NewCompiler().Compile("input", json.RawMessage(in.InputSchema.Raw))
	if err != nil {
		return reasonNoTarget, target(t) + ": " + err.Error(), nil
	}
	if why := schema.Validate(s, raw); why != "" {
		return "InputSchemaMismatch", "the input does not match " + target(t) + ": " + why, nil
	}
	return "", "", nil
}

// cronJob calls the target once per scheduled time with the gate image in call mode; it is suspended while
// the trigger is not ready, so no Job fails for a reason the status already gives.
func cronJob(t *crewkubev1alpha1.AgentTrigger, gateImage string, ready bool) *batchv1.CronJob {
	agent, name, version := targetOf(t)
	input := "{}"
	if t.Spec.Input != nil {
		input = string(compact(t.Spec.Input.Raw))
	}
	policy := batchv1.ForbidConcurrent
	if t.Spec.Overlap == crewkubev1alpha1.OverlapAllow {
		policy = batchv1.AllowConcurrent
	}
	var tz *string
	if t.Spec.TimeZone != "" {
		tz = new(t.Spec.TimeZone)
	}
	podLabels := map[string]string{labelManagedBy: managedBy, labelTrigger: t.Name}
	return &batchv1.CronJob{
		APIVersion: "batch/v1", Kind: "CronJob",
		Namespace: t.Namespace, Name: t.Name, Labels: podLabels,
		Spec: batchv1.CronJobSpec{
			Schedule: t.Spec.Schedule, TimeZone: tz, ConcurrencyPolicy: policy, Suspend: new(t.Spec.Suspend || !ready),
			SuccessfulJobsHistoryLimit: new(int32(3)), FailedJobsHistoryLimit: new(int32(3)),
			JobTemplate: batchv1.JobTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: podLabels},
				Spec: batchv1.JobSpec{
					BackoffLimit: new(int32(2)),
					Template: corev1.PodTemplateSpec{
						ObjectMeta: metav1.ObjectMeta{Labels: podLabels},
						Spec: corev1.PodSpec{
							RestartPolicy:                corev1.RestartPolicyNever,
							ServiceAccountName:           triggerServiceAccount(t.Name),
							AutomountServiceAccountToken: new(false),
							SecurityContext:              restrictedPod(),
							Containers: []corev1.Container{{
								Name: containerCall, Image: gateImage,
								Args: []string{
									fmt.Sprintf("-call=http://%s.%s.svc/v1/interfaces/%s/%s", agent, t.Namespace, name, version),
									"-call-input=" + input, "-call-trigger=" + t.Name, "-call-key=" + string(t.UID),
									"-call-token=" + triggerTokenDir + "/" + tokenFile,
								},
								Env: []corev1.EnvVar{{Name: "JOB_NAME", ValueFrom: &corev1.EnvVarSource{
									FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.labels['" + labelCronJobName + "']"}}}},
								VolumeMounts:    []corev1.VolumeMount{{Name: tokenFile, MountPath: triggerTokenDir, ReadOnly: true}},
								Resources:       resources("10m", "32Mi"),
								SecurityContext: hardened(),
							}},
							Volumes: []corev1.Volume{{Name: tokenFile, Projected: &corev1.ProjectedVolumeSource{
								Sources: []corev1.VolumeProjection{{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
									Path: tokenFile, Audience: "crewkube.com/" + t.Namespace, ExpirationSeconds: new(int64(3600))}}},
							}}},
						},
					},
				},
			},
		},
	}
}

// lastRun reads the newest ended call from its Pod's termination message.
func (r *AgentTriggerReconciler) lastRun(ctx context.Context, t *crewkubev1alpha1.AgentTrigger) (*crewkubev1alpha1.TriggerRun, error) {
	var pods corev1.PodList
	if err := r.APIReader.List(ctx, &pods, client.InNamespace(t.Namespace), client.MatchingLabels{labelTrigger: t.Name}); err != nil {
		return nil, err
	}
	var last *crewkubev1alpha1.TriggerRun
	var lastEnd time.Time
	for _, p := range pods.Items {
		for _, cs := range p.Status.ContainerStatuses {
			end := cs.State.Terminated
			if cs.Name != containerCall || end == nil || !end.FinishedAt.After(lastEnd) {
				continue
			}
			var res gate.CallResult
			run := &crewkubev1alpha1.TriggerRun{Status: crewkubev1alpha1.RunFailed, Error: end.Message}
			if json.Unmarshal([]byte(end.Message), &res) == nil {
				run.ID, run.Error = res.RunID, ""
				if res.Status != "" {
					run.Status = res.Status
				}
				if res.Error != nil {
					run.Error = res.Error.Code + ": " + res.Error.Detail
				}
			}
			if job := p.Labels[labelCronJobName]; job != "" {
				run.ScheduledTime = &metav1.Time{Time: gate.ScheduledTime(job, p.CreationTimestamp.Time)}
			}
			last, lastEnd = run, end.FinishedAt.Time
		}
	}
	return last, nil
}

// SetupWithManager reconciles a trigger when it, its objects, its Jobs, or an Agent of its namespace change.
func (r *AgentTriggerReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.AgentTrigger{}).
		Owns(&batchv1.CronJob{}).
		Owns(&corev1.ServiceAccount{}).
		Watches(&batchv1.Job{}, handler.EnqueueRequestsFromMapFunc(triggerOf)).
		Watches(&crewkubev1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(r.triggersOf)).
		Watches(&crewkubev1alpha1.InterfaceContract{}, handler.EnqueueRequestsFromMapFunc(r.triggersOf)).
		Named("agenttrigger").
		Complete(r)
}

func triggerOf(_ context.Context, o client.Object) []reconcile.Request {
	if name := o.GetLabels()[labelTrigger]; name != "" {
		return []reconcile.Request{{Namespace: o.GetNamespace(), Name: name}}
	}
	return nil
}

// triggersOf maps an Agent or a contract to every trigger of its namespace.
func (r *AgentTriggerReconciler) triggersOf(ctx context.Context, o client.Object) []reconcile.Request {
	var list crewkubev1alpha1.AgentTriggerList
	if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for _, t := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&t)})
	}
	return reqs
}
