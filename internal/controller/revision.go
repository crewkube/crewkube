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
	"cmp"
	"context"
	"encoding/json"
	"slices"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	eventsv1 "k8s.io/api/events/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8slabels "k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// CacheOptions keeps only agent Pods, the gates' Events, the triggers' CronJobs, and the operator's Jobs in the operator's cache: it
// reads Pods for their image digests and must not hold every Pod of the cluster.
func CacheOptions() cache.Options {
	agentPods, _ := k8slabels.NewRequirement(labelAgent, selection.Exists, nil)
	triggers, _ := k8slabels.NewRequirement(labelTrigger, selection.Exists, nil)
	ours, _ := k8slabels.NewRequirement(labelManagedBy, selection.Equals, []string{managedBy})
	generated := k8slabels.NewSelector().Add(*ours)
	ofAgents := k8slabels.NewSelector().Add(*agentPods)
	return cache.Options{
		// Server-side apply makes managedFields the larger part of many objects; nothing here reads them.
		DefaultTransform: cache.TransformStripManagedFields(),
		ByObject: map[client.Object]cache.ByObject{
			// Only the CronJobs of AgentTriggers, and the Jobs of AgentTriggers and AgentEvaluations.
			&batchv1.CronJob{}: {Label: k8slabels.NewSelector().Add(*triggers)},
			&batchv1.Job{}:     {Label: generated},
			&corev1.Pod{}:      {Label: ofAgents},
			// The gates' dependency reports; other Events of the cluster stay out of the cache.
			&eventsv1.Event{}: {Label: ofAgents},
			// Kinds the operator reads only as objects it generated: the cluster's others stay out.
			// ConfigMaps, ServiceAccounts, Services, and EndpointSlices stay whole: Services and
			// evaluation cases can be anyone's.
			&appsv1.Deployment{}:            {Label: generated},
			&appsv1.ReplicaSet{}:            {Label: ofAgents},
			&appsv1.ControllerRevision{}:    {Label: ofAgents},
			&networkingv1.NetworkPolicy{}:   {Label: generated},
			&policyv1.PodDisruptionBudget{}: {Label: generated},
			&rbacv1.Role{}:                  {Label: generated},
			&rbacv1.RoleBinding{}:           {Label: generated},
		},
	}
}

// keptRevisions is how many agent revisions the operator keeps (0001 §8, Revisions).
const keptRevisions = 10

// revisionData is what a revision records: the effective configuration of both containers.
type revisionData struct {
	Agent json.RawMessage `json:"agent"`
	Gate  json.RawMessage `json:"gate"`
}

func revisionName(agent, digest string) string { return agent + "-" + digest }

// recordRevision stores the effective configuration as a ControllerRevision owned by the Agent, named
// after its digest, and keeps the newest keptRevisions besides it. An unchanged configuration writes
// nothing. It returns the revision's number.
func (r *AgentReconciler) recordRevision(ctx context.Context, a *crewkubev1beta1.Agent, e *effective) (int64, error) {
	var list appsv1.ControllerRevisionList
	if err := r.List(ctx, &list, client.InNamespace(a.Namespace), client.MatchingLabels{labelAgent: a.Name}); err != nil {
		return 0, err
	}
	name := revisionName(a.Name, e.digest)
	var next int64 = 1
	var existing *appsv1.ControllerRevision
	for i, cr := range list.Items {
		if cr.Name == name {
			existing = &list.Items[i]
		}
		next = max(next, cr.Revision+1)
	}
	if existing != nil {
		// A configuration that comes back, as in a rollback, becomes the newest revision again.
		if existing.Revision != next-1 {
			existing.Revision = next
			if err := r.Update(ctx, existing); err != nil {
				return 0, err
			}
		}
		return existing.Revision, nil
	}
	agentJSON, gateJSON, err := e.files()
	if err != nil {
		return 0, err
	}
	data, _ := json.Marshal(revisionData{Agent: agentJSON, Gate: gateJSON})
	cr := &appsv1.ControllerRevision{
		Name: name, Namespace: a.Namespace, Labels: labels(e),
		Data:     runtime.RawExtension{Raw: data},
		Revision: next,
	}
	if err := controllerutil.SetControllerReference(a, cr, r.Scheme); err != nil {
		return 0, err
	}
	if err := r.Create(ctx, cr); err != nil {
		return 0, err
	}

	// Keep the new revision and the keptRevisions-1 newest before it.
	owned := slices.DeleteFunc(list.Items, func(cr appsv1.ControllerRevision) bool { return !metav1.IsControlledBy(&cr, a) })
	slices.SortFunc(owned, func(x, y appsv1.ControllerRevision) int { return cmp.Compare(y.Revision, x.Revision) })
	for i := keptRevisions - 1; i < len(owned); i++ {
		if err := r.Delete(ctx, &owned[i]); client.IgnoreNotFound(err) != nil {
			return 0, err
		}
	}
	return next, nil
}

// appliedConfig reads the agent configuration the agent runs now from its revision, or nil before the first rollout.
func (r *AgentReconciler) appliedConfig(ctx context.Context, a *crewkubev1beta1.Agent) (*protocol.AgentConfig, error) {
	if a.Status.ConfigDigest == "" {
		return nil, nil
	}
	var cr appsv1.ControllerRevision
	err := r.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: revisionName(a.Name, a.Status.ConfigDigest)}, &cr)
	if apierrors.IsNotFound(err) {
		return nil, nil // an agent rolled out before revisions existed: nothing to compare against
	}
	if err != nil {
		return nil, err
	}
	var data revisionData
	var cfg protocol.AgentConfig
	if json.Unmarshal(cr.Data.Raw, &data) != nil || json.Unmarshal(data.Agent, &cfg) != nil {
		return nil, nil //nolint:nilerr // an unreadable old configuration cannot be compared; apply the new one
	}
	return &cfg, nil
}

// observedImages returns the image digests the agent's running Pods of the current configuration
// report, per container, so a moved tag is visible (0001 §8, Revisions).
func (r *AgentReconciler) observedImages(ctx context.Context, a *crewkubev1beta1.Agent, digest string) (
	[]crewkubev1beta1.ContainerImage, error) {
	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(a.Namespace), client.MatchingLabels{labelAgent: a.Name}); err != nil {
		return nil, err
	}
	seen := map[crewkubev1beta1.ContainerImage]bool{}
	var images []crewkubev1beta1.ContainerImage
	for _, p := range pods.Items {
		if p.Annotations[annotationDigest] != digest || p.DeletionTimestamp != nil {
			continue
		}
		for _, s := range p.Status.ContainerStatuses {
			if s.ImageID == "" {
				continue
			}
			img := crewkubev1beta1.ContainerImage{Container: s.Name, ImageID: s.ImageID}
			if !seen[img] {
				seen[img] = true
				images = append(images, img)
			}
		}
	}
	slices.SortFunc(images, func(x, y crewkubev1beta1.ContainerImage) int {
		return cmp.Or(cmp.Compare(x.Container, y.Container), cmp.Compare(x.ImageID, y.ImageID))
	})
	return images, nil
}
