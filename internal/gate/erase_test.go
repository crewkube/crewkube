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
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const (
	aliceID = "000000000000000000000000000000a1"
	groupID = "000000000000000000000000000000a2"
	bobID   = "000000000000000000000000000000b1"
)

// TestEraseSessions erases a user's own and group sessions on each backend; export changes nothing,
// and another user's session stays.
func TestEraseSessions(t *testing.T) {
	const ns = "erase-test"
	backends := map[string]func(t *testing.T) *StoreConfig{
		"redis": func(t *testing.T) *StoreConfig {
			pw := filepath.Join(t.TempDir(), "password")
			if err := os.WriteFile(pw, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return &StoreConfig{URL: "redis://" + miniredis.RunT(t).Addr(), PasswordFile: pw}
		},
		"postgresql": func(t *testing.T) *StoreConfig { return testPostgres(t, ns) },
	}
	for name, open := range backends {
		t.Run(name, func(t *testing.T) {
			cfg, ctx := open(t), t.Context()
			support, err := NewSessionStore(ctx, cfg, ns, "support")
			if err != nil {
				t.Fatal(err)
			}
			chat, err := NewSessionStore(ctx, cfg, ns, "chat")
			if err != nil {
				t.Fatal(err)
			}
			turn := func(user string) storedTurn {
				return storedTurn{Input: []byte(`{}`), Output: []byte(`{}`), User: user, UserIssuer: "idp", At: time.Now()}
			}
			save := func(s SessionStore, id, owner string, turns ...storedTurn) {
				t.Helper()
				if err := s.save(ctx, id, &sessionRecord{Interface: "chat/v1", Owner: owner, Count: 1, Turns: turns}, 0, time.Hour); err != nil {
					t.Fatal(err)
				}
			}
			save(support, aliceID, userKey("idp", "alice"), turn("alice"))
			save(chat, groupID, "caller:front", turn("bob"), turn("alice")) // a group session alice spoke in
			save(support, bobID, userKey("idp", "bob"), turn("bob"))

			f := &EraseFile{Namespace: ns, User: "alice", Issuer: "idp", Export: true, Sessions: cfg}
			counts, export, err := Erase(ctx, f)
			if err != nil || counts.Sessions != 2 || len(export.Sessions) != 2 {
				t.Fatalf("export: %+v %+v %v", counts, export, err)
			}
			if rec, _ := support.load(ctx, aliceID); rec == nil {
				t.Fatal("export deleted a session")
			}
			// Another issuer's alice is another user.
			if counts, _, _ := Erase(ctx, &EraseFile{Namespace: ns, User: "alice", Issuer: "other", Sessions: cfg}); counts.Sessions != 0 {
				t.Fatalf("another issuer's alice: %+v", counts)
			}

			f.Export = false
			if counts, export, err = Erase(ctx, f); err != nil || counts.Sessions != 2 || export != nil {
				t.Fatalf("erase: %+v %v", counts, err)
			}
			for s, id := range map[SessionStore]string{support: aliceID, chat: groupID} {
				if rec, _ := s.load(ctx, id); rec != nil {
					t.Errorf("session %s kept", id)
				}
			}
			if rec, _ := support.load(ctx, bobID); rec == nil {
				t.Error("bob's session was erased")
			}
			if counts, _, _ = Erase(ctx, f); counts.Sessions != 0 {
				t.Errorf("second erase: %+v", counts)
			}
		})
	}
}

// TestEraseRunsAndMemory erases a user's finished runs and memory records on PostgreSQL; runs in
// progress are kept and counted, other users and knowledge are untouched.
func TestEraseRunsAndMemory(t *testing.T) {
	const ns = "erase-pg-test"
	cfg, ctx := testPostgres(t, ns), t.Context()
	runs, err := NewPostgresRunStore(ctx, cfg, ns, "pod-a")
	if err != nil {
		t.Fatal(err)
	}
	run := func(name, user string, phase crewkubev1alpha1.RunPhase) {
		t.Helper()
		r := testRun(name, "support")
		r.Labels[RunLabelPhase] = string(phase)
		r.Spec.User, r.Spec.UserIssuer = user, "idp"
		// The store's own Pod, which beats: a run of no Pod is Interrupted by the store's first sweep.
		r.Annotations = map[string]string{RunAnnotationPod: "pod-a"}
		if err := runs.Create(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	run("done", "alice", crewkubev1alpha1.RunSucceeded)
	run("busy", "alice", crewkubev1alpha1.RunRunning)
	run("bobs", "bob", crewkubev1alpha1.RunFailed)
	memory, err := NewMemoryStore(ctx, cfg, ns, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for i, p := range []string{userKey("idp", "alice"), userKey("idp", "alice"), userKey("idp", "bob"), "caller:alice"} {
		rec := MemoryRecord{ID: string(rune('a' + i)), Kind: "fact", Text: "Prefers tea", Created: now, Expires: now.Add(time.Hour), Agent: "support"}
		if err := memory.Save(ctx, "customer", p, rec, 100, 0); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := memory.PutKnowledge(ctx, "faq", KnowledgeRecord{Key: "hours", Text: "9 to 17", Editor: "alice",
		Updated: now, Digest: "d"}, 10); err != nil {
		t.Fatal(err)
	}

	f := &EraseFile{Namespace: ns, User: "alice", Issuer: "idp", Export: true, Runs: cfg, Memory: cfg}
	counts, export, err := Erase(ctx, f)
	if err != nil || counts != (EraseCounts{Runs: 2, RunsInProgress: 1, MemoryRecords: 2}) {
		t.Fatalf("export: %+v %v", counts, err)
	}
	if len(export.Runs) != 2 || export.Runs[0].Spec.User != "alice" || len(export.MemoryRecords) != 2 ||
		export.MemoryRecords[0].Text != "Prefers tea" {
		t.Fatalf("export: %+v", export)
	}

	f.Export = false
	if counts, _, err = Erase(ctx, f); err != nil || counts != (EraseCounts{Runs: 1, RunsInProgress: 1, MemoryRecords: 2}) {
		t.Fatalf("erase: %+v %v", counts, err)
	}
	if _, err := runs.Get(ctx, "busy"); err != nil {
		t.Errorf("the run in progress was erased: %v", err)
	}
	if _, err := runs.Get(ctx, "bobs"); err != nil {
		t.Errorf("bob's run was erased: %v", err)
	}
	if left, _ := memory.Search(ctx, "customer", userKey("idp", "bob"), "", nil, "", 10); len(left) != 1 {
		t.Errorf("bob's records: %d", len(left))
	}
	if left, _ := memory.Search(ctx, "customer", "caller:alice", "", nil, "", 10); len(left) != 1 {
		t.Errorf("a caller partition named alice was erased: %d", len(left))
	}
	if left, _ := memory.SearchKnowledge(ctx, "faq", "", nil, nil, 10); len(left) != 1 {
		t.Errorf("knowledge was touched: %d", len(left))
	}
}

func TestParseEraseFile(t *testing.T) {
	for raw, ok := range map[string]bool{`{"namespace":"a","user":"alice"}`: true, `{"namespace":"a"}`: false,
		`{"user":"alice"}`: false, `nope`: false} {
		if _, err := ParseEraseFile([]byte(raw)); (err == nil) != ok {
			t.Errorf("%s: %v", raw, err)
		}
	}
}
