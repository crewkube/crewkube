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
	"fmt"
	"slices"

	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// ApplicationReconciler reports on an Application's members, the Agents whose applicationRef names it.
// It writes only the Application's status: an Application never creates or changes workloads (0001 §2).
type ApplicationReconciler struct {
	client.Client
}

// +kubebuilder:rbac:groups=crewkube.com,resources=applications,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=applications/status,verbs=get;update;patch

// Reconcile sets the members, how many are Ready, the unresolved ones, and the Ready condition.
func (r *ApplicationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var app crewkubev1alpha1.Application
	if err := r.Get(ctx, req.NamespacedName, &app); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(app.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	status := app.Status.DeepCopy()
	status.ObservedGeneration, status.Agents, status.ReadyAgents, status.Unresolved = app.Generation, nil, 0, nil
	for _, a := range agents.Items {
		if a.Spec.ApplicationRef == nil || a.Spec.ApplicationRef.Name != app.Name {
			continue
		}
		status.Agents = append(status.Agents, a.Name)
		if meta.IsStatusConditionTrue(a.Status.Conditions, condReady) {
			status.ReadyAgents++
		}
		if c := meta.FindStatusCondition(a.Status.Conditions, condResolvedRefs); c != nil && c.Status == metav1.ConditionFalse {
			status.Unresolved = append(status.Unresolved, a.Name+": "+c.Reason)
		}
	}
	slices.Sort(status.Agents)
	slices.Sort(status.Unresolved)
	ready := metav1.Condition{Type: condReady, Status: metav1.ConditionTrue, Reason: "AllReady",
		Message: fmt.Sprintf("all %d Agents are Ready", len(status.Agents)), ObservedGeneration: app.Generation}
	switch {
	case len(status.Agents) == 0:
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, "NoMembers", "no Agent names this Application in its applicationRef"
	case int(status.ReadyAgents) < len(status.Agents):
		ready.Status, ready.Reason = metav1.ConditionFalse, "MembersNotReady"
		ready.Message = fmt.Sprintf("%d of %d Agents are Ready", status.ReadyAgents, len(status.Agents))
	}
	meta.SetStatusCondition(&status.Conditions, ready)
	if equality.Semantic.DeepEqual(status, &app.Status) {
		return ctrl.Result{}, nil
	}
	app.Status = *status
	return ctrl.Result{}, client.IgnoreNotFound(r.Status().Update(ctx, &app))
}

// SetupWithManager reconciles an Application when it changes or when an Agent that names it, or
// named it before the change, changes: the map function sees both the old and the new Agent.
func (r *ApplicationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	member := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		a, ok := o.(*crewkubev1alpha1.Agent)
		if !ok || a.Spec.ApplicationRef == nil {
			return nil
		}
		return []reconcile.Request{{Namespace: a.Namespace, Name: a.Spec.ApplicationRef.Name}}
	})
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.Application{}).
		Named("application").
		Watches(&crewkubev1alpha1.Agent{}, member).
		Complete(r)
}
