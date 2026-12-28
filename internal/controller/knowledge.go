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
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

const defaultKnowledgeMaxRecords = 10000

// knowledgeGrants says whether a knowledge's access admits the Agent.
func knowledgeGrants(k *crewkubev1alpha1.AgentKnowledge, a *crewkubev1alpha1.Agent) bool {
	return slices.ContainsFunc(k.Spec.Access, func(acc crewkubev1alpha1.KnowledgeAccess) bool {
		return selects(&acc.AgentSelector, a.Labels)
	})
}

// addKnowledge gives the gate the Agent's knowledge (0001 §6.10). A knowledge that is missing or does not
// grant the Agent access holds it back (KnowledgeAccessDenied); its records are in the memory store,
// which addMemories checks.
func (e *effective) addKnowledge(a *crewkubev1alpha1.Agent, refs *references) error {
	for _, ref := range a.Spec.Knowledge {
		k := refs.knowledge[ref.Name]
		if k == nil || !knowledgeGrants(k, a) {
			return &invalidSpec{"KnowledgeAccessDenied", "AgentKnowledge " + ref.Name + " does not exist or grants the agent no access"}
		}
		if slices.ContainsFunc(a.Spec.Memory, func(m crewkubev1alpha1.MemoryRef) bool { return m.Name == ref.Name }) {
			return &invalidSpec{reasonInvalidTool, "memory and knowledge " + ref.Name + " would both serve " + ref.Name + "_search"}
		}
		if err := toolClash(a, ref.Name, "knowledge"); err != nil {
			return err
		}
		embedding, err := embeddingOf(k.Spec.Embedding, "AgentKnowledge "+k.Name, a, refs)
		if err != nil {
			return err
		}
		gk := gate.Knowledge{Name: k.Name, Description: k.Spec.Description, MaxRecords: defaultKnowledgeMaxRecords,
			Guardrails: k.Spec.Guardrails, Editors: []string{}, Embedding: embedding, MinScore: minScore(k.Spec.MinScore)}
		if k.Spec.MaxRecords != nil {
			gk.MaxRecords = int(*k.Spec.MaxRecords)
		}
		if k.Spec.Retention != nil {
			gk.TTLSeconds = int(k.Spec.Retention.TTL.Duration / time.Second)
		}
		for _, ed := range k.Spec.Editors {
			gk.Editors = append(gk.Editors, "system:serviceaccount:"+a.Namespace+":"+ed.ServiceAccount)
		}
		e.gate.Knowledge = append(e.gate.Knowledge, gk)
	}
	return nil
}

// AgentKnowledgeReconciler reports how many Agents use each AgentKnowledge with access granted.
type AgentKnowledgeReconciler struct {
	client.Client
	// APIReader reads the store's Secret, which the operator does not cache.
	APIReader client.Reader
	Scheme    *runtime.Scheme
}

// +kubebuilder:rbac:groups=crewkube.com,resources=agentknowledges,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=agentknowledges/status,verbs=get;update;patch

func (r *AgentKnowledgeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var k crewkubev1alpha1.AgentKnowledge
	if err := r.Get(ctx, req.NamespacedName, &k); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(k.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	used := int32(0)
	for i := range agents.Items {
		a := &agents.Items[i]
		if slices.ContainsFunc(a.Spec.Knowledge, func(ref crewkubev1alpha1.KnowledgeRef) bool { return ref.Name == k.Name }) &&
			knowledgeGrants(&k, a) {
			used++
		}
	}
	records, again := countRecords(ctx, r.Client, cmpOr(r.APIReader, client.Reader(r.Client)), k.Namespace, "knowledge", k.Name,
		k.Status.Records, used)
	if k.Status.UsedBy == used && k.Status.ObservedGeneration == k.Generation && k.Status.Records == records {
		return ctrl.Result{RequeueAfter: again}, nil
	}
	k.Status.UsedBy, k.Status.ObservedGeneration, k.Status.Records = used, k.Generation, records
	return ctrl.Result{RequeueAfter: again}, r.Status().Update(ctx, &k)
}

func (r *AgentKnowledgeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.AgentKnowledge{}).
		Watches(&crewkubev1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(knowledgeOfAgent)).
		Named("agentknowledge").
		Complete(r)
}

// knowledgeOfAgent maps an Agent to the knowledge it names.
func knowledgeOfAgent(_ context.Context, o client.Object) []reconcile.Request {
	a, ok := o.(*crewkubev1alpha1.Agent)
	if !ok {
		return nil
	}
	var out []reconcile.Request
	for _, ref := range a.Spec.Knowledge {
		out = append(out, reconcile.Request{Namespace: a.Namespace, Name: ref.Name})
	}
	return out
}

// agentsUsingKnowledge maps an AgentKnowledge to the Agents of its namespace that name it.
func (r *AgentReconciler) agentsUsingKnowledge(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	var out []reconcile.Request
	for _, a := range agents.Items {
		if slices.ContainsFunc(a.Spec.Knowledge, func(ref crewkubev1alpha1.KnowledgeRef) bool { return ref.Name == o.GetName() }) {
			out = append(out, reconcile.Request{Namespace: a.Namespace, Name: a.Name})
		}
	}
	return out
}
