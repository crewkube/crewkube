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
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// Run store timings in PostgreSQL: a gate marks its Pod alive every podBeat; a Running run whose Pod was
// last seen podGone ago is Interrupted, as the operator does for AgentRun objects; runs are deleted
// runRetention after they were accepted (0001 §6.2).
var (
	podBeat      = 30 * time.Second
	podGone      = 2 * time.Minute
	runRetention = 7 * 24 * time.Hour
	watchPoll    = 500 * time.Millisecond
)

// postgresRuns keeps the namespace's async runs in its PostgreSQL schema: each run is its AgentRun
// document, changed by the same merge patches the API server applies, with a version that every write
// raises; a write that names a version applies only to it, which is how a replica claims a run.
type postgresRuns struct {
	db  *pgxpool.Pool
	pod string
}

// NewPostgresRunStore connects to the namespace's schema and starts the Pod beat, the sweep of runs whose
// Pod is gone, and retention.
func NewPostgresRunStore(ctx context.Context, cfg *StoreConfig, namespace, pod string) (RunStore, error) {
	db, err := openPostgres(ctx, cfg, namespace)
	if err != nil {
		return nil, err
	}
	s := &postgresRuns{db: db, pod: pod}
	go s.maintain(ctx)
	return s, nil
}

func (s *postgresRuns) Create(ctx context.Context, run *crewkubev1alpha1.AgentRun) error {
	c := run.DeepCopy()
	c.Status = crewkubev1alpha1.AgentRunStatus{}
	c.CreationTimestamp = metav1.Time{}
	doc, err := json.Marshal(c)
	if err != nil {
		return err
	}
	tag, err := s.db.Exec(ctx, `INSERT INTO runs (name, agent, phase, doc, version, created)
		VALUES ($1, $2, $3, $4, 1, now()) ON CONFLICT (name) DO NOTHING`,
		c.Name, c.Labels[crewkubev1alpha1.RunLabelAgent], c.Labels[RunLabelPhase], doc)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errRunConflict
	}
	return nil
}

func (s *postgresRuns) Get(ctx context.Context, name string) (*crewkubev1alpha1.AgentRun, error) {
	var doc []byte
	var version int64
	var created time.Time
	err := s.db.QueryRow(ctx, `SELECT doc, version, created FROM runs WHERE name = $1`, name).Scan(&doc, &version, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errRunNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodeRun(doc, version, created)
}

func decodeRun(doc []byte, version int64, created time.Time) (*crewkubev1alpha1.AgentRun, error) {
	var r crewkubev1alpha1.AgentRun
	if err := json.Unmarshal(doc, &r); err != nil {
		return nil, err
	}
	r.ResourceVersion, r.CreationTimestamp = strconv.FormatInt(version, 10), metav1.NewTime(created)
	return &r, nil
}

// List matches the selector against the runs' labels; the agent and phase columns narrow the scan.
// shortcut: reads every run's labels of the namespace for a selector without agent=; index the labels when
// namespaces hold many runs.
func (s *postgresRuns) List(ctx context.Context, selector string) ([]RunMeta, error) {
	sel, err := labels.Parse(selector)
	if err != nil {
		return nil, err
	}
	agent, _ := sel.RequiresExactMatch(crewkubev1alpha1.RunLabelAgent)
	rows, err := s.db.Query(ctx, `SELECT name, version, created, doc->'metadata'->'labels' FROM runs
		WHERE $1 = '' OR agent = $1`, agent)
	if err != nil {
		return nil, err
	}
	var out []RunMeta
	for rows.Next() {
		var m RunMeta
		var version int64
		var created time.Time
		if err := rows.Scan(&m.Name, &version, &created, &m.Labels); err != nil {
			return nil, err
		}
		if sel.Matches(labels.Set(m.Labels)) {
			m.ResourceVersion, m.Created = strconv.FormatInt(version, 10), created.UnixNano()
			out = append(out, m)
		}
	}
	return out, rows.Err()
}

func (s *postgresRuns) SetPhase(ctx context.Context, name, resourceVersion string, phase crewkubev1alpha1.RunPhase,
	annotations map[string]string) error {
	meta := map[string]any{keyLabels: map[string]any{RunLabelPhase: string(phase)}}
	if len(annotations) > 0 {
		a := map[string]any{}
		for k, v := range annotations {
			a[k] = v
		}
		meta["annotations"] = a
	}
	return s.patch(ctx, name, resourceVersion, map[string]any{keyMetadata: meta})
}

func (s *postgresRuns) PatchStatus(ctx context.Context, name string, status map[string]any) error {
	return s.patch(ctx, name, "", map[string]any{"status": status})
}

func (s *postgresRuns) RequestCancel(ctx context.Context, name string) error {
	return s.patch(ctx, name, "", map[string]any{keySpec: map[string]any{"cancelRequested": true}})
}

// patch applies a JSON merge patch (RFC 7386) to the run, only at resourceVersion when one is given.
func (s *postgresRuns) patch(ctx context.Context, name, resourceVersion string, patch map[string]any) error {
	// The patch goes through JSON, as it would to the API server: typed values become plain JSON values.
	raw, err := json.Marshal(patch)
	if err != nil {
		return err
	}
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var doc map[string]any
		var version int64
		err := tx.QueryRow(ctx, `SELECT doc, version FROM runs WHERE name = $1 FOR UPDATE`, name).Scan(&doc, &version)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return errRunNotFound
		case err != nil:
			return err
		case resourceVersion != "" && resourceVersion != strconv.FormatInt(version, 10):
			return errRunConflict
		}
		doc = applyMergePatch(doc, p)
		meta, _ := doc[keyMetadata].(map[string]any)
		lbl, _ := meta[keyLabels].(map[string]any)
		phase, _ := lbl[RunLabelPhase].(string)
		_, err = tx.Exec(ctx, `UPDATE runs SET doc = $2, phase = $3, version = version + 1 WHERE name = $1`, name, doc, phase)
		return err
	})
}

