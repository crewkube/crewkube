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

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
)

// publishCatalog writes the Agent's entry of its namespace's catalog: one ConfigMap per Agent, owned
// by it, so deleting the Agent removes its entry, and no namespace outgrows a ConfigMap's 1 MiB.
func (r *AgentReconciler) publishCatalog(ctx context.Context, a *crewkubev1beta1.Agent, e *effective) error {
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
	cm := &corev1.ConfigMap{
		APIVersion: "v1", Kind: kindConfigMap,
		ObjectMeta: objectMeta(e, gate.CatalogConfigMap(a.Name)),
		Data:       map[string]string{gate.CatalogKey: string(entry)},
	}
	cm.Labels[labelComponent] = gate.CatalogComponent
	return r.apply(ctx, a, cm)
}
