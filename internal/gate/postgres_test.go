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
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// postgresEnv is the test database (make test-postgres): its URL, a role that owns it, and the role's
// password. Without it, the PostgreSQL tests are skipped.
const postgresEnv = "CREWKUBE_TEST_POSTGRES_URL"

// testPostgres creates the namespace's schema as the database owner would and returns a store config
// for it; each test gets its own namespace.
func testPostgres(t *testing.T, namespace string) *StoreConfig {
	t.Helper()
	url := os.Getenv(postgresEnv)
	if url == "" {
		t.Skip(postgresEnv + " is not set; run make test-postgres")
	}
	conn, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	schema := pgx.Identifier{PostgresSchema(namespace)}.Sanitize()
	if _, err := conn.Exec(t.Context(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE; CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	cfg := conn.Config()
	pw := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(pw, []byte(cfg.Password), 0o600); err != nil {
		t.Fatal(err)
	}
	return &StoreConfig{URL: url, Username: cfg.User, PasswordFile: pw}
}

// TestSessionBackends checks the store semantics the gate relies on, against each backend.
func TestSessionBackends(t *testing.T) {
	// Each backend returns its store and how to let time pass for it: miniredis expires keys only when told.
	backends := map[string]func(t *testing.T) (SessionStore, func(time.Duration)){
		"redis": func(t *testing.T) (SessionStore, func(time.Duration)) {
			s, mr := newSessions(t)
			return s, mr.FastForward
		},
		"postgresql": func(t *testing.T) (SessionStore, func(time.Duration)) {
			s, err := NewSessionStore(t.Context(), testPostgres(t, "sessions-test"), "sessions-test", "support")
			if err != nil {
				t.Fatal(err)
			}
			return s, time.Sleep
		},
	}
	for name, open := range backends {
		t.Run(name, func(t *testing.T) {
			s, pass := open(t)
			ctx := t.Context()
			const id = "0123456789abcdef0123456789abcdef"
			if rec, err := s.load(ctx, id); err != nil || rec != nil {
				t.Fatalf("unknown session: %+v %v", rec, err)
			}

			if ok, err := s.lock(ctx, id, "a", time.Minute); !ok || err != nil {
				t.Fatalf("lock a new session: %v %v", ok, err)
			}
			if ok, _ := s.lock(ctx, id, "b", time.Minute); ok {
				t.Fatal("a second turn took a held lock")
			}
			s.unlock(ctx, id, "b") // not the holder: changes nothing
			if ok, _ := s.lock(ctx, id, "c", time.Minute); ok {
				t.Fatal("another token released the lock")
			}
			s.unlock(ctx, id, "a")
			if ok, _ := s.lock(ctx, id, "d", 50*time.Millisecond); !ok {
				t.Fatal("the lock was not given back")
			}
			pass(1100 * time.Millisecond)
			if ok, _ := s.lock(ctx, id, "e", time.Minute); !ok {
				t.Fatal("an ended lease still holds the lock")
			}

			rec := &sessionRecord{Interface: "chat/v1", Owner: "user:x\nalice", Count: 1}
			if err := s.save(ctx, id, rec, 0, time.Hour); err != nil {
				t.Fatal(err)
			}
			if err := s.save(ctx, id, rec, 0, time.Hour); !errors.Is(err, errTurnCount) {
				t.Fatalf("a stale turn was saved: %v", err)
			}
			rec.Count = 2
			if err := s.save(ctx, id, rec, 1, time.Hour); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.load(ctx, id); got == nil || got.Count != 2 || got.Owner != rec.Owner {
				t.Fatalf("load: %+v", got)
			}

			// Two turns of the same count race: exactly one is saved.
			var wg sync.WaitGroup
			errs := make([]error, 2)
			for i := range errs {
				wg.Go(func() {
					r := *rec
					r.Count = 3
					errs[i] = s.save(ctx, id, &r, 2, time.Hour)
				})
			}
			wg.Wait()
			if (errs[0] == nil) == (errs[1] == nil) {
				t.Fatalf("racing saves: %v", errs)
			}

			if err := s.delete(ctx, id); err != nil {
				t.Fatal(err)
			}
			if got, _ := s.load(ctx, id); got != nil {
				t.Fatal("deleted session still loads")
			}
			if err := s.save(ctx, "ffffffffffffffffffffffffffffffff", rec, 0, time.Second); err != nil {
				t.Fatal(err)
			}
			pass(2100 * time.Millisecond)
			if got, _ := s.load(ctx, "ffffffffffffffffffffffffffffffff"); got != nil {
				t.Fatal("an expired session still loads")
			}
		})
	}
}

// TestCountRecordsPostgres checks what the operator counts for status.records: 0 before any gate made
// the tables, then the memory's records.
func TestCountRecordsPostgres(t *testing.T) {
	const ns = "count-pg-test"
	cfg, ctx, now := testPostgres(t, ns), t.Context(), time.Now()
	password := readPassword(cfg.PasswordFile)
	if n, err := CountRecords(ctx, cfg.URL, cfg.Username, password, ns, recordsKnowledge, "faq"); n != 0 || err != nil {
		t.Fatalf("before the tables: %d %v", n, err)
	}
	s, err := NewMemoryStore(ctx, cfg, ns, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutKnowledge(ctx, "faq", KnowledgeRecord{Key: "hours", Text: "9 to 17", Updated: now, Digest: "d"}, 10); err != nil {
		t.Fatal(err)
	}
	if n, err := CountRecords(ctx, cfg.URL, cfg.Username, password, ns, recordsKnowledge, "faq"); n != 1 || err != nil {
		t.Errorf("records: %d %v", n, err)
	}
}
