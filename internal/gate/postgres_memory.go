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
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// postgresMemory keeps the namespace's memory records in its schema, one row per record (0001 §6.9).
type postgresMemory struct {
	db *pgxpool.Pool
	// vector is pgvector's schema-qualified type, such as "public".vector; empty without vector memories.
	vector, distance string
}

// NewMemoryStore opens the namespace's StateStore serving memory. On Redis the records are hashes the
// Query Engine searches (redisMemory). On PostgreSQL it deletes expired records every 10 minutes;
// searches already skip them. With vectors set, the records also keep an embedding, which needs the
// pgvector extension in the database (the operator checks it: StoreUnsuitable).
func NewMemoryStore(ctx context.Context, cfg *StoreConfig, namespace string, vectors bool) (MemoryStore, error) {
	if !isPostgres(cfg.URL) {
		return newRedisMemory(cfg, namespace)
	}
	db, err := openPostgres(ctx, cfg, namespace)
	if err != nil {
		return nil, err
	}
	s := &postgresMemory{db: db}
	if vectors {
		// The search_path holds only the namespace's schema, so the type and operator are qualified.
		var schema string
		if err := db.QueryRow(ctx, `SELECT extnamespace::regnamespace::text FROM pg_extension WHERE extname = 'vector'`).
			Scan(&schema); err != nil {
			db.Close()
			return nil, fmt.Errorf("the memory store has no pgvector extension: %w", err)
		}
		s.vector, s.distance = schema+".vector", "OPERATOR("+schema+".<=>)"
		// One column of any length: a memory's vectors keep the length of its dimensions.
		// shortcut: no ANN index (it needs a fixed length), so a search scans the partition's rows; add a
		// per-memory partial index when partitions grow past tens of thousands of records.
		for _, table := range []string{"memory_records", "knowledge_records"} {
			if _, err := db.Exec(ctx, `ALTER TABLE `+table+` ADD COLUMN IF NOT EXISTS embedding `+s.vector); err != nil {
				if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "42701" { // another replica added it
					db.Close()
					return nil, err
				}
			}
		}
	}
	go s.expire(ctx)
	return s, nil
}

