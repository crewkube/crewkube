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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// ModelProviderReconciler reports whether a ModelProvider can be used.
type ModelProviderReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=crewkube.com,resources=modelproviders,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=modelproviders/status,verbs=get;update;patch

// Reconcile sets the Ready condition.
// shortcut: in-cluster openai-compatible providers only; the model gateway for the other types comes in step 9.
func (r *ModelProviderReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var p crewkubev1alpha1.ModelProvider
	if err := r.Get(ctx, req.NamespacedName, &p); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	cond := metav1.Condition{Type: condReady, Status: metav1.ConditionTrue, Reason: "Ready",
		Message: "agents call this provider directly", ObservedGeneration: p.Generation}
	if p.Spec.Type != crewkubev1alpha1.ProviderOpenAICompatible {
		cond.Status, cond.Reason = metav1.ConditionFalse, "NotSupported"
		cond.Message = fmt.Sprintf("type %s needs the model gateway, which this version does not have yet", p.Spec.Type)
	}
	p.Status.ObservedGeneration = p.Generation
	meta.SetStatusCondition(&p.Status.Conditions, cond)
	return ctrl.Result{}, r.Status().Update(ctx, &p)
}

// SetupWithManager watches ModelProviders.
func (r *ModelProviderReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).For(&crewkubev1alpha1.ModelProvider{}).Named("modelprovider").Complete(r)
}
