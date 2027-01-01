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
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// CountRecords counts the records of one memory or knowledge (kind memory or knowledge) in the
// namespace's store with the StateStore's credential, for the operator's status.records, which locks
// the embedding (0001 §14.4 P8). It reads only, and never creates tables or indexes.
func CountRecords(ctx context.Context, url, username, password, namespace, kind, name string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if !isPostgres(url) {
		s, err := newRedisMemory(&StoreConfig{URL: url, Username: username, password: password}, namespace)
		if err != nil {
			return 0, err
		}
		defer func() { _ = s.c.Close() }()
		return s.Records(ctx, kind, name)
	}
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return 0, err
	}
	cfg.User, cfg.Password = username, password
	if cfg.ConnectTimeout == 0 {
		cfg.ConnectTimeout = storeConnectTimeout
	}
	cfg.RuntimeParams["search_path"] = PostgresSchema(namespace)
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var n int64
	err = conn.QueryRow(ctx, countSQL(kind), name).Scan(&n)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "42P01" { // no gate created the table yet
		return 0, nil
	}
	return n, err
}

// countSQL counts the records of one memory or knowledge: its table and column are named after the kind.
func countSQL(kind string) string {
	if kind != recordsKnowledge {
		kind = recordsMemory
	}
	return `SELECT count(*) FROM ` + kind + `_records WHERE ` + kind + ` = $1`
}