// vectorLiteral writes a vector in pgvector's text form, such as [0.1,0.2].
func vectorLiteral(v []float32) any {
	if v == nil {
		return nil
	}
	parts := make([]string, len(v))
	for i, f := range v {
		parts[i] = strconv.FormatFloat(float64(f), 'g', -1, 32)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func (s *postgresMemory) Save(ctx context.Context, memory, partition string, rec MemoryRecord, keep int) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		columns, values, args := "", "", []any{rec.ID, memory, partition, rec.Kind, rec.Text, rec.Created, rec.Expires,
			rec.Agent, rec.Revision, rec.RunID, rec.SessionID}
		if s.vector != "" {
			columns, values, args = ", embedding", ", $12::"+s.vector, append(args, vectorLiteral(rec.Embedding))
		}
		if _, err := tx.Exec(ctx, `INSERT INTO memory_records (id, memory, partition_key, kind, text, created, expires,
			agent, revision, run_id, session_id`+columns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11`+values+`)`,
			args...); err != nil {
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

func (s *postgresMemory) Search(ctx context.Context, memory, partition, query string, vector []float32, kind string,
	limit int) ([]MemoryRecord, error) {
	const columns = `SELECT id, kind, text, created, expires, agent, revision, run_id, session_id
		FROM memory_records WHERE memory = $1 AND partition_key = $2 AND expires > now() AND ($3 = '' OR kind = $3)`
	var rows pgx.Rows
	var err error
	if vector != nil && s.vector != "" {
		// Nearest by cosine distance; records saved without a vector come last.
		rows, err = s.db.Query(ctx, columns+` ORDER BY embedding `+s.distance+` $4::`+s.vector+`, created DESC LIMIT $5`,
			memory, partition, kind, vectorLiteral(vector), limit)
	} else {
		rows, err = s.db.Query(ctx, columns+` AND ($4 = '' OR words @@ to_tsquery('simple', $4))
			ORDER BY CASE WHEN $4 = '' THEN 0 ELSE ts_rank(words, to_tsquery('simple', $4)) END DESC, created DESC
			LIMIT $5`, memory, partition, kind, searchQuery(query), limit)
	}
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
		for _, table := range []string{"memory_records", "knowledge_records"} {
			if _, err := s.db.Exec(ctx, `DELETE FROM `+table+` WHERE expires <= now()`); err != nil {
				slog.Warn("expired records not deleted", "table", table, "error", err)
			}
		}
	}
}

func (s *postgresMemory) PutKnowledge(ctx context.Context, knowledge string, rec KnowledgeRecord, max int) (string, error) {
	var previous string
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// One writer per knowledge at a time, so concurrent new keys cannot pass maxRecords together.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('crewkube.knowledge'), hashtext(current_schema() || $1))`,
			knowledge); err != nil {
			return err
		}
		err := tx.QueryRow(ctx, `SELECT digest FROM knowledge_records WHERE knowledge = $1 AND key = $2`, knowledge, rec.Key).
			Scan(&previous)
		if errors.Is(err, pgx.ErrNoRows) {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM knowledge_records WHERE knowledge = $1
				AND (expires IS NULL OR expires > now())`, knowledge).Scan(&n); err != nil {
				return err
			}
			if n >= max {
				return errKnowledgeFull
			}
		} else if err != nil {
			return err
		}
		columns, values, set, args := "", "", "", []any{knowledge, rec.Key, rec.Text, rec.Source, rec.Editor, rec.Updated,
			rec.Expires, rec.Digest, previous}
		if s.vector != "" {
			columns, values, set = ", embedding", ", $10::"+s.vector, ", embedding = EXCLUDED.embedding"
			args = append(args, vectorLiteral(rec.Embedding))
		}
		_, err = tx.Exec(ctx, `INSERT INTO knowledge_records (knowledge, key, text, source, editor, updated, expires, digest,
			previous`+columns+`) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9`+values+`) ON CONFLICT (knowledge, key) DO UPDATE SET
			text = EXCLUDED.text, source = EXCLUDED.source, editor = EXCLUDED.editor, updated = EXCLUDED.updated,
			expires = EXCLUDED.expires, digest = EXCLUDED.digest, previous = EXCLUDED.previous`+set, args...)
		return err
	})
	return previous, err
}

func (s *postgresMemory) DeleteKnowledge(ctx context.Context, knowledge, key string) (bool, error) {
	tag, err := s.db.Exec(ctx, `DELETE FROM knowledge_records WHERE knowledge = $1 AND key = $2`, knowledge, key)
	return tag.RowsAffected() > 0, err
}

func (s *postgresMemory) SearchKnowledge(ctx context.Context, knowledge, query string, vector []float32,
	limit int) ([]KnowledgeRecord, error) {
	const columns = `SELECT key, text, source, editor, updated, expires, digest, previous FROM knowledge_records
		WHERE knowledge = $1 AND (expires IS NULL OR expires > now())`
	var rows pgx.Rows
	var err error
	if vector != nil && s.vector != "" {
		rows, err = s.db.Query(ctx, columns+` ORDER BY embedding `+s.distance+` $2::`+s.vector+`, updated DESC LIMIT $3`,
			knowledge, vectorLiteral(vector), limit)
	} else {
		rows, err = s.db.Query(ctx, columns+` AND ($2 = '' OR words @@ to_tsquery('simple', $2))
			ORDER BY CASE WHEN $2 = '' THEN 0 ELSE ts_rank(words, to_tsquery('simple', $2)) END DESC, updated DESC
			LIMIT $3`, knowledge, searchQuery(query), limit)
	}
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (KnowledgeRecord, error) {
		var r KnowledgeRecord
		err := row.Scan(&r.Key, &r.Text, &r.Source, &r.Editor, &r.Updated, &r.Expires, &r.Digest, &r.Previous)
		return r, err
	})
}
