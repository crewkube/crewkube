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
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/flow"
)

const (
	labelFlow = "crewkube.com/flow"
	// flowEngineName names the Role and RoleBinding that let the flow engine mint Flow tokens.
	flowEngineName = "crewkube-flow-engine"
	// flowOutputsRole is the chart's ClusterRole for the engine's output Secrets, bound per namespace.
	flowOutputsRole = "crewkube-flow-engine-outputs"

	// flowArgoRole is the chart's ClusterRole with what Argo's executor needs, bound to Argo Flows' accounts.
	flowArgoRole = "crewkube-flow-argo-executor"
	// flowEngineArgoRole is the chart's ClusterRole for the engine's Workflows, bound where Argo Flows are.
	flowEngineArgoRole = "crewkube-flow-engine-argo"

	reasonInvalidStep        = "InvalidStep"
	reasonEngineNotInstalled = "EngineNotInstalled"
	reasonCallerNotAllowed   = "CallerNotAllowed"
	kindRoleBinding          = "RoleBinding"
	kindClusterRole          = "ClusterRole"
	verbCreate               = "create"
)

// flowServiceAccount is the ServiceAccount a Flow calls with.
func flowServiceAccount(name string) string { return "flow-" + name }

// FlowReconciler checks each Flow, generates its ServiceAccount, and lets the flow engine call as it
// (0001 §3, Identity): one Role per namespace allows creating tokens only for that namespace's Flow
// ServiceAccounts. The engine itself is a separate Deployment.
type FlowReconciler struct {
	client.Client
	// EngineURL is the flow engine's address; empty when the engine is not installed.
	EngineURL string
	// Engine is the flow engine's ServiceAccount.
	Engine types.NamespacedName
}

// +kubebuilder:rbac:groups=crewkube.com,resources=flows,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=flows/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=serviceaccounts/token,verbs=create
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterroles,verbs=bind,resourceNames=crewkube-flow-engine-outputs
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterroles,verbs=bind,resourceNames=crewkube-flow-argo-executor;crewkube-flow-engine-argo

// Reconcile checks the Flow's steps and targets, applies its ServiceAccount, and keeps the namespace's
// engine Role in step with its Flows.
func (r *FlowReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	if err := r.syncEngineAccess(ctx, req.Namespace); err != nil {
		return ctrl.Result{}, err
	}
	var f crewkubev1beta1.Flow
	if err := r.Get(ctx, req.NamespacedName, &f); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	reason, msg, err := r.check(ctx, &f)
	if err != nil {
		return ctrl.Result{}, err
	}
	sa := &corev1.ServiceAccount{APIVersion: "v1", Kind: kindServiceAccount, Namespace: f.Namespace,
		Name: flowServiceAccount(f.Name), Labels: map[string]string{labelManagedBy: managedBy, labelFlow: f.Name}}
	if err := applyOwned(ctx, r.Client, &f, "Flow", sa); err != nil {
		conflict, ok := errors.AsType[*ownershipConflict](err)
		if !ok {
			return ctrl.Result{}, err
		}
		reason, msg = "OwnershipConflict", conflict.Error()
	}
	f.Status.ObservedGeneration = f.Generation
	f.Status.ServiceAccount = sa.Name
	f.Status.URL = ""
	if r.EngineURL != "" {
		f.Status.URL = r.EngineURL + "/v1/namespaces/" + f.Namespace + "/flows/" + f.Name
	}
	ready := metav1.Condition{Type: condReady, Status: metav1.ConditionTrue, Reason: condReady,
		Message: fmt.Sprintf("%d steps, engine %s", len(f.Spec.Steps), engineOf(&f)), ObservedGeneration: f.Generation}
	if reason != "" {
		ready.Status, ready.Reason, ready.Message = metav1.ConditionFalse, reason, msg
	}
	meta.SetStatusCondition(&f.Status.Conditions, ready)
	var again time.Duration
	if reason == reasonEngineNotInstalled && engineOf(&f) == crewkubev1beta1.EngineArgo {
		again = 30 * time.Second // Argo may be installed later; nothing else wakes the Flow
	}
	return ctrl.Result{RequeueAfter: again}, client.IgnoreNotFound(r.Status().Update(ctx, &f))
}

// argoInstalled says whether the cluster knows Argo's Workflow kind.
func (r *FlowReconciler) argoInstalled() bool {
	_, err := r.RESTMapper().RESTMapping(argoWorkflow.GroupKind(), argoWorkflow.Version)
	return err == nil
}

func engineOf(f *crewkubev1beta1.Flow) crewkubev1beta1.FlowEngine {
	if f.Spec.Engine == "" {
		return crewkubev1beta1.EngineCrewKube
	}
	return f.Spec.Engine
}

// decisionRoute is a route over a decision step's choice, checked against its options (0001 §3).
var decisionRoute = regexp.MustCompile(`^\s*steps\.([a-zA-Z0-9]+)\.output\.decision\s*$`)

