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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// EraseFile is the configuration of the gate's -erase mode, which kubectl crewkube user writes: one
// user's data in one namespace's stores (0001 §14.3 D8). A store is nil when no StateStore serves it.
type EraseFile struct {
	Namespace string       `json:"namespace"`
	User      string       `json:"user"`
	Issuer    string       `json:"issuer,omitempty"`
	Export    bool         `json:"export,omitempty"`
	Sessions  *StoreConfig `json:"sessions,omitempty"`
	Runs      *StoreConfig `json:"runs,omitempty"`
	Memory    *StoreConfig `json:"memory,omitempty"`
}

// ParseEraseFile reads and checks the -erase configuration.
func ParseEraseFile(raw []byte) (*EraseFile, error) {
	var f EraseFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, err
	}
	if f.Namespace == "" || f.User == "" {
		return nil, errors.New("namespace and user are required")
	}
	return &f, nil
}

// EraseCounts is what an erase or export found: counts only, never contents, so it can be the Job's
// termination message. Runs still in progress are kept and counted apart; erase again when they ended.
type EraseCounts struct {
	Sessions       int `json:"sessions"`
	Runs           int `json:"runs"`
	RunsInProgress int `json:"runsInProgress,omitempty"`
	MemoryRecords  int `json:"memoryRecords"`
}

// Export is one user's data in a namespace's stores, as the store keeps it.
type Export struct {
	User          string                      `json:"user"`
	Issuer        string                      `json:"issuer,omitempty"`
	Sessions      []ExportedSession           `json:"sessions"`
	Runs          []crewkubev1alpha1.AgentRun `json:"runs"`
	MemoryRecords []ExportedMemoryRecord      `json:"memoryRecords"`
}

// ExportedSession is one session the user owns or spoke in.
type ExportedSession struct {
	Agent string          `json:"agent"`
	ID    string          `json:"id"`
	Turns []storedTurn    `json:"turns"`
	State json.RawMessage `json:"state,omitempty"`
}

