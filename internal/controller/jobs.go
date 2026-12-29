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
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
)

const (
	// labelServing marks a Job mode agent's serving replicas, the only Pods its Service selects.
	labelServing = "crewkube.com/serving"
	labelTrue    = "true"
	// labelRunTemplate marks the PodTemplate a Job mode agent's runs start from.
	labelRunTemplate = "crewkube.com/run-template"
	// labelRun names the run a Job runs.
	labelRun = "crewkube.com/run"
	// annotationConcurrency on the run template is the most Jobs of the agent at a time.
	annotationConcurrency = "crewkube.com/concurrency"
	runTemplateSuffix     = "-run"
	// runJobTTL is how long a finished run's Job stays; the run stays in the run store (0001 §9).
	runJobTTL = int32(3600)
)

// +kubebuilder:rbac:groups="",resources=podtemplates,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;patch;delete

// JobDispatcher starts a Job for each queued run of every Job mode agent, oldest first, while the agent
// has fewer than its concurrency running (0001 §9). The Job's gate claims exactly its run; a run
// cancelled before that makes the Job end at once. It runs on the leader.
// shortcut: polls every Interval and connects to a PostgreSQL run store per agent each time; watch the
// AgentRuns and keep a pool per store when Job mode agents become many.
type JobDispatcher struct {
	Client client.Client
	// APIReader reads a PostgreSQL run store's Secret uncached.
	APIReader client.Reader
	Interval  time.Duration
}

// Start dispatches until ctx ends.
func (d *JobDispatcher) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("jobs")
	tick := time.NewTicker(d.Interval)
	defer tick.Stop()
	for {
		if err := d.dispatch(ctx); err != nil && ctx.Err() == nil {
			log.Error(err, "queued runs not dispatched")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

func (d *JobDispatcher) dispatch(ctx context.Context) error {
	var templates corev1.PodTemplateList
	if err := d.Client.List(ctx, &templates, client.MatchingLabels{labelRunTemplate: labelTrue}); err != nil {
		return err
	}
	var errs []error
	for i := range templates.Items {
		errs = append(errs, d.dispatchAgent(ctx, &templates.Items[i]))
	}
	return errors.Join(errs...)
}

func (d *JobDispatcher) dispatchAgent(ctx context.Context, t *corev1.PodTemplate) error {
	agent := t.Labels[labelAgent]
	limit, _ := strconv.Atoi(t.Annotations[annotationConcurrency])
	// Read past the cache: a Job created a tick ago may not be in it yet, and counting it as missing
	// would start more runs than the agent's concurrency.
	var jobs batchv1.JobList
	if err := d.APIReader.List(ctx, &jobs, client.InNamespace(t.Namespace), client.MatchingLabels{labelAgent: agent},
		client.HasLabels{labelRun}); err != nil {
		return err
	}
	started, active := map[string]bool{}, 0
	for i := range jobs.Items {
		started[jobs.Items[i].Labels[labelRun]] = true
		if !jobFinished(&jobs.Items[i]) {
			active++
		}
	}
	if active >= max(limit, 1) {
		return nil
	}
	queued, err := queuedRuns(ctx, d.Client, d.APIReader, t.Namespace, agent)
	if err != nil {
		return err
	}
	for _, run := range queued {
		if active >= max(limit, 1) {
			break
		}
		if started[run] {
			continue // its Job has not claimed it yet, or failed before it could: the run waits for its TTL
		}
		if err := d.Client.Create(ctx, runJob(t, run)); err != nil && !apierrors.IsAlreadyExists(err) {
			return err
		}
		active++
	}
	return nil
}

// runJob is the Job of one run: the run template with the gate told to run only it. The template owns
// it, so the Job goes with the Agent.
func runJob(t *corev1.PodTemplate, run string) *batchv1.Job {
	template := *t.Template.DeepCopy()
	template.Labels[labelRun] = run
	for i, c := range template.Spec.Containers {
		if c.Name == "crewkube-gate" {
			template.Spec.Containers[i].Args = []string{"-run", run}
		}
	}
	return &batchv1.Job{
		Name: "run-" + run, Namespace: t.Namespace,
		Labels:          map[string]string{labelAgent: t.Labels[labelAgent], labelRun: run, labelManagedBy: managedBy},
		OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "PodTemplate", Name: t.Name, UID: t.UID}},
		Spec: batchv1.JobSpec{
			BackoffLimit:            new(int32(0)), // a retry would find its run claimed or finished
			TTLSecondsAfterFinished: new(runJobTTL),
			Template:                template,
		},
	}
}

// queuedRuns are the names of the agent's Accepted runs, oldest first: AgentRuns, or rows of the
// namespace's PostgreSQL run store.
func queuedRuns(ctx context.Context, c, apiReader client.Reader, namespace, agent string) ([]string, error) {
	store, claimed, err := stateStore(ctx, c, namespace, crewkubev1beta1.PurposeRuns)
	if err != nil {
		return nil, err
	}
	if claimed {
		if store == nil {
			return nil, errors.New("the run store of namespace " + namespace + " is not ready")
		}
		return postgresQueued(ctx, apiReader, store, agent)
	}
	var runs crewkubev1beta1.AgentRunList
	if err := c.List(ctx, &runs, client.InNamespace(namespace), client.MatchingLabels{
		crewkubev1beta1.RunLabelAgent: agent, gate.RunLabelPhase: string(crewkubev1beta1.RunAccepted)}); err != nil {
		return nil, err
	}
	slices.SortFunc(runs.Items, func(a, b crewkubev1beta1.AgentRun) int {
		if c := a.CreationTimestamp.Compare(b.CreationTimestamp.Time); c != 0 {
			return c
		}
		return strings.Compare(a.Name, b.Name)
	})
	names := make([]string, 0, len(runs.Items))
	for _, r := range runs.Items {
		names = append(names, r.Name)
	}
	return names, nil
}

func postgresQueued(ctx context.Context, apiReader client.Reader, s *crewkubev1beta1.StateStore, agent string) ([]string, error) {
	conn, err := connectRunStore(ctx, apiReader, s)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(ctx, `SELECT name FROM runs WHERE agent = $1 AND phase = 'Accepted' ORDER BY created, name`, agent)
	if noTable(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// removeOtherModes deletes what the agent's former workload mode needed.
func (r *AgentReconciler) removeOtherModes(ctx context.Context, a *crewkubev1beta1.Agent, e *effective) error {
	if e.onDemand == nil {
		if err := r.removeOnDemand(ctx, a); err != nil {
			return err
		}
	}
	if !e.jobMode {
		return r.removeRunTemplate(ctx, a)
	}
	return nil
}

// removeRunTemplate deletes the run template of an agent that left Job mode; its Jobs go with it.
func (r *AgentReconciler) removeRunTemplate(ctx context.Context, a *crewkubev1beta1.Agent) error {
	var t corev1.PodTemplate
	err := r.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: a.Name + runTemplateSuffix}, &t)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil || !metav1.IsControlledBy(&t, a) {
		return err
	}
	return client.IgnoreNotFound(r.Delete(ctx, &t))
}
