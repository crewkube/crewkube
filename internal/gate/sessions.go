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
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/crewkube/crewkube/internal/protocol"
)

// Session problem codes (0001 §6.8).
const (
	SessionNotFound         = "SessionNotFound"
	SessionBusy             = "SessionBusy"
	SessionConflict         = "SessionConflict"
	SessionStoreUnavailable = "SessionStoreUnavailable"
	sessionHeader           = "Crewkube-Session-Id"
	// maxState bounds the session state a runner returns.
	maxState = 8 << 10
)

// sessionID is the form of the IDs the gate creates: random 128-bit values in hex.
var sessionID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// SessionStore keeps an agent's sessions: in Redis or in PostgreSQL. Every method works on one session of
// the agent, which the store's credential limits to the agent's namespace (0003 §4).
type SessionStore interface {
	// load returns the session, or nil when there is none or it expired.
	load(ctx context.Context, id string) (*sessionRecord, error)
	// lock takes the session's turn lock, a lease that ends with the turn's deadline.
	lock(ctx context.Context, id, token string, lease time.Duration) (bool, error)
	// unlock gives the lock back, unless its lease ended and another turn holds it.
	unlock(ctx context.Context, id, token string)
	// save writes the session if its stored turn count is still count, atomically, else errTurnCount.
	save(ctx context.Context, id string, rec *sessionRecord, count int, ttl time.Duration) error
	delete(ctx context.Context, id string) error
}

// NewSessionStore connects to the store; the password file is read for every new connection, so a
// rotated Secret is used without a restart.
func NewSessionStore(ctx context.Context, cfg *StoreConfig, namespace, agent string) (SessionStore, error) {
	if isPostgres(cfg.URL) {
		return newPostgresSessions(ctx, cfg, namespace, agent)
	}
	opts, err := redis.ParseURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	opts.DisableIdentity = true
	opts.CredentialsProvider = func() (string, string) {
		return cfg.Username, readPassword(cfg.PasswordFile)
	}
	return &redisSessions{c: redis.NewClient(opts), namespace: namespace, agent: agent,
		prefix: "crewkube:" + namespace + ":session:" + agent + ":"}, nil
}

func readPassword(file string) string {
	password, _ := os.ReadFile(file)
	return strings.TrimSpace(string(password))
}

// redisSessions keeps the agent's sessions in Redis under crewkube:<namespace>:session:<agent>:, the
// namespace's key prefix, which its credential is limited to.
type redisSessions struct {
	c                *redis.Client
	namespace, agent string
	prefix           string
}

// sessionRecord is one session as stored: its interface version, owner, turn count, the kept turns, and state.
type sessionRecord struct {
	Interface string          `json:"interface"`
	Owner     string          `json:"owner"`
	Count     int             `json:"count"`
	Turns     []storedTurn    `json:"turns"`
	State     json.RawMessage `json:"state,omitempty"`
}

// storedTurn is one successful turn: validated input and output, who spoke, and the revision that answered.
type storedTurn struct {
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output"`
	User       string          `json:"user,omitempty"`
	UserIssuer string          `json:"userIssuer,omitempty"`
	Revision   string          `json:"revision,omitempty"`
	At         time.Time       `json:"at"`
}

func (s *redisSessions) load(ctx context.Context, id string) (*sessionRecord, error) {
	raw, err := s.c.Get(ctx, s.prefix+id).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec sessionRecord
	return &rec, json.Unmarshal(raw, &rec)
}

func (s *redisSessions) lock(ctx context.Context, id, token string, lease time.Duration) (bool, error) {
	return s.c.SetNX(ctx, s.prefix+id+":lock", token, lease).Result()
}

// unlock uses a transaction, not a script: the store's ACL grants no scripting (docs/reference/statestore.md).
func (s *redisSessions) unlock(ctx context.Context, id, token string) {
	key := s.prefix + id + ":lock"
	_ = s.c.Watch(ctx, func(tx *redis.Tx) error {
		if held, err := tx.Get(ctx, key).Result(); err != nil || held != token {
			return err
		}
		_, err := tx.TxPipelined(ctx, func(p redis.Pipeliner) error { return p.Del(ctx, key).Err() })
		return err
	}, key)
}

