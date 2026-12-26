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
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/go-jose/go-jose/v4/jwt"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// resume posts :resume for the run and answers the status and problem code.
func resume(t *testing.T, e *env, bearer, id string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/runs/"+id+":resume", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	var p protocol.Problem
	_ = json.Unmarshal(b, &p)
	return resp.StatusCode, p.Code
}

// TestResumeFromCheckpoint: the runner's checkpoint of an async run is kept in the PostgreSQL run store;
// an Interrupted run resumes from it on any replica, with its timeline kept; other runs do not resume.
func TestResumeFromCheckpoint(t *testing.T) {
	store, err := NewPostgresRunStore(t.Context(), testPostgres(t, "resume-test"), "resume-test", "pod-a")
	if err != nil {
		t.Fatal(err)
	}
	e := newEnv(t, options{runs: store, pod: "pod-a", checkpoints: true},
		fakemodel.Reply{Text: "first"}, fakemodel.Reply{Text: "sync"}, fakemodel.Reply{Text: "resumed"})
	if err := e.gate.checkDescriptor(t.Context()); err != nil {
		t.Fatal(err)
	}
	tok := token(t, e.key, nil)
	_, id, _ := asyncCall(t, e, tok, nil)
	work(t, e.gate)
	waitPhase(t, e, tok, id, crewkubev1alpha1.RunSucceeded)
	if cp, _ := store.(CheckpointStore).Checkpoint(t.Context(), id); !strings.Contains(string(cp), "input") {
		t.Fatalf("checkpoint: %s", cp)
	}
	if status, code := resume(t, e, tok, id); status != http.StatusConflict || code != protocol.ResumeUnsupported {
		t.Errorf("a succeeded run resumed: %d %s", status, code)
	}

	// A sync call's runner gets 409 for its checkpoint and still answers.
	if resp, body := call(t, e.public.URL+"/v1/interfaces/ask/v1", tok, `{"prompt":"hi"}`); resp.StatusCode != http.StatusOK {
		t.Errorf("sync call with a refused checkpoint: %d %s", resp.StatusCode, body)
	}

	before, _ := store.Get(t.Context(), id)
	if err := store.(*postgresRuns).interrupt(t.Context(), id, "the Pod pod-a that ran it is gone"); err != nil {
		t.Fatal(err)
	}
	other := token(t, e.key, func(c *jwt.Claims) { c.Subject = "system:serviceaccount:shop:other" })
	if status, _ := resume(t, e, other, id); status != http.StatusNotFound {
		t.Errorf("another caller resumed the run: %d", status)
	}
	if status, code := resume(t, e, tok, id); status != http.StatusAccepted {
		t.Fatalf("resume: %d %s", status, code)
	}
	v := waitPhase(t, e, tok, id, crewkubev1alpha1.RunSucceeded)
	if !strings.Contains(string(v.Output), "resumed") || len(v.Timeline) <= len(before.Status.Timeline) ||
		v.Error != nil {
		t.Errorf("resumed run: %+v", v)
	}
	for i, entry := range before.Status.Timeline {
		if v.Timeline[i].Phase != entry.Phase {
			t.Errorf("timeline entry %d changed: %+v", i, v.Timeline[i])
		}
	}
}

// TestResumeNeedsCheckpoints: without a PostgreSQL run store, or a runner without the capability, an
// Interrupted run does not resume.
func TestResumeNeedsCheckpoints(t *testing.T) {
	store := newMemStore()
	e := newEnv(t, options{runs: store, pod: "pod-a"}, fakemodel.Reply{Text: "done"})
	tok := token(t, e.key, nil)
	_, id, _ := asyncCall(t, e, tok, nil)
	_ = store.SetPhase(t.Context(), id, "", crewkubev1alpha1.RunInterrupted, nil)
	if status, code := resume(t, e, tok, id); status != http.StatusConflict || code != protocol.ResumeUnsupported {
		t.Errorf("resume without checkpoints: %d %s", status, code)
	}
}
