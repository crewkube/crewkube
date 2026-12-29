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
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

// ModelProviderReconciler checks each ModelProvider of a namespace, keeps the namespace's model
// gateway in line with the providers that need it, and reports readiness and users (0001 §8).
// It reconciles a namespace at a time: the gateway is shared by its providers.
type ModelProviderReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// APIReader reads Secrets uncached: the operator caches only their metadata.
	APIReader         client.Reader
	GateImage         string
	MetricsNamespaces []string
	GatewaySize       GatewaySize
}

// +kubebuilder:rbac:groups=crewkube.com,resources=modelproviders,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=modelproviders/status,verbs=get;update;patch
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=roles;rolebindings,verbs=get;list;watch;create;update;patch;delete

// Reconcile handles the namespace of the request.
func (r *ModelProviderReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	ns := req.Namespace
	var providers crewkubev1beta1.ModelProviderList
	if err := r.List(ctx, &providers, client.InNamespace(ns)); err != nil {
		return ctrl.Result{}, err
	}
	var agents crewkubev1beta1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(ns)); err != nil {
		return ctrl.Result{}, err
	}
	withProfiles(ctx, r.Client, agents.Items)

	conds := map[string]metav1.Condition{}
	var gatewayed []*crewkubev1beta1.ModelProvider
	for i := range providers.Items {
		p := &providers.Items[i]
		reason, msg, err := r.check(ctx, p)
		if err != nil {
			return ctrl.Result{}, err
		}
		conds[p.Name] = metav1.Condition{Type: condReady, Status: metav1.ConditionFalse, Reason: reason, Message: msg}
		if reason == "" && viaGateway(p) {
			gatewayed = append(gatewayed, p)
		}
	}
	slices.SortFunc(gatewayed, func(a, b *crewkubev1beta1.ModelProvider) int { return strings.Compare(a.Name, b.Name) })
	longestRun := defaultTimeout
	for _, a := range agents.Items {
		if l := a.Spec.Limits; l != nil && l.Budget != nil && l.Budget.MaxDuration != nil &&
			l.Budget.MaxDuration.Duration > longestRun {
			longestRun = l.Budget.MaxDuration.Duration
		}
	}
	gatewayReady, err := r.syncGateway(ctx, ns, gatewayed, longestRun)
	if err != nil {
		return ctrl.Result{}, err
	}

	for i := range providers.Items {
		p := &providers.Items[i]
		cond := conds[p.Name]
		switch {
		case cond.Reason != "":
		case viaGateway(p) && !gatewayReady:
			cond.Reason, cond.Message = "GatewayUnavailable", "the namespace's model gateway has no available replica yet"
		case viaGateway(p):
			cond.Status, cond.Reason, cond.Message = metav1.ConditionTrue, condReady, "agents reach this provider through the namespace's model gateway"
		default:
			cond.Status, cond.Reason, cond.Message = metav1.ConditionTrue, condReady, "agents call this provider directly"
		}
		cond.ObservedGeneration = p.Generation
		var users int32
		for _, a := range agents.Items {
			if a.Spec.Model.Provider == p.Name {
				users++
			}
		}
		status := p.Status.DeepCopy()
		status.ObservedGeneration, status.Gateway, status.UsedBy = p.Generation, viaGateway(p), users
		meta.SetStatusCondition(&status.Conditions, cond)
		if equality.Semantic.DeepEqual(status, &p.Status) {
			continue
		}
		p.Status = *status
		if err := r.Status().Update(ctx, p); err != nil {
			return ctrl.Result{}, client.IgnoreNotFound(err)
		}
	}
	return ctrl.Result{}, nil
}

// check returns why a provider cannot be used ("" when it can): its credential must name a key of a
// Secret that allows the provider in its usable-by annotation (0001 §7.2).
func (r *ModelProviderReconciler) check(ctx context.Context, p *crewkubev1beta1.ModelProvider) (string, string, error) {
	ref := p.Spec.CredentialRef
	if ref == nil {
		return "", "", nil
	}
	var secret corev1.Secret
	err := r.APIReader.Get(ctx, types.NamespacedName{Namespace: p.Namespace, Name: ref.Name}, &secret)
	if apierrors.IsNotFound(err) {
		return reasonSecretNotFound, fmt.Sprintf("Secret %s does not exist", ref.Name), nil
	}
	if err != nil {
		return "", "", err
	}
	if !usableBy(&metav1.PartialObjectMetadata{ObjectMeta: secret.ObjectMeta}, "modelprovider/"+p.Name) {
		return reasonSecretNotUsable, fmt.Sprintf("Secret %s does not allow this provider: its %s annotation must list modelprovider/%s",
			ref.Name, annotationUsableBy, p.Name), nil
	}
	if _, ok := secret.Data[ref.Key]; !ok {
		return reasonSecretKeyMissing, fmt.Sprintf("Secret %s has no key %s", ref.Name, ref.Key), nil
	}
	return "", "", nil
}

// syncGateway applies the namespace's model gateway for the providers that need it, or removes it
// when none does, and says whether it has an available replica.
func (r *ModelProviderReconciler) syncGateway(ctx context.Context, ns string, providers []*crewkubev1beta1.ModelProvider,
	longestRun time.Duration) (bool, error) {
	if len(providers) == 0 {
		for _, o := range gatewayObjects(ns) {
			if err := r.Delete(ctx, o); err != nil && !apierrors.IsNotFound(err) {
				return false, err
			}
		}
		return false, nil
	}
	c, err := discoverCluster(ctx, r.Client, r.GateImage, r.MetricsNamespaces)
	if err != nil {
		return false, err
	}
	c.modelGateway = r.GatewaySize
	objs, err := renderGateway(ns, providers, longestRun, c)
	if err != nil {
		return false, err
	}
	for _, o := range objs {
		if err := applyObject(ctx, r.Client, o); err != nil {
			return false, err
		}
	}
	var d appsv1.Deployment
	if err := r.Get(ctx, types.NamespacedName{Namespace: ns, Name: gatewayName}, &d); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	// One available replica is enough, but only once no Pod of an older configuration is left: such a Pod
	// can lack a new provider's key, and Agents of that provider would get ModelUnavailable from it.
	s := d.Status
	return s.ObservedGeneration >= d.Generation && s.Replicas == s.UpdatedReplicas && s.AvailableReplicas > 0, nil
}

// SetupWithManager reconciles a namespace whenever one of its providers, Agents, gateway
// Deployments, or Secrets changes. Secrets are watched by metadata only.
func (r *ModelProviderReconciler) SetupWithManager(mgr ctrl.Manager) error {
	toNamespace := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, o client.Object) []reconcile.Request {
		return []reconcile.Request{{Namespace: o.GetNamespace()}}
	})
	isGateway := predicate.NewPredicateFuncs(func(o client.Object) bool { return o.GetName() == gatewayName })
	return ctrl.NewControllerManagedBy(mgr).
		Named("modelprovider").
		Watches(&crewkubev1beta1.ModelProvider{}, toNamespace).
		Watches(&crewkubev1beta1.Agent{}, toNamespace).
		Watches(&crewkubev1beta1.AgentProfile{}, toNamespace).
		Watches(&appsv1.Deployment{}, toNamespace, builder.WithPredicates(isGateway)).
		Watches(&corev1.Secret{}, toNamespace, builder.OnlyMetadata).
		Complete(r)
}