// errTurnCount is returned by save when the session's turn count is no longer the one the turn loaded.
var errTurnCount = errors.New("the session changed during the turn")

func (s *redisSessions) save(ctx context.Context, id string, rec *sessionRecord, count int, ttl time.Duration) error {
	key := s.prefix + id
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.c.Watch(ctx, func(tx *redis.Tx) error {
		raw, err := tx.Get(ctx, key).Bytes()
		stored := 0
		switch {
		case errors.Is(err, redis.Nil):
		case err != nil:
			return err
		default:
			var cur sessionRecord
			if err := json.Unmarshal(raw, &cur); err != nil {
				return err
			}
			stored = cur.Count
		}
		if stored != count {
			return errTurnCount
		}
		_, err = tx.TxPipelined(ctx, func(p redis.Pipeliner) error {
			p.Set(ctx, key, data, ttl)
			// Each user's index of the sessions holding their data, for erasure, lives as long as the longest.
			for _, u := range sessionUsers(rec) {
				index := userIndex(s.namespace, u)
				p.SAdd(ctx, index, s.agent+":"+id)
				p.ExpireNX(ctx, index, ttl)
				p.ExpireGT(ctx, index, ttl)
			}
			return nil
		})
		return err
	}, key)
}

func (s *redisSessions) delete(ctx context.Context, id string) error {
	return s.c.Del(ctx, s.prefix+id).Err()
}

// turn is one session turn in progress: the session as loaded, and the lock it holds.
type turn struct {
	store    SessionStore
	cfg      *SessionConfig
	id, lock string
	rec      *sessionRecord
	count    int // the turn count it loaded
}

// sessionOwner is whose session a call addresses (0001 §6.8): the user context's issuer and username
// for owner user, else the caller.
func sessionOwner(cfg *SessionConfig, subject string, current *run) string {
	if cfg.Owner != "caller" && current.user != "" {
		return userKey(current.userIssuer, current.user)
	}
	return "caller:" + subject
}

// beginTurn loads or creates the call's session, checks its owner and If-Match, and takes its lock.
func (g *Gate) beginTurn(r *http.Request, iface protocol.Interface, cfg *SessionConfig, subject string, current *run,
	lease time.Duration) (*turn, int, string, string) {
	store := g.cfg.Sessions
	owner := sessionOwner(cfg, subject, current)
	t := &turn{store: store, cfg: cfg, id: r.Header.Get(sessionHeader), lock: randomHex(16)}
	ctx := r.Context()
	if t.id == "" {
		t.id = randomHex(16)
		t.rec = &sessionRecord{Interface: iface.Name + "/" + iface.Version, Owner: owner}
	} else {
		if !sessionID.MatchString(t.id) {
			return nil, http.StatusNotFound, SessionNotFound, "no such session"
		}
		rec, err := store.load(ctx, t.id)
		if err != nil {
			return nil, http.StatusServiceUnavailable, SessionStoreUnavailable, "the session store did not answer"
		}
		// Another owner's session answers like an unknown one, so a guessed or leaked ID reveals nothing.
		if rec == nil || rec.Owner != owner || rec.Interface != iface.Name+"/"+iface.Version {
			return nil, http.StatusNotFound, SessionNotFound, "no such session"
		}
		t.rec, t.count = rec, rec.Count
	}
	if m := strings.Trim(r.Header.Get("If-Match"), `"`); m != "" {
		if n, err := strconv.Atoi(m); err != nil || n != t.count {
			return nil, http.StatusPreconditionFailed, SessionConflict, "the session has " + strconv.Itoa(t.count) + " turns"
		}
	}
	ok, err := store.lock(ctx, t.id, t.lock, lease)
	switch {
	case err != nil:
		return nil, http.StatusServiceUnavailable, SessionStoreUnavailable, "the session store did not answer"
	case !ok:
		return nil, http.StatusConflict, SessionBusy, "another turn of this session is running"
	}
	current.history, current.session = t.history(), t.id
	current.state = t.rec.State
	return t, 0, "", ""
}

