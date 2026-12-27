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
	"slices"

	nodev1 "k8s.io/api/node/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const (
	reasonRuntimeClassNotFound = "RuntimeClassNotFound"
	ruleRuntime                = "runtime"
)

// +kubebuilder:rbac:groups=node.k8s.io,resources=runtimeclasses,verbs=get;list;watch

// resolveRuntimeClass refuses a RuntimeClass the cluster does not have: its Pods would never start.
func (r *AgentReconciler) resolveRuntimeClass(ctx context.Context, e *effective) error {
	if e.runtimeClass == "" {
		return nil
	}
	err := r.Get(ctx, types.NamespacedName{Name: e.runtimeClass}, &nodev1.RuntimeClass{})
	if apierrors.IsNotFound(err) {
		return &invalidSpec{reasonRuntimeClassNotFound, "RuntimeClass " + e.runtimeClass +
			" does not exist; the cluster administrator installs the sandbox and creates it"}
	}
	return err
}

// runtimeViolation reports an Agent that does not run under one of the rule's RuntimeClasses.
func runtimeViolation(r *crewkubev1alpha1.RuntimeRule, a *crewkubev1alpha1.Agent) bool {
	name := ""
	if w := a.Spec.Workload; w != nil {
		name = w.RuntimeClassName
	}
	return !slices.Contains(r.RuntimeClassNames, name)
}

// agentsWithRuntimeClass maps a RuntimeClass to the Agents that may run under it: those naming it, and
// those with a profile, which may set it.
func (r *AgentReconciler) agentsWithRuntimeClass(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range agents.Items {
		a := &agents.Items[i]
		if a.Spec.Profile != "" || (a.Spec.Workload != nil && a.Spec.Workload.RuntimeClassName == o.GetName()) {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(a)})
		}
	}
	return reqs
}
