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
	"encoding/json"
	"errors"
	"io"
	"net/http"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// RunAnnotationResume marks a run that a caller resumed: the replica that claims it continues from the
// runner's last checkpoint (0002 §3.6).
const RunAnnotationResume = "crewkube.com/resume"

// maxCheckpoint bounds one checkpoint.
const maxCheckpoint = 1 << 20

// saveCheckpoint serves PUT /internal/checkpoints/{runId} for the runner of a live async run.
func (g *Gate) saveCheckpoint(w http.ResponseWriter, r *http.Request) {
	current := g.liveRun(w, r)
	if current == nil {
		return
	}
	if current.id != r.PathValue("runId") {
		protocol.WriteProblem(w, http.StatusForbidden, protocol.Forbidden, "the execution token is for another run")
		return
	}
	store, ok := g.cfg.Runs.(CheckpointStore)
	if current.stored == nil || !ok {
		protocol.WriteProblem(w, http.StatusConflict, protocol.CheckpointsUnavailable,
			"only async runs in a PostgreSQL run store keep checkpoints")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxCheckpoint))
	if err != nil {
		protocol.WriteProblem(w, http.StatusRequestEntityTooLarge, protocol.PayloadTooLarge, "a checkpoint is at most 1 MiB")
		return
	}
	if !json.Valid(body) {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "a checkpoint is a JSON value")
		return
	}
	if err := store.SaveCheckpoint(r.Context(), current.id, body); err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// resumeRun serves POST /v1/runs/{id}:resume: an Interrupted run with a checkpoint goes back into the
// queue, marked to resume; any replica claims it.
func (g *Gate) resumeRun(w http.ResponseWriter, r *http.Request, id string) {
	run := g.ownRun(w, r, id)
	if run == nil {
		return
	}
	ctx := r.Context()
	unsupported := func(detail string) {
		protocol.WriteProblem(w, http.StatusConflict, protocol.ResumeUnsupported, detail)
	}
	store, ok := g.cfg.Runs.(CheckpointStore)
	switch {
	case phaseOf(run) != crewkubev1alpha1.RunInterrupted:
		unsupported("only an Interrupted run resumes; this one is " + string(phaseOf(run)))
		return
	case !ok:
		unsupported("runs keep checkpoints only in a PostgreSQL run store")
		return
	case !g.runnerResumes.Load():
		unsupported("the agent's runner does not declare checkpoints")
		return
	}
	checkpoint, err := store.Checkpoint(ctx, id)
	if err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
		return
	}
	if checkpoint == nil {
		unsupported("the runner saved no checkpoint of this run")
		return
	}
	err = g.cfg.Runs.SetPhase(ctx, id, run.ResourceVersion, crewkubev1alpha1.RunAccepted,
		map[string]string{RunAnnotationResume: "true"})
	if errors.Is(err, errRunConflict) {
		protocol.WriteProblem(w, http.StatusConflict, protocol.ResumeUnsupported, "the run changed meanwhile")
		return
	}
	if err == nil {
		err = g.cfg.Runs.PatchStatus(ctx, id, map[string]any{fieldPhase: crewkubev1alpha1.RunAccepted,
			fieldError: nil, fieldCompletion: nil})
	}
	if err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, errCodeRunStore)
		return
	}
	g.wake()
	protocol.WriteJSON(w, http.StatusAccepted, runRef{RunID: id, Status: crewkubev1alpha1.RunAccepted})
}

// resumeFrom prepares a claimed run that resumes: its stored timeline continues, its tool calls are
// numbered after the recorded ones, and the runner gets the last checkpoint.
func (g *Gate) resumeFrom(ctx context.Context, current *run, stored *crewkubev1alpha1.AgentRun) error {
	if stored.Annotations[RunAnnotationResume] != "true" {
		return nil
	}
	store, ok := g.cfg.Runs.(CheckpointStore)
	if !ok {
		return errors.New("the run store keeps no checkpoints")
	}
	checkpoint, err := store.Checkpoint(ctx, stored.Name)
	if err != nil || checkpoint == nil {
		return errors.New("the run's checkpoint is gone")
	}
	current.checkpoint = checkpoint
	current.stored.timeline = stored.Status.Timeline
	var tools int64
	for _, e := range stored.Status.Timeline {
		if e.Tool != "" {
			tools++
		}
	}
	current.toolCalls.Store(tools)
	return nil
}