// history is the kept turns the runner gets, oldest first, without the oldest beyond maxHistoryTokens
// (estimated at four bytes a token).
func (t *turn) history() []protocol.Turn {
	turns := t.rec.Turns
	if limit := t.cfg.MaxHistoryTokens; limit > 0 {
		used, i := 0, len(turns)
		for i > 0 {
			used += (len(turns[i-1].Input) + len(turns[i-1].Output) + 3) / 4
			if used > limit {
				break
			}
			i--
		}
		turns = turns[i:]
	}
	out := make([]protocol.Turn, 0, len(turns))
	for _, st := range turns {
		out = append(out, protocol.Turn{Input: st.Input, Output: st.Output})
	}
	return out
}

// commit appends the successful turn and its state, if the session is still the one it loaded.
func (t *turn) commit(ctx context.Context, current *run, revision string, input, output, state json.RawMessage) (int, string, string) {
	t.rec.Turns = append(t.rec.Turns, storedTurn{Input: input, Output: output, User: current.user,
		UserIssuer: current.userIssuer, Revision: revision, At: time.Now().UTC()})
	if n := len(t.rec.Turns) - t.cfg.MaxTurns; n > 0 {
		t.rec.Turns = t.rec.Turns[n:]
	}
	t.rec.Count++
	if state != nil {
		t.rec.State = state
	}
	err := t.store.save(ctx, t.id, t.rec, t.count, time.Duration(t.cfg.TTLSeconds)*time.Second)
	switch {
	case errors.Is(err, errTurnCount):
		return http.StatusPreconditionFailed, SessionConflict, "the session changed during the turn; it was not appended"
	case err != nil:
		return http.StatusServiceUnavailable, SessionStoreUnavailable, "the session store did not answer; the turn was not appended"
	}
	return 0, "", ""
}

// end gives the lock back; a turn that did not commit leaves the session unchanged.
func (t *turn) end() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.store.unlock(ctx, t.id, t.lock)
}

// ownSession authenticates a session API request and loads the caller's session, or answers the problem.
func (g *Gate) ownSession(w http.ResponseWriter, r *http.Request) (string, *sessionRecord) {
	subject, refused := g.authenticate(r)
	if refused != "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
		return "", nil
	}
	id := r.PathValue("id")
	notFound := func() (string, *sessionRecord) {
		protocol.WriteProblem(w, http.StatusNotFound, SessionNotFound, "no such session")
		return "", nil
	}
	if g.cfg.Sessions == nil || !sessionID.MatchString(id) {
		return notFound()
	}
	rec, err := g.cfg.Sessions.load(r.Context(), id)
	if err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, SessionStoreUnavailable, "the session store did not answer")
		return "", nil
	}
	if rec == nil {
		return notFound()
	}
	iface := interfaceOf(rec.Interface)
	cfg := g.cfg.SessionConfigs[iface]
	current := &run{}
	if cfg == nil || !slices.Contains(g.cfg.Callers[iface], subject) {
		return notFound()
	}
	if _, _, c, _ := g.admit(r, iface, subject, current); c != "" || rec.Owner != sessionOwner(cfg, subject, current) {
		return notFound()
	}
	return id, rec
}

// getSession answers GET /v1/sessions/{id}: the owner's turns and state.
func (g *Gate) getSession(w http.ResponseWriter, r *http.Request) {
	id, rec := g.ownSession(w, r)
	if rec == nil {
		return
	}
	type turnView struct {
		Input  json.RawMessage `json:"input"`
		Output json.RawMessage `json:"output"`
		At     time.Time       `json:"at"`
	}
	turns := make([]turnView, 0, len(rec.Turns))
	for _, t := range rec.Turns {
		turns = append(turns, turnView{Input: t.Input, Output: t.Output, At: t.At})
	}
	w.Header().Set("ETag", `"`+strconv.Itoa(rec.Count)+`"`)
	protocol.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "interface": rec.Interface, "turnCount": rec.Count,
		"turns": turns, "state": rec.State})
}

// deleteSession answers DELETE /v1/sessions/{id}: the owner deletes the session from the store.
func (g *Gate) deleteSession(w http.ResponseWriter, r *http.Request) {
	id, rec := g.ownSession(w, r)
	if rec == nil {
		return
	}
	if err := g.cfg.Sessions.delete(r.Context(), id); err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, SessionStoreUnavailable, "the session store did not answer")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
