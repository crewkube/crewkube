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
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/redis/go-redis/v9"
)

// redisMemory keeps the namespace's memory and knowledge records in Redis 8 as hashes under
// crewkube:<namespace>:memory:<name>: and crewkube:<namespace>:knowledge:<name>:, searched with the
// Query Engine: one index per memory and per knowledge. Redis deletes a record when it expires.
//
// Index names are random, kept in the hash crewkube:<namespace>:indexes by kind:name. Redis answers
// "no such index" for a missing index before it checks the ACL, so a name another namespace could guess
// would tell it which memories exist; and the credential may not list indexes (FT._LIST names every
// namespace's, 0001 §14.6 V11), so erasure reads the hash.
type redisMemory struct {
	c      *redis.Client
	prefix string

	mu      sync.Mutex
	names   map[string]string
	created map[string]bool
}

const (
	// redisNever is the expiry of a knowledge record that never expires, so one range finds the unexpired.
	redisNever = int64(1) << 53
)

func newRedisMemory(cfg *StoreConfig, namespace string) (*redisMemory, error) {
	opts, err := redis.ParseURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	// The answers of FT.SEARCH are read in their RESP2 form.
	opts.DisableIdentity, opts.Protocol = true, 2
	opts.CredentialsProvider = func() (string, string) {
		if cfg.password != "" {
			return cfg.Username, cfg.password
		}
		return cfg.Username, readPassword(cfg.PasswordFile)
	}
	return &redisMemory{c: redis.NewClient(opts), prefix: "crewkube:" + namespace + ":",
		names: map[string]string{}, created: map[string]bool{}}, nil
}

// index is the name of a memory's or knowledge's index, empty before its first record.
func (s *redisMemory) index(ctx context.Context, kind, name string) (string, error) {
	field := kind + ":" + name
	s.mu.Lock()
	index := s.names[field]
	s.mu.Unlock()
	if index != "" {
		return index, nil
	}
	index, err := s.c.HGet(ctx, s.prefix+"indexes", field).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.names[field] = index
	s.mu.Unlock()
	return index, nil
}
func (s *redisMemory) key(kind, name, id string) string {
	return s.prefix + kind + ":" + name + ":" + id
}

// partitionID is the tag a record's partition is searched by: a digest, which needs no escaping.
func partitionID(partition string) string {
	sum := sha256.Sum256([]byte(partition))
	return hex.EncodeToString(sum[:16])
}

// ensureIndex names and creates the index of a memory or knowledge once per gate; the first record's
// vector length fixes the index's, as the embedding is fixed once records exist.
func (s *redisMemory) ensureIndex(ctx context.Context, kind, name string, dims int) (string, error) {
	field := kind + ":" + name
	s.mu.Lock()
	index, done := s.names[field], s.created[field]
	s.mu.Unlock()
	if done {
		return index, nil
	}
	// Gates naming it at the same time agree on the first name.
	if err := s.c.HSetNX(ctx, s.prefix+"indexes", field, s.prefix+"index:"+randomHex(16)).Err(); err != nil {
		return "", err
	}
	index, err := s.c.HGet(ctx, s.prefix+"indexes", field).Result()
	if err != nil {
		return "", err
	}
	args := []any{"FT.CREATE", index, "ON", "HASH", "PREFIX", 1, s.prefix + kind + ":" + name + ":", "STOPWORDS", 0,
		"SCHEMA", hText, "TEXT", "NOSTEM", hTime, "NUMERIC", "SORTABLE", hExpires, "NUMERIC", hHasvec, "TAG"}
	if kind == recordsMemory {
		args = append(args, hPid, "TAG", hKind, "TAG")
	} else {
		args = append(args, hTags, "TAG", "SEPARATOR", ",")
	}
	if dims > 0 {
		// shortcut: FLAT is an exact scan of the index; switch to HNSW when memories pass about 100k records.
		args = append(args, hEmbedding, "VECTOR", "FLAT", 6, "TYPE", "FLOAT32", "DIM", dims, "DISTANCE_METRIC", "COSINE")
	}
	if err := s.c.Do(ctx, args...).Err(); err != nil && !strings.Contains(err.Error(), "already exists") {
		return "", err
	}
	s.mu.Lock()
	s.names[field], s.created[field] = index, true
	s.mu.Unlock()
	return index, nil
}

