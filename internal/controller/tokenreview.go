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
	"slices"
	"sync"

	rbacv1 "k8s.io/api/rbac/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// tokenReviewBinding grants every agent's gate the one permission of the TokenReview fallback,
// create tokenreviews (0001 §14.1 decision 8). The chart creates it and its ClusterRole; the operator
// keeps its subjects equal to the Agents' ServiceAccounts, so no other workload gets the permission.
const tokenReviewBinding = "crewkube-gate-token-review"

// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterrolebindings,verbs=patch,resourceNames=crewkube-gate-token-review
// +kubebuilder:rbac:groups=rbac.authorization.k8s.io,resources=clusterroles,verbs=bind,resourceNames=crewkube-gate-token-review

// tokenReviewSubjects keeps the last subjects applied, so an unchanged list costs no request.
type tokenReviewSubjects struct {
	mu      sync.Mutex
	applied []rbacv1.Subject
}

// sync applies the binding's subjects: one per Agent, the ServiceAccount named like the Agent.
// shortcut: it lists every Agent on each reconcile, fine for hundreds of Agents; batch it when clusters hold thousands.
func (s *tokenReviewSubjects) sync(ctx context.Context, c client.Client) error {
	var agents crewkubev1alpha1.AgentList
	if err := c.List(ctx, &agents); err != nil {
		return err
	}
	subjects := []rbacv1.Subject{}
	for _, a := range agents.Items {
		if a.DeletionTimestamp == nil {
			subjects = append(subjects, rbacv1.Subject{Kind: kindServiceAccount, Namespace: a.Namespace, Name: a.Name})
		}
	}
	slices.SortFunc(subjects, func(a, b rbacv1.Subject) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Name, b.Name))
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.applied != nil && slices.Equal(s.applied, subjects) {
		return nil
	}
	if err := applyObject(ctx, c, &rbacv1.ClusterRoleBinding{
		Name:     tokenReviewBinding,
		RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kindClusterRole, Name: tokenReviewBinding},
		Subjects: subjects,
	}); err != nil {
		return err
	}
	s.applied = subjects
	return nil
}
