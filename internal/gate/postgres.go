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
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresSchema is the schema that holds a namespace's state in PostgreSQL (0001 §14.3 D2). The
// database owner creates it and a role that may use only it; the gate creates its tables there.
func PostgresSchema(namespace string) string {
	return "crewkube_" + strings.ReplaceAll(namespace, "-", "_")
}

func isPostgres(url string) bool {
	return strings.HasPrefix(url, "postgres://") || strings.HasPrefix(url, "postgresql://")
}

// migrations are the gate's tables, in order; a gate applies the ones its schema does not have yet.
// Only ever append: a released migration never changes.
var migrations = []string{
	`CREATE TABLE sessions (
		agent text NOT NULL,
		id text NOT NULL,
		record jsonb NOT NULL,
		count integer NOT NULL,
		expires timestamptz NOT NULL,
		PRIMARY KEY (agent, id))`,
	`CREATE INDEX sessions_expires ON sessions (expires)`,
	`CREATE TABLE session_locks (
		agent text NOT NULL,
		id text NOT NULL,
		token text NOT NULL,
		until timestamptz NOT NULL,
		PRIMARY KEY (agent, id))`,
	`CREATE TABLE runs (
		name text PRIMARY KEY,
		agent text NOT NULL,
		phase text NOT NULL,
		doc jsonb NOT NULL,
		version bigint NOT NULL,
		created timestamptz NOT NULL)`,
	`CREATE INDEX runs_agent_phase ON runs (agent, phase)`,
	`CREATE INDEX runs_created ON runs (created)`,
	`CREATE TABLE run_pods (
		pod text PRIMARY KEY,
		seen timestamptz NOT NULL)`,
	`ALTER TABLE runs ADD COLUMN checkpoint jsonb`,
	// The 'simple' configuration does not stem, so search works the same in every language.
	`CREATE TABLE memory_records (
		id text PRIMARY KEY,
		memory text NOT NULL,
		partition_key text NOT NULL,
		kind text NOT NULL,
		text text NOT NULL,
		words tsvector GENERATED ALWAYS AS (to_tsvector('simple', text)) STORED,
		created timestamptz NOT NULL,
		expires timestamptz NOT NULL,
		agent text NOT NULL,
		revision text NOT NULL,
		run_id text NOT NULL,
		session_id text NOT NULL)`,
	`CREATE INDEX memory_records_partition ON memory_records (memory, partition_key, created)`,
	`CREATE INDEX memory_records_words ON memory_records USING gin (words)`,
	`CREATE INDEX memory_records_expires ON memory_records (expires)`,
	// Shared knowledge (0001 §6.10): one row per editor-chosen key; expires is NULL without a TTL.
	`CREATE TABLE knowledge_records (
		knowledge text NOT NULL,
		key text NOT NULL,
		text text NOT NULL,
		words tsvector GENERATED ALWAYS AS (to_tsvector('simple', text)) STORED,
		source text NOT NULL,
		editor text NOT NULL,
		updated timestamptz NOT NULL,
		expires timestamptz,
		digest text NOT NULL,
		previous text NOT NULL,
		PRIMARY KEY (knowledge, key))`,
	`CREATE INDEX knowledge_records_words ON knowledge_records USING gin (words)`,
	`CREATE INDEX knowledge_records_expires ON knowledge_records (expires)`,
	// Knowledge tags filter searches (0001 §14.4 P9).
	`ALTER TABLE knowledge_records ADD COLUMN tags text[] NOT NULL DEFAULT '{}'`,
}

// storeConnectTimeout bounds connecting to a PostgreSQL store, as go-redis does for Redis by default.
const storeConnectTimeout = 5 * time.Second

// openPostgres connects with the store's role to the namespace's schema and applies the migrations.
// The password file is read for every new connection, so a rotated Secret is used without a restart.
func openPostgres(ctx context.Context, cfg *StoreConfig, namespace string) (*pgxpool.Pool, error) {
	pc, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, err
	}
	schema := PostgresSchema(namespace)
	pc.ConnConfig.User = cfg.Username
	if pc.ConnConfig.ConnectTimeout == 0 { // else a store that is down holds every call for the OS's TCP timeout
		pc.ConnConfig.ConnectTimeout = storeConnectTimeout
	}
	pc.ConnConfig.RuntimeParams["search_path"] = schema
	pc.BeforeConnect = func(_ context.Context, c *pgx.ConnConfig) error {
		c.Password = readPassword(cfg.PasswordFile)
		return nil
	}
	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, err
	}
	if err := migrate(ctx, pool, schema); err != nil {
		pool.Close()
		return nil, fmt.Errorf("schema %s: %w", schema, err)
	}
	return pool, nil
}

