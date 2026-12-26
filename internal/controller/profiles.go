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
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// profileSections are the Agent fields a profile may default (0003 §7).
var profileSections = []string{"model", "runner", "limits", "workload"}

// applyProfile fills the Agent's unset fields of the four sections from the profile it names, in memory
// only: the spec is never written back. A missing profile is ProfileNotFound. The merged values are
// part of the configuration digest, so a profile change rolls out the Agents that name it.
func applyProfile(ctx context.Context, c client.Reader, a *crewkubev1alpha1.Agent) error {
	if a.Spec.Profile == "" {
		return nil
	}
	var p crewkubev1alpha1.AgentProfile
	err := c.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: a.Spec.Profile}, &p)
	if apierrors.IsNotFound(err) {
		return &invalidSpec{"ProfileNotFound", fmt.Sprintf("AgentProfile %s does not exist in namespace %s", a.Spec.Profile, a.Namespace)}
	}
	if err != nil {
		return err
	}
	return mergeProfile(&a.Spec, &p.Spec)
}

// withProfiles applies each Agent's profile, for readers that only look; an Agent whose profile is
// missing keeps its own fields.
func withProfiles(ctx context.Context, c client.Reader, agents []crewkubev1alpha1.Agent) {
	for i := range agents {
		_ = applyProfile(ctx, c, &agents[i])
	}
}

// mergeProfile merges field by field: the Agent's value wins, objects merge, lists and scalars replace.
func mergeProfile(spec *crewkubev1alpha1.AgentSpec, p *crewkubev1alpha1.AgentProfileSpec) error {
	var own, defaults map[string]any
	if err := roundTrip(spec, &own); err != nil {
		return err
	}
	if err := roundTrip(p, &defaults); err != nil {
		return err
	}
	for _, k := range profileSections {
		if d, ok := defaults[k]; ok {
			own[k] = withDefaults(own[k], d)
		}
	}
	var merged crewkubev1alpha1.AgentSpec
	if err := roundTrip(own, &merged); err != nil {
		return err
	}
	*spec = merged
	return nil
}

func withDefaults(own, defaults any) any {
	o, isMap := own.(map[string]any)
	d, defaultIsMap := defaults.(map[string]any)
	switch {
	case own == nil:
		return defaults
	case !isMap || !defaultIsMap:
		return own
	}
	for k, v := range d {
		o[k] = withDefaults(o[k], v)
	}
	return o
}

func roundTrip(from, to any) error {
	b, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, to)
}

// AgentProfileReconciler counts the Agents that name each profile.
type AgentProfileReconciler struct {
	client.Client
}

// +kubebuilder:rbac:groups=crewkube.com,resources=agentprofiles,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=agentprofiles/status,verbs=get;update;patch

func (r *AgentProfileReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var p crewkubev1alpha1.AgentProfile
	if err := r.Get(ctx, req.NamespacedName, &p); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(p.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	var users int32
	for _, a := range agents.Items {
		if a.Spec.Profile == p.Name {
			users++
		}
	}
	if p.Status.UsedBy == users && p.Status.ObservedGeneration == p.Generation {
		return ctrl.Result{}, nil
	}
	p.Status.UsedBy, p.Status.ObservedGeneration = users, p.Generation
	return ctrl.Result{}, r.Status().Update(ctx, &p)
}

func (r *AgentProfileReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.AgentProfile{}).
		Watches(&crewkubev1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(profileOfAgent)).
		Named("agentprofile").
		Complete(r)
}

func profileOfAgent(_ context.Context, o client.Object) []reconcile.Request {
	a, ok := o.(*crewkubev1alpha1.Agent)
	if !ok || a.Spec.Profile == "" {
		return nil
	}
	return []reconcile.Request{{Namespace: a.Namespace, Name: a.Spec.Profile}}
}

// agentsNamingProfile maps a profile to the Agents that name it, so a change rolls them out.
func (r *AgentReconciler) agentsNamingProfile(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	var out []reconcile.Request
	for _, a := range agents.Items {
		if a.Spec.Profile == o.GetName() {
			out = append(out, reconcile.Request{Namespace: a.Namespace, Name: a.Name})
		}
	}
	return out
}