// vectorBytes is a vector in the Query Engine's FLOAT32 form.
func vectorBytes(v []float32) []byte {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

// textQuery turns words into a query that matches any of them, with prefixes like searchQuery; only
// letters and digits pass, so the model cannot write query syntax.
func textQuery(query string) string {
	words := queryWords(query)
	for i, w := range words {
		if len([]rune(w)) > 1 { // the Query Engine refuses one-letter prefixes
			words[i] = w + "*"
		}
	}
	return strings.Join(words, "|")
}

// ft runs FT.SEARCH and returns the documents' fields; a missing index has none.
func (s *redisMemory) ft(ctx context.Context, index, query string, args ...any) ([]map[string]string, error) {
	if index == "" {
		return nil, nil
	}
	reply, err := s.c.Do(ctx, append([]any{"FT.SEARCH", index, query}, append(args, "DIALECT", 2)...)...).Slice()
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such index") {
			return nil, nil
		}
		return nil, err
	}
	var docs []map[string]string
	for i := 1; i < len(reply); i++ {
		doc := map[string]string{"_key": fmt.Sprint(reply[i])}
		if i+1 < len(reply) {
			if fields, ok := reply[i+1].([]any); ok {
				i++
				for j := 0; j+1 < len(fields); j += 2 {
					doc[fmt.Sprint(fields[j])] = fmt.Sprint(fields[j+1])
				}
			}
		}
		docs = append(docs, doc)
	}
	return docs, nil
}

// search returns at most limit unexpired documents matching filter, best first like the PostgreSQL store:
// nearest to vector, the records without one last; else by the query's words; else the newest.
func (s *redisMemory) search(ctx context.Context, index, filter, query string, vector []float32, limit int,
	fields []string) ([]map[string]string, error) {
	base := "@expires:[(" + strconv.FormatInt(time.Now().UnixMilli(), 10) + " +inf]" + filter
	ret := func(more []string, args ...any) []any {
		f := slices.Concat(fields, more)
		return slices.Concat([]any{"RETURN", len(f)}, anySlice(f), args)
	}
	newest := func(q string, n int) ([]map[string]string, error) {
		return s.ft(ctx, index, q, ret(nil, "SORTBY", hTime, "DESC", "LIMIT", 0, n)...)
	}
	switch {
	case vector != nil:
		near, err := s.ft(ctx, index, "("+base+" @hasvec:{1})=>[KNN "+strconv.Itoa(limit)+" @embedding $vec AS dist]",
			ret([]string{"dist"}, "PARAMS", 2, "vec", vectorBytes(vector), "SORTBY", "dist", "LIMIT", 0, limit)...)
		for _, d := range near {
			// The cosine distance, 0 to 2, as the similarity mapped to 0 to 1 like the PostgreSQL store's.
			dist, _ := strconv.ParseFloat(d["dist"], 64)
			d["score"] = strconv.FormatFloat(1-dist/2, 'g', -1, 64)
		}
		if err != nil || len(near) >= limit {
			return near, err
		}
		rest, err := newest(base+" @hasvec:{0}", limit-len(near))
		return append(near, rest...), err
	case textQuery(query) != "":
		return s.ft(ctx, index, base+" @text:("+textQuery(query)+")", ret(nil, "LIMIT", 0, limit)...)
	}
	return newest(base, limit)
}

func anySlice(s []string) []any {
	out := make([]any, len(s))
	for i, v := range s {
		out[i] = v
	}
	return out
}

func millis(s string) time.Time {
	n, _ := strconv.ParseInt(s, 10, 64)
	return time.UnixMilli(n)
}