// migrate applies the missing migrations in one transaction; an advisory lock lets replicas that start
// together apply them once.
func migrate(ctx context.Context, pool *pgxpool.Pool, schema string) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, schema+".migrations"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `CREATE TABLE IF NOT EXISTS crewkube_migrations (version integer PRIMARY KEY)`); err != nil {
			return err
		}
		var applied int
		if err := tx.QueryRow(ctx, `SELECT coalesce(max(version), 0) FROM crewkube_migrations`).Scan(&applied); err != nil {
			return err
		}
		for v := applied; v < len(migrations); v++ {
			if _, err := tx.Exec(ctx, migrations[v]); err != nil {
				return fmt.Errorf("migration %d: %w", v+1, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO crewkube_migrations (version) VALUES ($1)`, v+1); err != nil {
				return err
			}
		}
		return nil
	})
}

// postgresSessions keeps the agent's sessions in the namespace's schema, one row per session; the
// turn lock is a row of its own, so a new session can be locked before it is first saved.
type postgresSessions struct {
	db    *pgxpool.Pool
	agent string
}

func newPostgresSessions(ctx context.Context, cfg *StoreConfig, namespace, agent string) (*postgresSessions, error) {
	db, err := openPostgres(ctx, cfg, namespace)
	if err != nil {
		return nil, err
	}
	s := &postgresSessions{db: db, agent: agent}
	go s.expire(ctx)
	return s, nil
}

func (s *postgresSessions) load(ctx context.Context, id string) (*sessionRecord, error) {
	var raw []byte
	err := s.db.QueryRow(ctx, `SELECT record FROM sessions WHERE agent = $1 AND id = $2 AND expires > now()`,
		s.agent, id).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec sessionRecord
	return &rec, json.Unmarshal(raw, &rec)
}

func (s *postgresSessions) lock(ctx context.Context, id, token string, lease time.Duration) (bool, error) {
	tag, err := s.db.Exec(ctx, `INSERT INTO session_locks (agent, id, token, until) VALUES ($1, $2, $3, now() + make_interval(secs => $4))
		ON CONFLICT (agent, id) DO UPDATE SET token = excluded.token, until = excluded.until
		WHERE session_locks.until <= now()`, s.agent, id, token, lease.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s *postgresSessions) unlock(ctx context.Context, id, token string) {
	_, _ = s.db.Exec(ctx, `DELETE FROM session_locks WHERE agent = $1 AND id = $2 AND token = $3`, s.agent, id, token)
}

func (s *postgresSessions) save(ctx context.Context, id string, rec *sessionRecord, count int, ttl time.Duration) error {
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		stored := 0
		err := tx.QueryRow(ctx, `SELECT count FROM sessions WHERE agent = $1 AND id = $2 AND expires > now() FOR UPDATE`,
			s.agent, id).Scan(&stored)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if stored != count {
			return errTurnCount
		}
		// A new session's row may exist expired, or be inserted by a concurrent first turn: the insert
		// then conflicts and updates only an expired row, else it changes nothing and the turn is stale.
		tag, err := tx.Exec(ctx, `INSERT INTO sessions (agent, id, record, count, expires) VALUES ($1, $2, $3, $4, now() + make_interval(secs => $5))
			ON CONFLICT (agent, id) DO UPDATE SET record = excluded.record, count = excluded.count, expires = excluded.expires
			WHERE sessions.count = $6 OR sessions.expires <= now()`, s.agent, id, data, rec.Count, ttl.Seconds(), count)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errTurnCount
		}
		return nil
	})
}

func (s *postgresSessions) delete(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE agent = $1 AND id = $2`, s.agent, id)
	return err
}

// expireEvery is how often a gate deletes the expired sessions and locks of its agent; reads already
// ignore them.
const expireEvery = 10 * time.Minute

func (s *postgresSessions) expire(ctx context.Context) {
	t := time.NewTicker(expireEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.db.Close()
			return
		case <-t.C:
		}
		for _, q := range []string{`DELETE FROM sessions WHERE agent = $1 AND expires <= now()`,
			`DELETE FROM session_locks WHERE agent = $1 AND until <= now()`} {
			if _, err := s.db.Exec(ctx, q, s.agent); err != nil {
				slog.Warn("expired sessions not deleted", "error", err)
			}
		}
	}
}