// The two forms of a step's when that skip it for some options of a decision (0.7.1 D3): the route
// needs no case for them. Whether any other CEL excludes an option cannot be decided in general.
var (
	whenNotOption = regexp.MustCompile(`^\s*steps\.([a-zA-Z0-9]+)\.output\.decision\s*!=\s*(?:'([^'\\]*)'|"([^"\\]*)")\s*$`)
	whenNotIn     = regexp.MustCompile(`^\s*!\s*\(\s*steps\.([a-zA-Z0-9]+)\.output\.decision\s+in\s+\[([^\]]*)\]\s*\)\s*$`)
	quoted        = regexp.MustCompile(`^\s*(?:'([^'\\]*)'|"([^"\\]*)")\s*$`)
)

// excludedOptions are the options of step decision's decision for which when skips the step.
func excludedOptions(when, decision string) map[string]bool {
	out := map[string]bool{}
	if m := whenNotOption.FindStringSubmatch(when); m != nil && m[1] == decision {
		out[m[2]+m[3]] = true
	} else if m := whenNotIn.FindStringSubmatch(when); m != nil && m[1] == decision {
		for item := range strings.SplitSeq(m[2], ",") {
			q := quoted.FindStringSubmatch(item)
			if q == nil {
				return map[string]bool{} // not a plain list of strings
			}
			out[q[1]+q[2]] = true
		}
	}
	return out
}

// check answers why the Flow cannot run, or "".
func (r *FlowReconciler) check(ctx context.Context, f *crewkubev1beta1.Flow) (reason, msg string, err error) {
	if err := flow.Check(&f.Spec); err != nil {
		return reasonInvalidStep, err.Error(), nil
	}
	switch {
	case r.EngineURL == "":
		return reasonEngineNotInstalled, "the flow engine is not installed (Helm value flowEngine.enabled)", nil
	case engineOf(f) == crewkubev1beta1.EngineArgo && !r.argoInstalled():
		return reasonEngineNotInstalled, "Argo Workflows is not installed: its Workflow kind is unknown", nil
	}
	assertsUser := slices.ContainsFunc(f.Spec.AllowedCallers, func(c crewkubev1beta1.Caller) bool { return c.AssertsUser })
	decisions := map[string]map[string]string{} // step -> options of the decision interface it calls
	for i := range f.Spec.Steps {
		s := &f.Spec.Steps[i]
		for _, t := range flow.Targets(s) {
			in, reason, msg, err := r.checkTarget(ctx, f, s.Name, t)
			if err != nil || reason != "" {
				return reason, msg, err
			}
			if in == nil {
				continue
			}
			if (in.RequireUserContext || in.RequireVerifiedUser) && !assertsUser {
				return "UserRequired", fmt.Sprintf("step %s: Agent %s interface %s/%s requires a user context; "+
					"add an allowedCallers entry with assertsUser to the Flow", s.Name, t.Agent, in.Name, in.Version), nil
			}
			if s.Call != nil && in.Decision != nil {
				decisions[s.Name] = in.Decision.Options
			}
		}
		if s.Route == nil {
			continue
		}
		m := decisionRoute.FindStringSubmatch(s.Route.On)
		if m == nil || decisions[m[1]] == nil {
			continue
		}
		options := decisions[m[1]]
		for c := range s.Route.Cases {
			if _, ok := options[c]; !ok {
				return reasonInvalidStep, fmt.Sprintf("step %s: case %s is no option of step %s", s.Name, c, m[1]), nil
			}
		}
		if s.Route.Default == nil {
			excluded := excludedOptions(s.When, m[1])
			for _, o := range sortedKeys(options) {
				if _, ok := s.Route.Cases[o]; !ok && !excluded[o] {
					return reasonInvalidStep, fmt.Sprintf("step %s: option %s of step %s has no case and there is no default",
						s.Name, o, m[1]), nil
				}
			}
		}
	}
	// shortcut: route cases with different output schemas are not reported (RouteSchemasDiffer); add it when routes feed typed steps.
	return "", "", nil
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

// checkTarget finds an agent target's interface and checks that it admits the Flow; a service target
// only has to exist.
func (r *FlowReconciler) checkTarget(ctx context.Context, f *crewkubev1beta1.Flow, step string,
	t crewkubev1beta1.StepTarget) (*crewkubev1beta1.Interface, string, string, error) {
	if t.Service != "" {
		var svc corev1.Service
		if err := r.Get(ctx, client.ObjectKey{Namespace: f.Namespace, Name: t.Service}, &svc); err != nil {
			if apierrors.IsNotFound(err) {
				return nil, reasonNoTarget, fmt.Sprintf("step %s: Service %s does not exist", step, t.Service), nil
			}
			return nil, "", "", err
		}
		return nil, "", "", nil
	}
	name, version := t.Interface, t.Version
	if name == "" {
		name = defaultInterface
	}
	if version == "" {
		version = "v1"
	}
	where := fmt.Sprintf("step %s: Agent %s interface %s/%s", step, t.Agent, name, version)
	var a crewkubev1beta1.Agent
	if err := r.Get(ctx, client.ObjectKey{Namespace: f.Namespace, Name: t.Agent}, &a); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, reasonNoTarget, fmt.Sprintf("step %s: Agent %s does not exist", step, t.Agent), nil
		}
		return nil, "", "", err
	}
	resolved, err := withContracts(ctx, r.Client, &a)
	if invalid, ok := errors.AsType[*invalidSpec](err); ok {
		return nil, reasonNoTarget, where + ": " + invalid.message, nil
	}
	if err != nil {
		return nil, "", "", err
	}
	interfaces := interfacesOf(&resolved.Spec)
	i := slices.IndexFunc(interfaces, func(in crewkubev1beta1.Interface) bool { return in.Name == name && in.Version == version })
	if i < 0 {
		return nil, reasonNoTarget, where + " does not exist", nil
	}
	if !slices.ContainsFunc(interfaces[i].AllowedCallers, func(c crewkubev1beta1.Caller) bool { return c.Flow == f.Name }) {
		return nil, reasonCallerNotAllowed, where + " has no allowedCallers entry flow: " + f.Name, nil
	}
	return &interfaces[i], "", "", nil
}

