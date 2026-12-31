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
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/schema"
)

const (
	reasonIncompatible  = "IncompatibleInterfaceChange"
	reasonInvalidTool   = "InvalidTool"
	reasonInvalidSchema = "InvalidSchema"
)

// withContracts returns the Agent with the description and schemas of every contract interface and every
// contract service tool filled in from its InterfaceContract, so everything after it (schemas, compatibility,
// revision, peer tools) treats them as inline. The Agent itself is not changed.
func withContracts(ctx context.Context, r client.Reader, a *crewkubev1beta1.Agent) (*crewkubev1beta1.Agent, error) {
	if !slices.ContainsFunc(a.Spec.Interfaces, func(in crewkubev1beta1.Interface) bool { return in.Contract != "" }) &&
		!slices.ContainsFunc(a.Spec.Tools, func(t crewkubev1beta1.Tool) bool {
			return t.Target.Service != nil && t.Target.Service.Contract != nil
		}) {
		return a, nil
	}
	a = a.DeepCopy()
	for i := range a.Spec.Interfaces {
		in := &a.Spec.Interfaces[i]
		if in.Contract == "" {
			continue
		}
		c, cv, err := contractVersionOf(ctx, r, a.Namespace, in.Contract, in.Version, "interface "+in.Name+"/"+in.Version)
		if err != nil {
			return nil, err
		}
		in.Description, in.InputSchema, in.OutputSchema = c.Spec.Description, cv.InputSchema, cv.OutputSchema
		if cv.Decision != nil {
			in.Decision = &crewkubev1beta1.Decision{Options: cv.Decision.Options, Reason: cv.Decision.Reason}
		}
	}
	for _, t := range a.Spec.Tools {
		s := t.Target.Service
		if s == nil || s.Contract == nil {
			continue
		}
		_, cv, err := contractVersionOf(ctx, r, a.Namespace, s.Contract.Name, s.Contract.Version, "tool "+t.Name)
		if err != nil {
			return nil, err
		}
		if cv.Decision != nil {
			return nil, &invalidSpec{reasonInvalidTool, fmt.Sprintf("tool %s: InterfaceContract %s %s is a decision, which only agents implement",
				t.Name, s.Contract.Name, s.Contract.Version)}
		}
		s.InputSchema, s.OutputSchema = cv.InputSchema, cv.OutputSchema
	}
	return a, nil
}

// contractVersionOf reads one version of a contract; who names what it is for in errors.
func contractVersionOf(ctx context.Context, r client.Reader, namespace, name, version, who string) (
	*crewkubev1beta1.InterfaceContract, *crewkubev1beta1.ContractVersion, error) {
	var c crewkubev1beta1.InterfaceContract
	err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &c)
	if apierrors.IsNotFound(err) {
		return nil, nil, &invalidSpec{"ContractNotFound",
			fmt.Sprintf("%s: InterfaceContract %s does not exist in namespace %s", who, name, namespace)}
	}
	if err != nil {
		return nil, nil, err
	}
	v := slices.IndexFunc(c.Spec.Versions, func(v crewkubev1beta1.ContractVersion) bool { return v.Version == version })
	if v < 0 {
		return nil, nil, &invalidSpec{"ContractVersionMissing", fmt.Sprintf("%s: InterfaceContract %s has no version %s", who, name, version)}
	}
	return &c, &c.Spec.Versions[v], nil
}

// InterfaceContractReconciler checks each contract's schemas and lists the Agents implementing it.
type InterfaceContractReconciler struct {
	client.Client
}

// +kubebuilder:rbac:groups=crewkube.com,resources=interfacecontracts,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=interfacecontracts/status,verbs=get;update;patch

// Reconcile writes the contract's implementations and whether its schemas compile.
func (r *InterfaceContractReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var c crewkubev1beta1.InterfaceContract
	if err := r.Get(ctx, req.NamespacedName, &c); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents crewkubev1beta1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(c.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	status := c.Status.DeepCopy()
	status.ObservedGeneration, status.Implementations = c.Generation, implementations(&c, agents.Items)
	ready := metav1.Condition{Type: condReady, Status: metav1.ConditionTrue, Reason: condReady,
		Message: "every version's schemas compile", ObservedGeneration: c.Generation}
	if err := compileContract(&c); err != nil {
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reasonInvalidSchema, err.Error()
	}
	meta.SetStatusCondition(&status.Conditions, ready)
	c.Status = *status
	return ctrl.Result{}, client.IgnoreNotFound(r.Status().Update(ctx, &c))
}

// implementations lists, per version of the contract, the Agents implementing it and those refusing an
// incompatible edit of it.
func implementations(c *crewkubev1beta1.InterfaceContract, agents []crewkubev1beta1.Agent) []crewkubev1beta1.ContractImplementation {
	// The cache lists in no fixed order: by name, the status changes only when the implementations do.
	agents = slices.SortedFunc(slices.Values(agents), func(x, y crewkubev1beta1.Agent) int { return strings.Compare(x.Name, y.Name) })
	out := make([]crewkubev1beta1.ContractImplementation, 0, len(c.Spec.Versions))
	for _, v := range c.Spec.Versions {
		impl := crewkubev1beta1.ContractImplementation{Version: v.Version}
		for _, a := range agents {
			for _, in := range a.Spec.Interfaces {
				if in.Contract != c.Name || in.Version != v.Version {
					continue
				}
				impl.Agents = append(impl.Agents, a.Name)
				refs := meta.FindStatusCondition(a.Status.Conditions, condResolvedRefs)
				if refs != nil && refs.Reason == reasonIncompatible &&
					strings.HasPrefix(refs.Message, "interface "+in.Name+"/"+in.Version+":") {
					impl.Incompatible = append(impl.Incompatible, a.Name)
				}
			}
		}
		out = append(out, impl)
	}
	return out
}

func compileContract(c *crewkubev1beta1.InterfaceContract) error {
	compiler := schema.NewCompiler()
	for _, v := range c.Spec.Versions {
		id := c.Name + "/" + v.Version
		if _, err := compiler.Compile(id+"/input", json.RawMessage(v.InputSchema.Raw)); err != nil {
			return err
		}
		if v.OutputSchema != nil {
			if _, err := compiler.Compile(id+"/output", json.RawMessage(v.OutputSchema.Raw)); err != nil {
				return err
			}
		}
	}
	return nil
}

// SetupWithManager reconciles a contract when it or an Agent of its namespace changes.
func (r *InterfaceContractReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1beta1.InterfaceContract{}).
		Watches(&crewkubev1beta1.Agent{}, handler.EnqueueRequestsFromMapFunc(r.contractsOf)).
		Named("interfacecontract").
		Complete(r)
}

// contractsOf maps an Agent to every contract of its namespace: one it stopped implementing must drop it too.
func (r *InterfaceContractReconciler) contractsOf(ctx context.Context, o client.Object) []reconcile.Request {
	var contracts crewkubev1beta1.InterfaceContractList
	if err := r.List(ctx, &contracts, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(contracts.Items))
	for _, c := range contracts.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&c)})
	}
	return reqs
}

// agentsOfNamespace maps an InterfaceContract or an AgentPolicy to every Agent of its namespace: for a contract, those implementing it, and
// those calling an implementation, whose tool takes the implementation's input schema.
func (r *AgentReconciler) agentsOfNamespace(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1beta1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(agents.Items))
	for _, a := range agents.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&a)})
	}
	return reqs
}
