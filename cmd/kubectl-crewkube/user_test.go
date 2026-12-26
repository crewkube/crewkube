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

package main

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

func TestJobResult(t *testing.T) {
	ended := func(phase corev1.PodPhase, msg string) *corev1.Pod {
		return &corev1.Pod{Status: corev1.PodStatus{Phase: phase, ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Message: msg}}}}}}
	}
	var c gate.EraseCounts
	if done, _ := jobResult(&corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodRunning}}, &c); done {
		t.Error("a running Pod has a result")
	}
	done, err := jobResult(ended(corev1.PodSucceeded, `{"sessions":2,"runs":1,"memoryRecords":3}`), &c)
	if !done || err != nil ||
		c != (gate.EraseCounts{Sessions: 2, Runs: 1, MemoryRecords: 3}) {
		t.Errorf("succeeded: %+v %v", c, err)
	}
	if done, err := jobResult(ended(corev1.PodFailed, "memory: connection refused"), &c); !done || err == nil {
		t.Errorf("failed: %v", err)
	}
}

func object(t *testing.T, obj any) runtime.Object {
	t.Helper()
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		t.Fatal(err)
	}
	return &unstructured.Unstructured{Object: u}
}

func TestStoresAndRuns(t *testing.T) {
	ready := []metav1.Condition{{Type: "Ready", Status: metav1.ConditionTrue}}
	store := func(name string, serves ...crewkubev1alpha1.StatePurpose) *crewkubev1alpha1.StateStore {
		return &crewkubev1alpha1.StateStore{
			APIVersion: crewkubev1alpha1.GroupVersion.String(), Kind: "StateStore",
			Name: name, Namespace: "shop",
			Spec: crewkubev1alpha1.StateStoreSpec{URL: "postgresql://db/x", Username: "shop", Serves: serves,
				CredentialRef: crewkubev1alpha1.SecretKeyRef{Name: name + "-secret", Key: "password"}},
			Status: crewkubev1alpha1.StateStoreStatus{Serves: serves, Conditions: ready}}
	}
	run := func(name, user string, phase crewkubev1alpha1.RunPhase) *crewkubev1alpha1.AgentRun {
		return &crewkubev1alpha1.AgentRun{
			APIVersion: crewkubev1alpha1.GroupVersion.String(), Kind: "AgentRun",
			Name: name, Namespace: "shop",
			Spec: crewkubev1alpha1.AgentRunSpec{User: user}, Status: crewkubev1alpha1.AgentRunStatus{Phase: phase}}
	}
	scheme := runtime.NewScheme()
	lists := map[schema.GroupVersionResource]string{stateStores: "StateStoreList", agentRuns: "AgentRunList"}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, lists,
		object(t, store("pg", crewkubev1alpha1.PurposeSessions, crewkubev1alpha1.PurposeMemory)),
		object(t, run("done", "alice", crewkubev1alpha1.RunSucceeded)),
		object(t, run("busy", "alice", crewkubev1alpha1.RunRunning)),
		object(t, run("bobs", "bob", crewkubev1alpha1.RunSucceeded)))

	f := &gate.EraseFile{Namespace: "shop", User: "alice"}
	secrets, err := storesFor(t.Context(), dyn, f)
	if err != nil || f.Sessions == nil || f.Memory == nil || f.Runs != nil || len(secrets) != 1 ||
		secrets["pg"].Name != "pg-secret" || f.Memory.PasswordFile != credentialsDir+"pg" {
		t.Fatalf("stores: %+v %+v %v", f, secrets, err)
	}

	export := &gate.Export{}
	var counts gate.EraseCounts
	exportAlice := &gate.EraseFile{Namespace: "shop", User: "alice", Export: true}
	if err := userRuns(t.Context(), dyn, exportAlice, &counts, export); err != nil || len(export.Runs) != 2 {
		t.Fatalf("export: %d %v", len(export.Runs), err)
	}
	err = userRuns(t.Context(), dyn, f, &counts, export)
	if err != nil || counts.Runs != 1 || counts.RunsInProgress != 1 {
		t.Fatalf("erase: %+v %v", counts, err)
	}
	left, _ := dyn.Resource(agentRuns).Namespace("shop").List(t.Context(), metav1.ListOptions{})
	if len(left.Items) != 2 {
		t.Errorf("left: %d runs, want busy and bobs", len(left.Items))
	}

	// A store that is not ready may hold the user's data: no erase without it.
	notReady := store("redis", crewkubev1alpha1.PurposeSessions)
	notReady.Status.Conditions = nil
	dyn = dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme, lists, object(t, notReady))
	if _, err := storesFor(t.Context(), dyn, &gate.EraseFile{Namespace: "shop", User: "alice"}); err == nil {
		t.Error("a store that is not ready was skipped")
	}
}
