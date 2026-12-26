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

package gate

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

func testRun(name, agent string) *crewkubev1alpha1.AgentRun {
	return &crewkubev1alpha1.AgentRun{Name: name, Labels: map[string]string{crewkubev1alpha1.RunLabelAgent: agent,
		RunLabelPhase: string(crewkubev1alpha1.RunAccepted)},
		Spec: crewkubev1alpha1.AgentRunSpec{Agent: agent, Interface: "ask", Version: "v1", Caller: "c"}}
}

// TestRunStoreBackends checks the run store semantics the gate relies on, in memory (the API server's
// behaviour) and in PostgreSQL.
func TestRunStoreBackends(t *testing.T) {
	backends := map[string]func(t *testing.T) RunStore{
		"memory": func(*testing.T) RunStore { return newMemStore() },
		"postgresql": func(t *testing.T) RunStore {
			s, err := NewPostgresRunStore(t.Context(), testPostgres(t, "runs-test"), "runs-test", "pod-a")
			if err != nil {
				t.Fatal(err)
			}
			return s
		},
	}
	for name, open := range backends {
		t.Run(name, func(t *testing.T) {
			s := open(t)
			ctx := t.Context()
			if err := s.Create(ctx, testRun("r1", "a")); err != nil {
				t.Fatal(err)
			}
			if err := s.Create(ctx, testRun("r1", "a")); !errors.Is(err, errRunConflict) {
				t.Fatalf("second create: %v", err)
			}
			_ = s.Create(ctx, testRun("r2", "a"))
			_ = s.Create(ctx, testRun("r3", "b"))
			if _, err := s.Get(ctx, "nope"); !errors.Is(err, errRunNotFound) {
				t.Fatalf("unknown run: %v", err)
			}

			list := func(sel string) int {
				t.Helper()
				m, err := s.List(ctx, sel)
				if err != nil {
					t.Fatal(err)
				}
				return len(m)
			}
			if n := list(crewkubev1alpha1.RunLabelAgent + "=a," + RunLabelPhase + "=Accepted"); n != 2 {
				t.Errorf("queued of a: %d", n)
			}
			if n := list(crewkubev1alpha1.RunLabelAgent); n != 3 {
				t.Errorf("all runs: %d", n)
			}

			// Two replicas claim r1 at the version they listed: exactly one wins.
			queued, _ := s.List(ctx, crewkubev1alpha1.RunLabelAgent+"=a")
			var rv string
			for _, m := range queued {
				if m.Name == "r1" {
					rv = m.ResourceVersion
				}
			}
			var wg sync.WaitGroup
			errs := make([]error, 2)
			for i := range errs {
				wg.Go(func() {
					errs[i] = s.SetPhase(ctx, "r1", rv, crewkubev1alpha1.RunRunning, map[string]string{RunAnnotationPod: "pod-a"})
				})
			}
			wg.Wait()
			if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), errRunConflict) {
				t.Fatalf("racing claims: %v", errs)
			}
			if n := list(crewkubev1alpha1.RunLabelAgent + "=a," + RunLabelPhase + " in (Accepted,Running)"); n != 2 {
				t.Errorf("queued and running of a: %d", n)
			}

			// A watch sees the next status write; status patches merge.
			r, _ := s.Get(ctx, "r1")
			seen := make(chan *crewkubev1alpha1.AgentRun, 1)
			go func() {
				_, _ = s.Watch(ctx, "r1", r.ResourceVersion, func(c *crewkubev1alpha1.AgentRun) bool { seen <- c; return true })
			}()
			if err := s.PatchStatus(ctx, "r1", map[string]any{fieldPhase: crewkubev1alpha1.RunRunning, "revision": "abc"}); err != nil {
				t.Fatal(err)
			}
			_ = s.PatchStatus(ctx, "r1", map[string]any{fieldTimeline: []crewkubev1alpha1.TimelineEntry{{Time: metav1.Now(), Tool: "x"}}})
			select {
			case c := <-seen:
				if c.Status.Revision != "abc" {
					t.Errorf("watched %+v", c.Status)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the watch saw no change")
			}
			if err := s.RequestCancel(ctx, "r1"); err != nil {
				t.Fatal(err)
			}
			r, _ = s.Get(ctx, "r1")
			if r.Status.Revision != "abc" || len(r.Status.Timeline) != 1 || !r.Spec.CancelRequested ||
				r.Annotations[RunAnnotationPod] != "pod-a" || r.Labels[RunLabelPhase] != string(crewkubev1alpha1.RunRunning) ||
				r.Spec.Interface != "ask" || r.CreationTimestamp.IsZero() {
				t.Errorf("stored run: %+v", r)
			}
		})
	}
}

// TestPostgresRunsInterruptAndRetention: a Running run whose Pod stopped beating is Interrupted, with its
// timeline kept; runs past the retention are deleted.
func TestPostgresRunsInterruptAndRetention(t *testing.T) {
	cfg := testPostgres(t, "runs-sweep")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	store, err := NewPostgresRunStore(ctx, cfg, "runs-sweep", "pod-alive")
	if err != nil {
		t.Fatal(err)
	}
	s := store.(*postgresRuns)
	for _, name := range []string{"lost", "alive", "old"} {
		if err := s.Create(ctx, testRun(name, "a")); err != nil {
			t.Fatal(err)
		}
	}
	_ = s.SetPhase(ctx, "lost", "", crewkubev1alpha1.RunRunning, map[string]string{RunAnnotationPod: "pod-gone"})
	_ = s.PatchStatus(ctx, "lost", map[string]any{fieldTimeline: []crewkubev1alpha1.TimelineEntry{{Time: metav1.Now(), Tool: "x"}}})
	_ = s.SetPhase(ctx, "alive", "", crewkubev1alpha1.RunRunning, map[string]string{RunAnnotationPod: "pod-alive"})
	if _, err := s.db.Exec(ctx, `UPDATE runs SET created = now() - interval '8 days' WHERE name = 'old'`); err != nil {
		t.Fatal(err)
	}
	if err := s.sweep(ctx); err != nil {
		t.Fatal(err)
	}
	lost, _ := s.Get(ctx, "lost")
	if lost.Labels[RunLabelPhase] != string(crewkubev1alpha1.RunInterrupted) || lost.Status.Error == nil ||
		len(lost.Status.Timeline) != 2 || lost.Status.CompletionTime == nil {
		t.Errorf("lost run: %+v %+v", lost.Labels, lost.Status)
	}
	if alive, _ := s.Get(ctx, "alive"); alive.Labels[RunLabelPhase] != string(crewkubev1alpha1.RunRunning) {
		t.Errorf("a run of a live Pod was interrupted: %+v", alive.Labels)
	}
	if _, err := s.Get(ctx, "old"); !errors.Is(err, errRunNotFound) {
		t.Errorf("a run past retention is kept: %v", err)
	}
}
