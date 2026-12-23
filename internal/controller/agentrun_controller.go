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
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

// runRetention is how long an async run is kept after it was accepted (0001 §6.2).
const runRetention = 7 * 24 * time.Hour

// AgentRunReconciler looks after the async runs the gates store (0001 §6.1): it marks a run Interrupted
// when the Pod that claimed it is gone, and deletes runs after the retention time or with their Agent.
// It reads only their metadata, never their payloads.
type AgentRunReconciler struct {
	client.Client
	// APIReader reads past the cache: an Agent created a moment ago may not be in it yet, and a run
	// deleted for a missing Agent loses its result. Nil trusts the cache.
	APIReader client.Reader
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// +kubebuilder:rbac:groups=crewkube.com,resources=agentruns,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=crewkube.com,resources=agentruns/status,verbs=get;update;patch

func (r *AgentRunReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	run := &metav1.PartialObjectMetadata{}
	run.SetGroupVersionKind(crewkubev1alpha1.GroupVersion.WithKind("AgentRun"))
	if err := r.Get(ctx, req.NamespacedName, run); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	expires := run.CreationTimestamp.Add(runRetention)
	agentKey := types.NamespacedName{Namespace: run.Namespace, Name: run.Labels[crewkubev1alpha1.RunLabelAgent]}
	agentGone := apierrors.IsNotFound(r.Get(ctx, agentKey, &crewkubev1alpha1.Agent{}))
	if agentGone && r.APIReader != nil {
		agentGone = apierrors.IsNotFound(r.APIReader.Get(ctx, agentKey, &crewkubev1alpha1.Agent{}))
	}
	if agentGone || !now.Before(expires) {
		return ctrl.Result{}, client.IgnoreNotFound(r.Delete(ctx, run))
	}
	if run.Labels[gate.RunLabelPhase] == string(crewkubev1alpha1.RunRunning) {
		pod := run.Annotations[gate.RunAnnotationPod]
		err := r.Get(ctx, types.NamespacedName{Namespace: run.Namespace, Name: pod}, &corev1.Pod{})
		if apierrors.IsNotFound(err) || pod == "" {
			if err := r.interrupt(ctx, run, "the Pod "+pod+" that ran it is gone"); err != nil {
				return ctrl.Result{}, err
			}
		} else if err != nil {
			return ctrl.Result{}, err
		}
	}
	return ctrl.Result{RequeueAfter: expires.Sub(now)}, nil
}

// interrupt ends a run Interrupted, keeping the timeline the gate wrote so far.
func (r *AgentRunReconciler) interrupt(ctx context.Context, run *metav1.PartialObjectMetadata, detail string) error {
	phase := crewkubev1alpha1.RunInterrupted
	status, _ := json.Marshal(map[string]any{"status": map[string]any{"phase": phase, "completionTime": metav1.Now(),
		"error": crewkubev1alpha1.RunError{Code: string(phase), Detail: detail}}})
	obj := &crewkubev1alpha1.AgentRun{Namespace: run.Namespace, Name: run.Name}
	if err := r.Status().Patch(ctx, obj, client.RawPatch(types.MergePatchType, status)); err != nil {
		return client.IgnoreNotFound(err)
	}
	label, _ := json.Marshal(map[string]any{"metadata": map[string]any{"labels": map[string]string{gate.RunLabelPhase: string(phase)}}})
	return client.IgnoreNotFound(r.Patch(ctx, obj, client.RawPatch(types.MergePatchType, label)))
}

func (r *AgentRunReconciler) SetupWithManager(mgr ctrl.Manager) error {
	// A Pod or an Agent that goes away concerns the runs of its agent.
	runsOf := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
		agent := o.GetName()
		if _, isPod := o.(*corev1.Pod); isPod {
			agent = o.GetLabels()[labelAgent]
		}
		list := &metav1.PartialObjectMetadataList{}
		list.SetGroupVersionKind(crewkubev1alpha1.GroupVersion.WithKind("AgentRunList"))
		if agent == "" || r.List(ctx, list, client.InNamespace(o.GetNamespace()),
			client.MatchingLabels{crewkubev1alpha1.RunLabelAgent: agent}) != nil {
			return nil
		}
		reqs := make([]reconcile.Request, 0, len(list.Items))
		for _, run := range list.Items {
			reqs = append(reqs, reconcile.Request{Namespace: run.Namespace, Name: run.Name})
		}
		return reqs
	})
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.AgentRun{}, builder.OnlyMetadata).
		Named("agentrun").
		Watches(&corev1.Pod{}, runsOf).
		Watches(&crewkubev1alpha1.Agent{}, runsOf).
		Complete(r)
}
