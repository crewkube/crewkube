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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

// Session defaults (0001 §6.8).
const (
	defaultSessionTTL      = 24 * time.Hour
	defaultSessionMaxTurns = 50
	maxStateSchema         = 8 << 10
	// sessionStoreFile is where the gate reads the session store's password; only the gate mounts it.
	sessionStoreFile = "statestore-password"
)

// needsSessions reports whether any interface of the Agent has a session.
func needsSessions(a *crewkubev1alpha1.Agent) bool {
	return slices.ContainsFunc(a.Spec.Interfaces, func(in crewkubev1alpha1.Interface) bool { return in.Session != nil })
}

// sessionStore returns the namespace's ready StateStore serving sessions, or nil.
func sessionStore(ctx context.Context, c client.Reader, namespace string) (*crewkubev1alpha1.StateStore, error) {
	var stores crewkubev1alpha1.StateStoreList
	if err := c.List(ctx, &stores, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	for i := range stores.Items {
		s := &stores.Items[i]
		c := meta.FindStatusCondition(s.Status.Conditions, condReady)
		if slices.Contains(s.Status.Serves, crewkubev1alpha1.PurposeSessions) && c != nil &&
			c.Status == metav1.ConditionTrue && c.ObservedGeneration == s.Generation {
			return s, nil
		}
	}
	return nil, nil
}

// addSessions configures the gate's sessions and their store; without a ready store, the Agent is not
// rolled out (SessionStoreUnavailable), never silently stateless.
func (e *effective) addSessions(a *crewkubev1alpha1.Agent, store *crewkubev1alpha1.StateStore) error {
	if !needsSessions(a) {
		return nil
	}
	if store == nil {
		return &invalidSpec{"SessionStoreUnavailable",
			"an interface has a session, and no ready StateStore in namespace " + a.Namespace + " serves sessions"}
	}
	e.gate.Sessions = map[string]*gate.SessionConfig{}
	for _, in := range a.Spec.Interfaces {
		s := in.Session
		if s == nil {
			continue
		}
		c := &gate.SessionConfig{TTLSeconds: int(defaultSessionTTL / time.Second), MaxTurns: defaultSessionMaxTurns,
			Owner: string(crewkubev1alpha1.SessionOwnerUser)}
		if s.TTL != nil {
			c.TTLSeconds = int(s.TTL.Round(time.Second) / time.Second)
		}
		if s.MaxTurns != nil {
			c.MaxTurns = int(*s.MaxTurns)
		}
		if s.MaxHistoryTokens != nil {
			c.MaxHistoryTokens = int(*s.MaxHistoryTokens)
		}
		if s.Owner != "" {
			c.Owner = string(s.Owner)
		}
		e.gate.Sessions[in.Name+"/"+in.Version] = c
	}
	ref := store.Spec.CredentialRef
	e.toolSecrets[sessionStoreFile] = corev1.SecretKeySelector{Name: ref.Name, Key: ref.Key}
	e.gate.SessionStore = &gate.StoreConfig{URL: store.Spec.URL, Username: store.Spec.Username,
		PasswordFile: serviceAccountDir + sessionStoreFile}
	return nil
}

// agentsInNamespace enqueues every Agent of an object's namespace, for StateStores: any of them may
// start or stop serving its sessions.
func (r *AgentReconciler) agentsInNamespace(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(o.GetNamespace())); err != nil {
		logf.FromContext(ctx).Error(err, "listing agents for a StateStore")
		return nil
	}
	var reqs []reconcile.Request
	for _, a := range agents.Items {
		if needsSessions(&a) {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&a)})
		}
	}
	return reqs
}
