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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// redisEnv is the test Redis 8 (make test-redis): its URL with the default user, which may do anything.
// Without it, the Redis memory tests are skipped.
const redisEnv = "CREWKUBE_TEST_REDIS_URL"

// RedisACL is the namespace user's ACL from docs/reference/statestore.md, after the key pattern.
const RedisACL = "resetchannels -@all +@connection +@read +@write +@transaction -@dangerous -scan " +
	"+@search -ft._list -ft.dictadd -ft.dictdel -ft.dictdump -ft.config"

// testRedis removes the namespace's keys and indexes, creates its user with the documented ACL, and
// returns a store config for that user; each test gets its own namespace.
func testRedis(t *testing.T, namespace string) *StoreConfig {
	t.Helper()
	url := os.Getenv(redisEnv)
	if url == "" {
		t.Skip(redisEnv + " is not set; run make test-redis")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	opts.Protocol = 2
	admin := redis.NewClient(opts)
	defer func() { _ = admin.Close() }()
	ctx, prefix := t.Context(), "crewkube:"+namespace+":"
	indexes, err := admin.Do(ctx, "FT._LIST").StringSlice()
	if err != nil {
		t.Fatal(err)
	}
	for _, index := range indexes {
		if strings.HasPrefix(index, prefix) {
			_ = admin.Do(ctx, "FT.DROPINDEX", index).Err()
		}
	}
	keys, err := admin.Keys(ctx, prefix+"*").Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) > 0 {
		_ = admin.Del(ctx, keys...).Err()
	}
	user := "crewkube-" + namespace
	if err := admin.Do(ctx, append([]any{"ACL", "SETUSER", user, "reset", "on", ">test-only", "~" + prefix + "*"},
		anySlice(strings.Fields(RedisACL))...)...).Err(); err != nil {
		t.Fatal(err)
	}
	pw := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(pw, []byte("test-only"), 0o600); err != nil {
		t.Fatal(err)
	}
	return &StoreConfig{URL: url, Username: user, PasswordFile: pw}
}

// TestRedisMemoryIsolation checks that the documented ACL keeps a namespace in its own memory: another
// namespace's records are not found, its indexes cannot be read or listed, and their names are random.
func TestRedisMemoryIsolation(t *testing.T) {
	ctx, now := t.Context(), time.Now()
	ours, err := NewMemoryStore(ctx, testRedis(t, "iso-a"), "iso-a", true)
	if err != nil {
		t.Fatal(err)
	}
	theirsCfg := testRedis(t, "iso-b")
	theirs, err := NewMemoryStore(ctx, theirsCfg, "iso-b", true)
	if err != nil {
		t.Fatal(err)
	}
	rec := MemoryRecord{ID: "r1", Kind: "fact", Text: "Prefers German", Created: now, Expires: now.Add(time.Hour)}
	if err := theirs.Save(ctx, "customer", "alice", rec, 10, 0); err != nil {
		t.Fatal(err)
	}
	if recs, err := ours.Search(ctx, "customer", "alice", "german", nil, "", 10); err != nil || len(recs) != 0 {
		t.Fatalf("another namespace's record: %v %v", recs, err)
	}
	c := ours.(*redisMemory).c
	foreign, err := theirs.(*redisMemory).index(ctx, recordsMemory, "customer")
	if err != nil || !strings.HasPrefix(foreign, "crewkube:iso-b:index:") || strings.Contains(foreign, "customer") {
		t.Fatalf("their index has a random name under their prefix: %q %v", foreign, err)
	}
	for _, cmd := range [][]any{{"FT.SEARCH", foreign, "*"}, {"FT.INFO", foreign}, {"FT._LIST"}, {"FT.DICTDUMP", "d"},
		{"FT.DROPINDEX", foreign}, {"HGETALL", "crewkube:iso-b:memory:customer:r1"}, {"HGETALL", "crewkube:iso-b:indexes"}} {
		if err := c.Do(ctx, cmd...).Err(); err == nil || !strings.Contains(err.Error(), "NOPERM") {
			t.Errorf("%v: %v", cmd, err)
		}
	}
	if recs, _ := theirs.Search(ctx, "customer", "alice", "", nil, "", 10); len(recs) != 1 {
		t.Errorf("their record: %v", recs)
	}
}

// TestEraseRedisMemory exports, then erases one user's records in every memory on Redis; another user's
// and a caller partition with the same name stay.
func TestEraseRedisMemory(t *testing.T) {
	const ns = "erase-redis-test"
	cfg, ctx, now := testRedis(t, ns), t.Context(), time.Now()
	memory, err := NewMemoryStore(ctx, cfg, ns, false)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range []string{userKey("idp", "alice"), userKey("idp", "bob"), "caller:alice"} {
		for _, m := range []string{"customer", "notes"} {
			rec := MemoryRecord{ID: m + string(rune('a'+i)), Kind: "fact", Text: "Prefers tea", Created: now, Expires: now.Add(time.Hour)}
			if err := memory.Save(ctx, m, p, rec, 100, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	f := &EraseFile{Namespace: ns, User: "alice", Issuer: "idp", Export: true, Memory: cfg}
	counts, export, err := Erase(ctx, f)
	if err != nil || counts.MemoryRecords != 2 || len(export.MemoryRecords) != 2 || export.MemoryRecords[0].Memory != "customer" {
		t.Fatalf("export: %+v %+v %v", counts, export, err)
	}
	f.Export = false
	if counts, _, err = Erase(ctx, f); err != nil || counts.MemoryRecords != 2 {
		t.Fatalf("erase: %+v %v", counts, err)
	}
	for _, p := range []string{userKey("idp", "bob"), "caller:alice"} {
		if left, _ := memory.Search(ctx, "notes", p, "", nil, "", 10); len(left) != 1 {
			t.Errorf("%q lost records: %d", p, len(left))
		}
	}
	if left, _ := memory.Search(ctx, "customer", userKey("idp", "alice"), "", nil, "", 10); len(left) != 0 {
		t.Errorf("alice's records stayed: %d", len(left))
	}
}

// TestCountRecordsRedis checks what the operator counts for status.records, with the namespace's user.
func TestCountRecordsRedis(t *testing.T) {
	const ns = "count-redis-test"
	cfg, ctx, now := testRedis(t, ns), t.Context(), time.Now()
	if n, err := CountRecords(ctx, cfg.URL, cfg.Username, "test-only", ns, recordsMemory, "customer"); n != 0 || err != nil {
		t.Fatalf("before any record: %d %v", n, err)
	}
	s, err := NewMemoryStore(ctx, cfg, ns, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"alice", "bob"} {
		if err := s.Save(ctx, "customer", p, MemoryRecord{ID: p, Kind: "fact", Text: "x", Created: now, Expires: now.Add(time.Hour)}, 10, 0); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := CountRecords(ctx, cfg.URL, cfg.Username, "test-only", ns, recordsMemory, "customer"); n != 2 || err != nil {
		t.Errorf("records: %d %v", n, err)
	}
}
