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
	"net/http"
	"strings"
	"testing"
	"time"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// TestJobMode: the accepting gate, without a runner, refuses synchronous calls, is ready, and never runs
// a run; the Job's gate runs exactly the run it was started for, then returns.
func TestJobMode(t *testing.T) {
	store := newMemStore()
	acceptor := newEnv(t, options{runs: store, pod: "acceptor", acceptOnly: true, runnerURL: "http://127.0.0.1:1"})
	tok := token(t, acceptor.key, nil)

	resp, body := call(t, acceptor.public.URL+"/v1/interfaces/ask/v1", tok, `{"prompt":"x"}`)
	if resp.StatusCode != http.StatusMethodNotAllowed || !strings.Contains(body, protocol.SyncNotSupported) {
		t.Errorf("sync call: %d %s", resp.StatusCode, body)
	}
	ready, err := http.Get(acceptor.public.URL + "/health/ready")
	if err != nil {
		t.Fatal(err)
	}
	_ = ready.Body.Close()
	if ready.StatusCode != http.StatusOK {
		t.Errorf("ready without a runner: %d", ready.StatusCode)
	}

	status, id, _ := asyncCall(t, acceptor, tok, nil)
	if status != http.StatusAccepted {
		t.Fatalf("async call: %d", status)
	}
	work(t, acceptor.gate) // returns at once: the acceptor runs nothing
	_, other, _ := asyncCall(t, acceptor, tok, map[string]string{"Idempotency-Key": "other"})

	job := newEnv(t, options{runs: store, pod: "job-1"}, fakemodel.Reply{Text: "done"})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	job.gate.RunOne(ctx, id)
	if r, _ := store.Get(ctx, id); phaseOf(r) != crewkubev1alpha1.RunSucceeded || r.Annotations[RunAnnotationPod] != "job-1" {
		t.Fatalf("the Job's run: %s %v", phaseOf(r), r.Annotations)
	}
	if r, _ := store.Get(ctx, other); phaseOf(r) != crewkubev1alpha1.RunAccepted {
		t.Errorf("another run was taken: %s", phaseOf(r))
	}

	// A run that is no longer queued, or unknown, ends the Job's gate at once.
	start := time.Now()
	job.gate.RunOne(ctx, id)
	job.gate.RunOne(ctx, "missing")
	if time.Since(start) > time.Second {
		t.Errorf("RunOne waited %s for a run it cannot take", time.Since(start))
	}
}