// applyMergePatch applies patch to doc as RFC 7386 does: objects merge, null deletes, anything else replaces.
func applyMergePatch(doc, patch map[string]any) map[string]any {
	if doc == nil {
		doc = map[string]any{}
	}
	for k, v := range patch {
		switch v := v.(type) {
		case nil:
			delete(doc, k)
		case map[string]any:
			cur, _ := doc[k].(map[string]any)
			doc[k] = applyMergePatch(cur, v)
		default:
			doc[k] = v
		}
	}
	return doc
}

// SaveCheckpoint keeps the runner's latest checkpoint of the run (0002 §3.6); it is not part of the run's
// document, so reading a run never carries it.
func (s *postgresRuns) SaveCheckpoint(ctx context.Context, name string, checkpoint json.RawMessage) error {
	tag, err := s.db.Exec(ctx, `UPDATE runs SET checkpoint = $2 WHERE name = $1`, name, checkpoint)
	if err == nil && tag.RowsAffected() == 0 {
		return errRunNotFound
	}
	return err
}

// Checkpoint is the run's latest checkpoint, or nil.
func (s *postgresRuns) Checkpoint(ctx context.Context, name string) (json.RawMessage, error) {
	var c []byte
	err := s.db.QueryRow(ctx, `SELECT checkpoint FROM runs WHERE name = $1`, name).Scan(&c)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errRunNotFound
	}
	return c, err
}

// Watch reads the run every watchPoll and calls changed with each new version.
// shortcut: polls (one query per watch every 500 ms) rather than LISTEN/NOTIFY, which would hold a
// connection per watch; switch when many run event streams are open at once.
func (s *postgresRuns) Watch(ctx context.Context, name, resourceVersion string,
	changed func(*crewkubev1alpha1.AgentRun) bool) (bool, error) {
	t := time.NewTicker(watchPoll)
	defer t.Stop()
	for {
		r, err := s.Get(ctx, name)
		switch {
		case errors.Is(err, errRunNotFound):
			return true, nil
		case err != nil:
			return false, err
		case r.ResourceVersion != resourceVersion:
			resourceVersion = r.ResourceVersion
			if changed(r) {
				return true, nil
			}
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-t.C:
		}
	}
}

// maintain beats for this Pod, interrupts the runs of Pods that stopped beating, and deletes old runs.
func (s *postgresRuns) maintain(ctx context.Context) {
	t := time.NewTicker(podBeat)
	defer t.Stop()
	for {
		if err := s.sweep(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("run store maintenance failed", "error", err)
		}
		select {
		case <-ctx.Done():
			s.db.Close()
			return
		case <-t.C:
		}
	}
}

func (s *postgresRuns) sweep(ctx context.Context) error {
	if _, err := s.db.Exec(ctx, `INSERT INTO run_pods (pod, seen) VALUES ($1, now())
		ON CONFLICT (pod) DO UPDATE SET seen = now()`, s.pod); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM runs WHERE created < now() - make_interval(secs => $1)`,
		runRetention.Seconds()); err != nil {
		return err
	}
	if _, err := s.db.Exec(ctx, `DELETE FROM run_pods WHERE seen < now() - make_interval(secs => $1)`,
		runRetention.Seconds()); err != nil {
		return err
	}
	rows, err := s.db.Query(ctx, `SELECT r.name, r.doc->'metadata'->'annotations'->>$1 FROM runs r
		LEFT JOIN run_pods p ON p.pod = r.doc->'metadata'->'annotations'->>$1
		WHERE r.phase = 'Running' AND (p.seen IS NULL OR p.seen < now() - make_interval(secs => $2))`,
		RunAnnotationPod, podGone.Seconds())
	if err != nil {
		return err
	}
	type gone struct{ name, pod string }
	var stale []gone
	for rows.Next() {
		var g gone
		var pod *string
		if err := rows.Scan(&g.name, &pod); err != nil {
			return err
		}
		if pod != nil {
			g.pod = *pod
		}
		stale = append(stale, g)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, g := range stale {
		if err := s.interrupt(ctx, g.name, "the Pod "+g.pod+" that ran it is gone"); err != nil {
			return err
		}
	}
	return nil
}

// interrupt ends a run Interrupted, keeping its timeline, unless it finished meanwhile.
func (s *postgresRuns) interrupt(ctx context.Context, name, detail string) error {
	r, err := s.Get(ctx, name)
	if errors.Is(err, errRunNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	phase := crewkubev1alpha1.RunInterrupted
	now := metav1.Now()
	timeline := append(r.Status.Timeline, crewkubev1alpha1.TimelineEntry{Time: now, Phase: phase})
	err = s.patch(ctx, name, r.ResourceVersion, map[string]any{
		keyMetadata: map[string]any{keyLabels: map[string]any{RunLabelPhase: string(phase)}},
		"status": map[string]any{fieldPhase: phase, fieldCompletion: now, fieldTimeline: timeline,
			fieldError: crewkubev1alpha1.RunError{Code: string(phase), Detail: detail}}})
	if errors.Is(err, errRunConflict) || errors.Is(err, errRunNotFound) {
		return nil // changed meanwhile: the next sweep looks again
	}
	return err
}
