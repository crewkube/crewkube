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
	"net/url"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

// ToolProviderReconciler checks each ToolProvider, resolves its address, and reports its users and the
// Degraded reports of the Agents using it (0003 §3, 0001 §8). It never connects to the server.
type ToolProviderReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// APIReader reads Secrets uncached: the operator caches only their metadata.
	APIReader client.Reader
}

// +kubebuilder:rbac:groups=crewkube.com,resources=toolproviders,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=toolproviders/status,verbs=get;update;patch

// Reconcile checks one ToolProvider.
func (r *ToolProviderReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var p crewkubev1alpha1.ToolProvider
	if err := r.Get(ctx, req.NamespacedName, &p); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	address, reason, msg, err := r.check(ctx, &p)
	if err != nil {
		return ctrl.Result{}, err
	}
	ready := metav1.Condition{Type: condReady, Status: metav1.ConditionTrue, Reason: condReady,
		Message: "agents call this server through their gates", ObservedGeneration: p.Generation}
	if reason != "" {
		ready.Status, ready.Reason, ready.Message, address = metav1.ConditionFalse, reason, msg, ""
	}

	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(p.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	var users, failing int32
	dependency := "toolprovider/" + p.Name + " "
	for _, a := range agents.Items {
		// An Agent outside access is never rolled out, so it does not count as a user.
		if admitted, err := gate.AccessAdmits(p.Spec.Access, a.Labels); err != nil || !admitted || !usesToolProvider(&a, p.Name) {
			continue
		}
		users++
		if c := meta.FindStatusCondition(a.Status.Conditions, condDegraded); c != nil &&
			c.Status == metav1.ConditionTrue && strings.Contains(c.Message, dependency) {
			failing++
		}
	}
	degraded := metav1.Condition{Type: condDegraded, Status: metav1.ConditionFalse, Reason: "Healthy",
		Message: "no Agent reports this server failing", ObservedGeneration: p.Generation}
	if failing > 0 {
		degraded.Status, degraded.Reason = metav1.ConditionTrue, "DependencyFailing"
		degraded.Message = fmt.Sprintf("%d of %d Agents using this server report it failing", failing, users)
	}

	status := p.Status.DeepCopy()
	status.ObservedGeneration, status.Address, status.UsedBy = p.Generation, address, users
	meta.SetStatusCondition(&status.Conditions, ready)
	meta.SetStatusCondition(&status.Conditions, degraded)
	if equality.Semantic.DeepEqual(status, &p.Status) {
		return ctrl.Result{}, nil
	}
	p.Status = *status
	return ctrl.Result{}, client.IgnoreNotFound(r.Status().Update(ctx, &p))
}

// check returns the server's address, or why it cannot be used.
func (r *ToolProviderReconciler) check(ctx context.Context, p *crewkubev1alpha1.ToolProvider) (address, reason, msg string, err error) {
	if p.Spec.Protocol != crewkubev1alpha1.ProtocolMCP {
		return "", "UnsupportedProtocol", fmt.Sprintf("protocol %s arrives in a later version; v0.2 supports mcp", p.Spec.Protocol), nil
	}
	switch ref := p.Spec.ServiceRef; {
	case ref != nil:
		var svc corev1.Service
		err := r.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: ref.Name}, &svc)
		if apierrors.IsNotFound(err) {
			return "", "ServiceNotFound", fmt.Sprintf("Service %s does not exist", ref.Name), nil
		}
		if err != nil {
			return "", "", "", err
		}
		i := slices.IndexFunc(svc.Spec.Ports, func(sp corev1.ServicePort) bool {
			return (ref.Port.Type == intstr.Int && sp.Port == ref.Port.IntVal) || (ref.Port.Type == intstr.String && sp.Name == ref.Port.StrVal)
		})
		if i < 0 {
			return "", "ServiceNotFound", fmt.Sprintf("Service %s has no port %s", ref.Name, ref.Port.String()), nil
		}
		path := p.Spec.Path
		if path == "" {
			path = "/mcp"
		}
		address = fmt.Sprintf("http://%s.%s.svc:%d%s", svc.Name, p.Namespace, svc.Spec.Ports[i].Port, path)
	default:
		u, perr := url.Parse(p.Spec.URL)
		if perr != nil || u.Host == "" {
			return "", reasonInvalidURL, "url must be an absolute http or https URL", nil
		}
		if !inCluster(p.Spec.URL) {
			return "", "EgressGatewayRequired", "an address outside the cluster needs the egress gateway (v0.4)", nil
		}
		address = p.Spec.URL
	}
	if ref := p.Spec.CredentialRef; ref != nil {
		var secret corev1.Secret
		err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: ref.Name}, &secret)
		if apierrors.IsNotFound(err) {
			return "", reasonSecretNotFound, fmt.Sprintf("Secret %s does not exist", ref.Name), nil
		}
		if err != nil {
			return "", "", "", err
		}
		if !usableBy(&metav1.PartialObjectMetadata{ObjectMeta: secret.ObjectMeta}, "toolprovider/"+p.Name) {
			return "", reasonSecretNotUsable, fmt.Sprintf("Secret %s does not allow this ToolProvider: its %s annotation must list toolprovider/%s",
				ref.Name, annotationUsableBy, p.Name), nil
		}
		if _, ok := secret.Data[ref.Key]; !ok {
			return "", reasonSecretKeyMissing, fmt.Sprintf("Secret %s has no key %s", ref.Name, ref.Key), nil
		}
	}
	return address, "", "", nil
}

func usesToolProvider(a *crewkubev1alpha1.Agent, name string) bool {
	return slices.ContainsFunc(a.Spec.Tools, func(t crewkubev1alpha1.Tool) bool {
		return t.Target.ToolProvider != nil && t.Target.ToolProvider.Name == name
	})
}

// SetupWithManager reconciles a ToolProvider when it, an Agent, a Service, or a Secret of its namespace changes.
func (r *ToolProviderReconciler) SetupWithManager(mgr ctrl.Manager) error {
	inNamespace := handler.EnqueueRequestsFromMapFunc(func(ctx context.Context, o client.Object) []reconcile.Request {
		var list crewkubev1alpha1.ToolProviderList
		if err := r.List(ctx, &list, client.InNamespace(o.GetNamespace())); err != nil {
			return nil
		}
		reqs := make([]reconcile.Request, 0, len(list.Items))
		for _, p := range list.Items {
			reqs = append(reqs, reconcile.Request{Namespace: p.Namespace, Name: p.Name})
		}
		return reqs
	})
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.ToolProvider{}).
		Named("toolprovider").
		Watches(&crewkubev1alpha1.Agent{}, inNamespace).
		Watches(&corev1.Service{}, inNamespace).
		Watches(&corev1.Secret{}, inNamespace, builder.OnlyMetadata).
		Complete(r)
}
