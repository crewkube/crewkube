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
	"log/slog"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// postgresMemory keeps the namespace's memory records in its schema, one row per record (0001 §6.9).
type postgresMemory struct {
	db *pgxpool.Pool
}

// NewMemoryStore opens the namespace's PostgreSQL StateStore serving memory and deletes expired
// records every 10 minutes; searches already skip them.
func NewMemoryStore(ctx context.Context, cfg *StoreConfig, namespace string) (MemoryStore, error) {
	db, err := openPostgres(ctx, cfg, namespace)
	if err != nil {
		return nil, err
	}
	s := &postgresMemory{db: db}
	go s.expire(ctx)
	return s, nil
}

func (s *postgresMemory) Save(ctx context.Context, memory, partition string, rec MemoryRecord, keep int) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO memory_records (id, memory, partition_key, kind, text, created, expires,
			agent, revision, run_id, session_id) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)`,
			rec.ID, memory, partition, rec.Kind, rec.Text, rec.Created, rec.Expires, rec.Agent, rec.Revision, rec.RunID, rec.SessionID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM memory_records WHERE id IN (SELECT id FROM memory_records
			WHERE memory = $1 AND partition_key = $2 ORDER BY created DESC, id OFFSET $3)`, memory, partition, keep)
		return err
	})
}

// searchQuery turns words into a tsquery that matches any of them, with prefixes ("prefer" finds
// "preferences"); only letters and digits pass, so the model cannot write tsquery syntax.
func searchQuery(query string) string {
	words := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for i, w := range words {
		words[i] = w + ":*"
	}
	return strings.Join(words, " | ")
}

func (s *postgresMemory) Search(ctx context.Context, memory, partition, query, kind string, limit int) ([]MemoryRecord, error) {
	q := searchQuery(query)
	rows, err := s.db.Query(ctx, `SELECT id, kind, text, created, expires, agent, revision, run_id, session_id
		FROM memory_records WHERE memory = $1 AND partition_key = $2 AND expires > now()
		AND ($3 = '' OR kind = $3) AND ($4 = '' OR words @@ to_tsquery('simple', $4))
		ORDER BY CASE WHEN $4 = '' THEN 0 ELSE ts_rank(words, to_tsquery('simple', $4)) END DESC, created DESC
		LIMIT $5`, memory, partition, kind, q, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (MemoryRecord, error) {
		var r MemoryRecord
		err := row.Scan(&r.ID, &r.Kind, &r.Text, &r.Created, &r.Expires, &r.Agent, &r.Revision, &r.RunID, &r.SessionID)
		return r, err
	})
}

func (s *postgresMemory) Forget(ctx context.Context, memory, partition, id string) (bool, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM memory_records WHERE memory = $1 AND partition_key = $2 AND id = $3`, memory, partition, id)
	return tag.RowsAffected() > 0, err
}

func (s *postgresMemory) Erase(ctx context.Context, memory, partition string) (int64, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM memory_records WHERE memory = $1 AND partition_key = $2`, memory, partition)
	return tag.RowsAffected(), err
}

func (s *postgresMemory) expire(ctx context.Context) {
	t := time.NewTicker(expireEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.db.Close()
			return
		case <-t.C:
		}
		if _, err := s.db.Exec(ctx, `DELETE FROM memory_records WHERE expires <= now()`); err != nil {
			slog.Warn("expired memory records not deleted", "error", err)
		}
	}
}
