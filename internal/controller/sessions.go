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

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

// Session defaults (0001 §6.8).
const (
	defaultSessionTTL      = 24 * time.Hour
	defaultSessionMaxTurns = 50
	maxStateSchema         = 8 << 10
	// sessionStoreFile and runStoreFile are where the gate reads the stores' passwords; only the gate mounts them.
	sessionStoreFile = "statestore-password"
	runStoreFile     = "runstore-password"
	artifactsFile    = "artifactstore-secret-key"
)

// needsSessions reports whether any interface of the Agent has a session.
func needsSessions(a *crewkubev1alpha1.Agent) bool {
	return slices.ContainsFunc(a.Spec.Interfaces, func(in crewkubev1alpha1.Interface) bool { return in.Session != nil })
}

// sessionStore returns the namespace's ready StateStore serving sessions, or nil.
func sessionStore(ctx context.Context, c client.Reader, namespace string) (*crewkubev1alpha1.StateStore, error) {
	s, _, err := stateStore(ctx, c, namespace, crewkubev1alpha1.PurposeSessions)
	return s, err
}

// stateStore returns the namespace's ready StateStore serving the purpose, or nil, and whether a store
// claims the purpose at all (ready or not).
func stateStore(ctx context.Context, c client.Reader, namespace string,
	purpose crewkubev1alpha1.StatePurpose) (*crewkubev1alpha1.StateStore, bool, error) {
	var stores crewkubev1alpha1.StateStoreList
	if err := c.List(ctx, &stores, client.InNamespace(namespace)); err != nil {
		return nil, false, err
	}
	claimed := false
	for i := range stores.Items {
		s := &stores.Items[i]
		if !slices.Contains(s.Spec.Serves, purpose) || s.DeletionTimestamp != nil {
			continue
		}
		claimed = true
		c := meta.FindStatusCondition(s.Status.Conditions, condReady)
		if slices.Contains(s.Status.Serves, purpose) && c != nil &&
			c.Status == metav1.ConditionTrue && c.ObservedGeneration == s.Generation {
			return s, true, nil
		}
	}
	return nil, claimed, nil
}

// addRunStore points the gate at the namespace's PostgreSQL run store, if a StateStore serves runs; then
// async runs are rows there, not AgentRun objects. A claimed store that is not ready holds the Agent back
// (RunStoreUnavailable): its runs never go silently to another store.
func (e *effective) addRunStore(a *crewkubev1alpha1.Agent, store *crewkubev1alpha1.StateStore, claimed bool) error {
	if !claimed {
		return nil
	}
	if store == nil {
		return &invalidSpec{"RunStoreUnavailable",
			"a StateStore in namespace " + a.Namespace + " serves runs and is not ready"}
	}
	file := runStoreFile
	if s := e.gate.SessionStore; s != nil && s.URL == store.Spec.URL && s.Username == store.Spec.Username {
		file = sessionStoreFile // the same store and credential: one mounted password
	}
	ref := store.Spec.CredentialRef
	e.toolSecrets[file] = corev1.SecretKeySelector{Name: ref.Name, Key: ref.Key}
	e.gate.RunStore = &gate.StoreConfig{URL: store.Spec.URL, Username: store.Spec.Username,
		PasswordFile: serviceAccountDir + file}
	return nil
}

// addStores configures the gate's session, run, and artifact stores.
func (e *effective) addStores(a *crewkubev1alpha1.Agent, refs *references) error {
	if err := e.addSessions(a, refs.sessionStore); err != nil {
		return err
	}
	if err := e.addRunStore(a, refs.runStore, refs.runsClaimed); err != nil {
		return err
	}
	return e.addArtifactStore(a, refs.artifactStore, refs.artifactsClaimed)
}

// addArtifactStore gives the gate the namespace's artifact store; without one runs cannot write
// artifacts, and a store that claims them but is not ready holds the rollout (ArtifactStoreUnavailable).
func (e *effective) addArtifactStore(a *crewkubev1alpha1.Agent, store *crewkubev1alpha1.StateStore, claimed bool) error {
	if !claimed {
		return nil
	}
	if store == nil {
		return &invalidSpec{gate.ArtifactStoreUnavailable,
			"a StateStore in namespace " + a.Namespace + " serves artifacts and is not ready"}
	}
	ref := store.Spec.CredentialRef
	e.toolSecrets[artifactsFile] = corev1.SecretKeySelector{Name: ref.Name, Key: ref.Key}
	e.gate.ArtifactStore = &gate.StoreConfig{URL: store.Spec.URL, Username: store.Spec.Username,
		PasswordFile: serviceAccountDir + artifactsFile}
	e.gate.PresignArtifacts = store.Spec.PresignedURLs
	return nil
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