// ExportedMemoryRecord is one record of the user's partition of a memory.
type ExportedMemoryRecord struct {
	Memory    string    `json:"memory"`
	Kind      string    `json:"kind"`
	Text      string    `json:"text"`
	Created   time.Time `json:"created"`
	Expires   time.Time `json:"expires"`
	Agent     string    `json:"agent"`
	RunID     string    `json:"runId,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
}

// userKey is how sessions and memory name a user: issuer and username (0001 §6.8, §6.9).
func userKey(issuer, user string) string { return "user:" + issuer + "\n" + user }

// sessionUsers are the users a session holds data of: its owner, and in a group session each user who spoke.
func sessionUsers(rec *sessionRecord) []string {
	var users []string
	if strings.HasPrefix(rec.Owner, "user:") {
		users = append(users, rec.Owner)
	}
	for _, t := range rec.Turns {
		if k := userKey(t.UserIssuer, t.User); t.User != "" && !slices.Contains(users, k) {
			users = append(users, k)
		}
	}
	return users
}

// userIndex is the Redis set that lists the sessions holding a user's data, since the store's ACL grants
// no SCAN; it holds a digest, not the user's name.
func userIndex(namespace, user string) string {
	sum := sha256.Sum256([]byte(user))
	return "crewkube:" + namespace + ":users:" + hex.EncodeToString(sum[:])
}

// Erase deletes the user's sessions, finished runs, and memory records from the stores, or with Export
// reads them and changes nothing. Knowledge is not personal and is never touched.
func Erase(ctx context.Context, f *EraseFile) (EraseCounts, *Export, error) {
	var counts EraseCounts
	var export *Export
	if f.Export {
		export = &Export{User: f.User, Issuer: f.Issuer, Sessions: []ExportedSession{},
			Runs: []crewkubev1alpha1.AgentRun{}, MemoryRecords: []ExportedMemoryRecord{}}
	}
	user := userKey(f.Issuer, f.User)
	if f.Sessions != nil {
		sessions, err := eraseSessions(ctx, f, user, export)
		if err != nil {
			return counts, nil, errors.Join(errors.New("sessions"), err)
		}
		counts.Sessions = sessions
	}
	if f.Runs != nil {
		if err := erasePostgres(ctx, f.Runs, f.Namespace, func(tx pgx.Tx) error {
			return eraseRuns(ctx, tx, f, export, &counts)
		}); err != nil {
			return counts, nil, errors.Join(errors.New("runs"), err)
		}
	}
	if f.Memory != nil && !isPostgres(f.Memory.URL) {
		if err := eraseRedisMemory(ctx, f, user, export, &counts); err != nil {
			return counts, nil, errors.Join(errors.New("memory"), err)
		}
	} else if f.Memory != nil {
		if err := erasePostgres(ctx, f.Memory, f.Namespace, func(tx pgx.Tx) error {
			return eraseMemory(ctx, tx, user, export, &counts)
		}); err != nil {
			return counts, nil, errors.Join(errors.New("memory"), err)
		}
	}
	return counts, export, nil
}

// erasePostgres runs do in one transaction in the namespace's schema.
func erasePostgres(ctx context.Context, cfg *StoreConfig, namespace string, do func(pgx.Tx) error) error {
	db, err := openPostgres(ctx, cfg, namespace)
	if err != nil {
		return err
	}
	defer db.Close()
	return pgx.BeginFunc(ctx, db, do)
}

func eraseSessions(ctx context.Context, f *EraseFile, user string, export *Export) (int, error) {
	if !isPostgres(f.Sessions.URL) {
		return eraseRedisSessions(ctx, f, user, export)
	}
	n := 0
	err := erasePostgres(ctx, f.Sessions, f.Namespace, func(tx pgx.Tx) error {
		// The owner, or in a group session any turn's user (0001 §6.8).
		const match = `(record->>'owner' = $1 OR EXISTS (SELECT 1 FROM jsonb_array_elements(record->'turns') t
			WHERE t->>'user' = $2 AND coalesce(t->>'userIssuer', '') = $3))`
		q := `DELETE FROM sessions WHERE ` + match + ` RETURNING agent, id, record`
		if export != nil {
			q = `SELECT agent, id, record FROM sessions WHERE expires > now() AND ` + match + ` ORDER BY agent, id`
		}
		rows, err := tx.Query(ctx, q, user, f.User, f.Issuer)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var agent, id string
			var raw []byte
			if err := rows.Scan(&agent, &id, &raw); err != nil {
				return err
			}
			n++
			if export != nil {
				var rec sessionRecord
				if err := json.Unmarshal(raw, &rec); err != nil {
					return err
				}
				export.Sessions = append(export.Sessions, ExportedSession{Agent: agent, ID: id, Turns: rec.Turns, State: rec.State})
			}
		}
		return rows.Err()
	})
	return n, err
}

func eraseRedisSessions(ctx context.Context, f *EraseFile, user string, export *Export) (int, error) {
	opts, err := redis.ParseURL(f.Sessions.URL)
	if err != nil {
		return 0, err
	}
	opts.DisableIdentity = true
	opts.Username, opts.Password = f.Sessions.Username, readPassword(f.Sessions.PasswordFile)
	c := redis.NewClient(opts)
	defer func() { _ = c.Close() }()
	index := userIndex(f.Namespace, user)
	members, err := c.SMembers(ctx, index).Result()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, m := range members {
		key := "crewkube:" + f.Namespace + ":session:" + m
		raw, err := c.Get(ctx, key).Bytes()
		if errors.Is(err, redis.Nil) {
			continue // expired
		}
		if err != nil {
			return n, err
		}
		var rec sessionRecord
		if err := json.Unmarshal(raw, &rec); err != nil {
			return n, err
		}
		if !slices.Contains(sessionUsers(&rec), user) {
			continue
		}
		n++
		if export != nil {
			agent, id, _ := strings.Cut(m, ":")
			export.Sessions = append(export.Sessions, ExportedSession{Agent: agent, ID: id, Turns: rec.Turns, State: rec.State})
			continue
		}
		if err := c.Del(ctx, key).Err(); err != nil {
			return n, err
		}
	}
	if export == nil {
		return n, c.Del(ctx, index).Err()
	}
	return n, nil
}

// finishedPhases are the run phases that never change again; a run in another phase is still worked on.
const finishedPhases = `('Succeeded', 'Failed', 'Cancelled', 'Interrupted')`

func eraseRuns(ctx context.Context, tx pgx.Tx, f *EraseFile, export *Export, counts *EraseCounts) error {
	const match = `doc->'spec'->>'user' = $1 AND coalesce(doc->'spec'->>'userIssuer', '') = $2`
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM runs WHERE `+match+` AND phase NOT IN `+finishedPhases,
		f.User, f.Issuer).Scan(&counts.RunsInProgress); err != nil {
		return err
	}
	if export == nil {
		tag, err := tx.Exec(ctx, `DELETE FROM runs WHERE `+match+` AND phase IN `+finishedPhases, f.User, f.Issuer)
		counts.Runs = int(tag.RowsAffected())
		return err
	}
	rows, err := tx.Query(ctx, `SELECT doc FROM runs WHERE `+match+` ORDER BY created`, f.User, f.Issuer)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var run crewkubev1alpha1.AgentRun
		if err := json.Unmarshal(raw, &run); err != nil {
			return err
		}
		export.Runs = append(export.Runs, run)
	}
	counts.Runs = len(export.Runs)
	return rows.Err()
}

func eraseRedisMemory(ctx context.Context, f *EraseFile, user string, export *Export, counts *EraseCounts) error {
	s, err := newRedisMemory(f.Memory, f.Namespace)
	if err != nil {
		return err
	}
	defer func() { _ = s.c.Close() }()
	if export == nil {
		counts.MemoryRecords, err = s.eraseUser(ctx, user)
		return err
	}
	recs, err := s.exportUser(ctx, user)
	export.MemoryRecords = append(export.MemoryRecords, recs...)
	counts.MemoryRecords = len(export.MemoryRecords)
	return err
}

func eraseMemory(ctx context.Context, tx pgx.Tx, user string, export *Export, counts *EraseCounts) error {
	if export == nil {
		tag, err := tx.Exec(ctx, `DELETE FROM memory_records WHERE partition_key = $1`, user)
		counts.MemoryRecords = int(tag.RowsAffected())
		return err
	}
	rows, err := tx.Query(ctx, `SELECT memory, kind, text, created, expires, agent, run_id, session_id
		FROM memory_records WHERE partition_key = $1 AND expires > now() ORDER BY memory, created`, user)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r ExportedMemoryRecord
		if err := rows.Scan(&r.Memory, &r.Kind, &r.Text, &r.Created, &r.Expires, &r.Agent, &r.RunID, &r.SessionID); err != nil {
			return err
		}
		export.MemoryRecords = append(export.MemoryRecords, r)
	}
	counts.MemoryRecords = len(export.MemoryRecords)
	return rows.Err()
}