// syncEngineAccess lets the engine create tokens for exactly the namespace's Flow ServiceAccounts and
// keep output Secrets there. With no Flow left it removes both: a Role with no resourceNames would
// allow every ServiceAccount.
func (r *FlowReconciler) syncEngineAccess(ctx context.Context, namespace string) error {
	if r.Engine.Name == "" {
		return nil
	}
	var list crewkubev1beta1.FlowList
	if err := r.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return err
	}
	var accounts []string
	var argo []rbacv1.Subject // Argo runs each step as a Pod of the Flow's account; its executor reports through it
	for _, f := range list.Items {
		if f.DeletionTimestamp == nil {
			accounts = append(accounts, flowServiceAccount(f.Name))
			if engineOf(&f) == crewkubev1beta1.EngineArgo {
				argo = append(argo, rbacv1.Subject{Kind: kindServiceAccount, Name: flowServiceAccount(f.Name), Namespace: namespace})
			}
		}
	}
	slices.Sort(accounts)
	slices.SortFunc(argo, func(a, b rbacv1.Subject) int { return strings.Compare(a.Name, b.Name) })
	labels := map[string]string{labelManagedBy: managedBy}
	subjects := []rbacv1.Subject{{Kind: kindServiceAccount, Name: r.Engine.Name, Namespace: r.Engine.Namespace}}
	role := &rbacv1.Role{APIVersion: rbacAPI, Kind: kindRole, Namespace: namespace, Name: flowEngineName, Labels: labels,
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"serviceaccounts/token"},
			Verbs: []string{verbCreate}, ResourceNames: accounts}}}
	binding := &rbacv1.RoleBinding{APIVersion: rbacAPI, Kind: kindRoleBinding, Namespace: namespace, Name: flowEngineName,
		Labels: labels, Subjects: subjects,
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kindRole, Name: flowEngineName}}
	outputs := &rbacv1.RoleBinding{APIVersion: rbacAPI, Kind: kindRoleBinding, Namespace: namespace, Name: flowOutputsRole,
		Labels: labels, Subjects: subjects,
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kindClusterRole, Name: flowOutputsRole}}
	// Creating Workflows starts Pods, so the engine may do so only where Argo Flows are.
	executor := &rbacv1.RoleBinding{APIVersion: rbacAPI, Kind: kindRoleBinding, Namespace: namespace, Name: flowArgoRole,
		Labels: labels, Subjects: argo, RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kindClusterRole, Name: flowArgoRole}}
	workflows := &rbacv1.RoleBinding{APIVersion: rbacAPI, Kind: kindRoleBinding, Namespace: namespace, Name: flowEngineArgoRole,
		Labels: labels, Subjects: subjects,
		RoleRef: rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kindClusterRole, Name: flowEngineArgoRole}}
	for _, o := range []client.Object{executor, workflows} {
		var err error
		if len(argo) == 0 {
			err = client.IgnoreNotFound(r.Delete(ctx, o))
		} else {
			err = applyObject(ctx, r.Client, o)
		}
		if err != nil {
			return err
		}
	}
	for _, o := range []client.Object{role, binding, outputs} {
		var err error
		if len(accounts) == 0 {
			err = client.IgnoreNotFound(r.Delete(ctx, o))
		} else {
			err = applyObject(ctx, r.Client, o)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// SetupWithManager reconciles a Flow when it, its ServiceAccount, or an Agent, contract, or Service of
// its namespace change.
func (r *FlowReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1beta1.Flow{}).
		Owns(&corev1.ServiceAccount{}).
		Watches(&crewkubev1beta1.Agent{}, handler.EnqueueRequestsFromMapFunc(r.flowsOf)).
		Watches(&crewkubev1beta1.InterfaceContract{}, handler.EnqueueRequestsFromMapFunc(r.flowsOf)).
		Named("flow").
		Complete(r)
}

// flowsOf maps an object to every Flow of its namespace.
func (r *FlowReconciler) flowsOf(ctx context.Context, o client.Object) []reconcile.Request {
	var list crewkubev1beta1.FlowList
	if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for _, f := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&f)})
	}
	return reqs
}
