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

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

// catalogManager is the field manager of one Agent's key in the catalog ConfigMap. With one
// manager per Agent, server-side apply keeps every Agent's key apart, and an apply without the key
// removes it, so the shared ConfigMap needs no owner and no lock.
func catalogManager(agent string) string { return "crewkube-catalog/" + agent }

func catalogKey(agent string) string { return agent + ".json" }

// publishCatalog writes the Agent's entry into its namespace's catalog.
func (r *AgentReconciler) publishCatalog(ctx context.Context, a *crewkubev1alpha1.Agent, e *effective) error {
	if a.Labels[labelEvaluation] != "" {
		return nil // an evaluation's candidate is no interface for callers
	}
	application := ""
	if a.Spec.ApplicationRef != nil {
		application = a.Spec.ApplicationRef.Name
	}
	entry, err := gate.CatalogEntry(&e.agent, application)
	if err != nil {
		return err
	}
	return r.applyCatalog(ctx, a.Namespace, a.Name, map[string]string{catalogKey(a.Name): string(entry)})
}

// unpublishCatalog removes a deleted Agent's entry, if the catalog has one.
func (r *AgentReconciler) unpublishCatalog(ctx context.Context, namespace, agent string) error {
	var cm corev1.ConfigMap
	err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: gate.CatalogConfigMap}, &cm)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, ok := cm.Data[catalogKey(agent)]; !ok {
		return nil
	}
	return r.applyCatalog(ctx, namespace, agent, nil)
}

func (r *AgentReconciler) applyCatalog(ctx context.Context, namespace, agent string, data map[string]string) error {
	cm := &corev1.ConfigMap{
		APIVersion: "v1", Kind: kindConfigMap,
		Namespace: namespace, Name: gate.CatalogConfigMap,
		Labels: map[string]string{labelManagedBy: managedBy, "app.kubernetes.io/component": "catalog"},
		Data:   data,
	}
	u, err := toUnstructured(cm)
	if err != nil {
		return err
	}
	return r.Apply(ctx, client.ApplyConfigurationFromUnstructured(u), client.FieldOwner(catalogManager(agent)), client.ForceOwnership)
}