// write stores a record's fields and its expiry in one transaction.
func (s *redisMemory) write(ctx context.Context, key string, values map[string]any, embedding []float32, expires *time.Time) error {
	values[hHasvec] = "0"
	if embedding != nil {
		values[hHasvec], values[hEmbedding] = "1", vectorBytes(embedding)
	}
	values[hExpires] = redisNever
	if expires != nil {
		values[hExpires] = expires.UnixMilli()
	}
	_, err := s.c.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Del(ctx, key)
		p.HSet(ctx, key, values)
		if expires != nil {
			p.PExpireAt(ctx, key, *expires)
		}
		return nil
	})
	return err
}

// The fields of a record's hash.
const (
	hId        = "id"
	hKind      = "kind"
	hText      = "text"
	hTime      = "time"
	hExpires   = "expires"
	hAgent     = "agent"
	hRevision  = "revision"
	hRun       = "run"
	hSession   = "session"
	hPartition = "partition"
	hPid       = "pid"
	hHasvec    = "hasvec"
	hEmbedding = "embedding"
	hKey       = "key"
	hSource    = "source"
	hEditor    = "editor"
	hDigest    = "digest"
	hPrevious  = "previous"
	hTags      = "tags"
)

var memoryFields = []string{hId, hKind, hText, hTime, hExpires, hAgent, hRevision, hRun, hSession}

func (s *redisMemory) Save(ctx context.Context, memory, partition string, rec MemoryRecord, keep, capacity int) error {
	index, err := s.ensureIndex(ctx, recordsMemory, memory, len(rec.Embedding))
	if err != nil {
		return err
	}
	if capacity > 0 {
		unlock, err := s.lock(ctx, recordsMemory, memory)
		if err != nil {
			return err
		}
		defer unlock()
		n, err := s.unexpired(ctx, index)
		if err != nil {
			return err
		}
		if n >= int64(capacity) {
			return errMemoryFull
		}
	}
	pid := partitionID(partition)
	if err := s.write(ctx, s.key(recordsMemory, memory, rec.ID), map[string]any{hId: rec.ID, hKind: rec.Kind, hText: rec.Text,
		hTime: rec.Created.UnixMilli(), hAgent: rec.Agent, hRevision: rec.Revision, hRun: rec.RunID,
		hSession: rec.SessionID, hPartition: partition, hPid: pid}, rec.Embedding, &rec.Expires); err != nil {
		return err
	}
	// The oldest beyond keep; the newest first, ties by key like the PostgreSQL store's id.
	old, err := s.ft(ctx, index, "@pid:{"+pid+"}", "NOCONTENT", "SORTBY", hTime, "DESC",
		"LIMIT", keep, maxListedRecords)
	if err != nil || len(old) == 0 {
		return err
	}
	keys := make([]string, 0, len(old))
	for _, d := range old {
		keys = append(keys, d["_key"])
	}
	return s.c.Del(ctx, keys...).Err()
}

func (s *redisMemory) Search(ctx context.Context, memory, partition, query string, vector []float32, kind string,
	limit int) ([]MemoryRecord, error) {
	filter := " @pid:{" + partitionID(partition) + "}"
	if kind != "" {
		filter += " @kind:{" + kind + "}" // one of memoryKinds: plain words
	}
	index, err := s.index(ctx, recordsMemory, memory)
	if err != nil || index == "" {
		return nil, err
	}
	docs, err := s.search(ctx, index, filter, query, vector, limit, memoryFields)
	out := make([]MemoryRecord, 0, len(docs))
	for _, d := range docs {
		score, _ := strconv.ParseFloat(d["score"], 64)
		out = append(out, MemoryRecord{ID: d[hId], Kind: d[hKind], Text: d[hText], Created: millis(d[hTime]),
			Expires: millis(d[hExpires]), Agent: d[hAgent], Revision: d[hRevision], RunID: d[hRun], SessionID: d[hSession],
			Score: score})
	}
	return out, err
}

func (s *redisMemory) Forget(ctx context.Context, memory, partition, id string) (bool, error) {
	key := s.key(recordsMemory, memory, id)
	owner, err := s.c.HGet(ctx, key, hPartition).Result()
	if errors.Is(err, redis.Nil) || (err == nil && owner != partition) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	n, err := s.c.Del(ctx, key).Result()
	return n > 0, err
}

func (s *redisMemory) Erase(ctx context.Context, memory, partition string) (int64, error) {
	index, err := s.index(ctx, recordsMemory, memory)
	if err != nil {
		return 0, err
	}
	var n int64
	for {
		docs, err := s.ft(ctx, index, "@pid:{"+partitionID(partition)+"}", "NOCONTENT",
			"LIMIT", 0, maxListedRecords)
		if err != nil || len(docs) == 0 {
			return n, err
		}
		keys := make([]string, 0, len(docs))
		for _, d := range docs {
			keys = append(keys, d["_key"])
		}
		deleted, err := s.c.Del(ctx, keys...).Result()
		if n += deleted; err != nil {
			return n, err
		}
	}
}

// lock holds one memory or knowledge for a writer, so concurrent writes cannot pass its limit together.
func (s *redisMemory) lock(ctx context.Context, kind, name string) (func(), error) {
	key, token := s.prefix+"lock:"+kind+":"+name, randomHex(16)
	for {
		ok, err := s.c.SetNX(ctx, key, token, 10*time.Second).Result()
		if err != nil {
			return nil, err
		}
		if ok {
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
	// Unlocked by a transaction, not a script: the store's ACL grants no scripting.
	return func() {
		_ = s.c.Watch(context.WithoutCancel(ctx), func(tx *redis.Tx) error {
			if held, err := tx.Get(ctx, key).Result(); err != nil || held != token {
				return err
			}
			_, err := tx.TxPipelined(ctx, func(p redis.Pipeliner) error { return p.Del(ctx, key).Err() })
			return err
		}, key)
	}, nil
}

func (s *redisMemory) PutKnowledge(ctx context.Context, knowledge string, rec KnowledgeRecord, max int) (string, error) {
	index, err := s.ensureIndex(ctx, recordsKnowledge, knowledge, len(rec.Embedding))
	if err != nil {
		return "", err
	}
	unlock, err := s.lock(ctx, recordsKnowledge, knowledge)
	if err != nil {
		return "", err
	}
	defer unlock()
	key := s.key(recordsKnowledge, knowledge, rec.Key)
	previous, err := s.c.HGet(ctx, key, hDigest).Result()
	if errors.Is(err, redis.Nil) {
		n, err := s.unexpired(ctx, index)
		if err != nil {
			return "", err
		}
		if n >= int64(max) {
			return "", errKnowledgeFull
		}
	} else if err != nil {
		return "", err
	}
	return previous, s.write(ctx, key, map[string]any{hKey: rec.Key, hText: rec.Text, hSource: rec.Source,
		hEditor: rec.Editor, hTime: rec.Updated.UnixMilli(), hDigest: rec.Digest, hPrevious: previous,
		hTags: strings.Join(rec.Tags, ",")}, rec.Embedding, rec.Expires)
}

func (s *redisMemory) DeleteKnowledge(ctx context.Context, knowledge, key string) (bool, error) {
	n, err := s.c.Del(ctx, s.key(recordsKnowledge, knowledge, key)).Result()
	return n > 0, err
}

func (s *redisMemory) SearchKnowledge(ctx context.Context, knowledge, query string, vector []float32, tags []string,
	limit int) ([]KnowledgeRecord, error) {
	index, err := s.index(ctx, recordsKnowledge, knowledge)
	if err != nil || index == "" {
		return nil, err
	}
	var filter strings.Builder
	for _, t := range tags {
		filter.WriteString(" @tags:{" + tagValue(t) + "}")
	}
	docs, err := s.search(ctx, index, filter.String(), query, vector, limit,
		[]string{hKey, hText, hSource, hEditor, hTime, hExpires, hDigest, hPrevious, hTags})
	out := make([]KnowledgeRecord, 0, len(docs))
	for _, d := range docs {
		r := KnowledgeRecord{Key: d[hKey], Text: d[hText], Source: d[hSource], Editor: d[hEditor], Updated: millis(d[hTime]),
			Digest: d[hDigest], Previous: d[hPrevious]}
		r.Score, _ = strconv.ParseFloat(d["score"], 64)
		if d[hTags] != "" {
			r.Tags = strings.Split(d[hTags], ",")
		}
		if e, _ := strconv.ParseInt(d[hExpires], 10, 64); e < redisNever {
			t := time.UnixMilli(e)
			r.Expires = &t
		}
		out = append(out, r)
	}
	return out, err
}

// exportUser returns the unexpired records of the partition in every memory, oldest first.
func (s *redisMemory) exportUser(ctx context.Context, partition string) ([]ExportedMemoryRecord, error) {
	names, err := s.memories(ctx)
	if err != nil {
		return nil, err
	}
	var out []ExportedMemoryRecord
	for _, name := range names {
		index, err := s.index(ctx, recordsMemory, name)
		if err != nil {
			return nil, err
		}
		docs, err := s.ft(ctx, index, "@pid:{"+partitionID(partition)+"} @expires:[("+
			strconv.FormatInt(time.Now().UnixMilli(), 10)+" +inf]", slices.Concat([]any{"RETURN", len(memoryFields)},
			anySlice(memoryFields), []any{"SORTBY", hTime, "ASC", "LIMIT", 0, maxListedRecords})...)
		if err != nil {
			return nil, err
		}
		for _, d := range docs {
			out = append(out, ExportedMemoryRecord{Memory: name, Kind: d[hKind], Text: d[hText], Created: millis(d[hTime]),
				Expires: millis(d[hExpires]), Agent: d[hAgent], RunID: d[hRun], SessionID: d[hSession]})
		}
	}
	return out, nil
}

// eraseUser deletes the partition's records in every memory.
func (s *redisMemory) eraseUser(ctx context.Context, partition string) (int, error) {
	names, err := s.memories(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, name := range names {
		deleted, err := s.Erase(ctx, name, partition)
		if n += int(deleted); err != nil {
			return n, err
		}
	}
	return n, nil
}

// memories are the names of the namespace's memories that have an index, sorted.
func (s *redisMemory) memories(ctx context.Context) ([]string, error) {
	fields, err := s.c.HKeys(ctx, s.prefix+"indexes").Result()
	var names []string
	for _, f := range fields {
		if name, ok := strings.CutPrefix(f, recordsMemory+":"); ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, err
}

// tagValue escapes a tag for a TAG query: tags are letters, digits, dots, dashes, and underscores.
func tagValue(t string) string {
	var b strings.Builder
	for _, r := range t {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// unexpired counts the unexpired records of an index.
func (s *redisMemory) unexpired(ctx context.Context, index string) (int64, error) {
	return s.count(ctx, index, "@expires:[("+strconv.FormatInt(time.Now().UnixMilli(), 10)+" +inf]")
}

func (s *redisMemory) count(ctx context.Context, index, query string) (int64, error) {
	if index == "" {
		return 0, nil
	}
	reply, err := s.c.Do(ctx, "FT.SEARCH", index, query, "LIMIT", 0, 0, "DIALECT", 2).Slice()
	if err != nil || len(reply) == 0 {
		return 0, err
	}
	n, _ := reply[0].(int64)
	return n, nil
}

func (s *redisMemory) Records(ctx context.Context, kind, name string) (int64, error) {
	index, err := s.index(ctx, kind, name)
	if err != nil {
		return 0, err
	}
	return s.count(ctx, index, "*")
}
