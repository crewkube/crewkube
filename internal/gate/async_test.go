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
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/test/fakemodel"
)

// memStore is a RunStore in memory with the API server's conditional writes: a write that names a
// resource version applies only to that version.
type memStore struct {
	mu      sync.Mutex
	runs    map[string]*crewkubev1alpha1.AgentRun
	version int
	created int64
	changed chan struct{} // closed and replaced on every write, for Watch
}

func newMemStore() *memStore {
	return &memStore{runs: map[string]*crewkubev1alpha1.AgentRun{}, changed: make(chan struct{})}
}

func (s *memStore) bump(r *crewkubev1alpha1.AgentRun) {
	s.version++
	r.ResourceVersion = fmt.Sprint(s.version)
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *memStore) Watch(ctx context.Context, name, rv string, changed func(*crewkubev1alpha1.AgentRun) bool) (bool, error) {
	for {
		s.mu.Lock()
		r, ok := s.runs[name]
		wait := s.changed
		var c *crewkubev1alpha1.AgentRun
		if ok && r.ResourceVersion != rv {
			c, rv = r.DeepCopy(), r.ResourceVersion
		}
		s.mu.Unlock()
		switch {
		case !ok:
			return true, nil
		case c != nil && changed(c):
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-wait:
		}
	}
}

func (s *memStore) Create(_ context.Context, run *crewkubev1alpha1.AgentRun) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runs[run.Name]; ok {
		return errRunConflict
	}
	c := run.DeepCopy()
	s.created++
	c.CreationTimestamp = metav1.NewTime(time.Unix(0, s.created))
	c.Status = crewkubev1alpha1.AgentRunStatus{}
	s.bump(c)
	s.runs[c.Name] = c
	return nil
}

func (s *memStore) Get(_ context.Context, name string) (*crewkubev1alpha1.AgentRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[name]
	if !ok {
		return nil, errRunNotFound
	}
	return r.DeepCopy(), nil
}

// List understands the selectors the gate sends: key, key=value, and key in (a,b).
func (s *memStore) List(_ context.Context, selector string) ([]RunMeta, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []RunMeta
	for _, r := range s.runs {
		if matches(r.Labels, selector) {
			out = append(out, RunMeta{Name: r.Name, ResourceVersion: r.ResourceVersion,
				Created: r.CreationTimestamp.UnixNano(), Labels: maps.Clone(r.Labels)})
		}
	}
	return out, nil
}

func matches(labels map[string]string, selector string) bool {
	for len(selector) > 0 {
		var term string
		if i := strings.Index(selector, " in ("); i >= 0 && !strings.Contains(selector[:i], ",") {
			end := strings.Index(selector, ")")
			term, selector = selector[:end+1], strings.TrimPrefix(selector[end+1:], ",")
			key, values, _ := strings.Cut(term, " in (")
			found := false
			for v := range strings.SplitSeq(strings.TrimSuffix(values, ")"), ",") {
				found = found || labels[key] == v
			}
			if !found {
				return false
			}
			continue
		}
		term, selector, _ = strings.Cut(selector, ",")
		key, value, hasValue := strings.Cut(term, "=")
		if got, ok := labels[key]; !ok || hasValue && got != value {
			return false
		}
	}
	return true
}

func (s *memStore) SetPhase(_ context.Context, name, rv string, phase crewkubev1alpha1.RunPhase, ann map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[name]
	switch {
	case !ok:
		return errRunNotFound
	case rv != "" && rv != r.ResourceVersion:
		return errRunConflict
	}
	r.Labels[RunLabelPhase] = string(phase)
	if r.Annotations == nil {
		r.Annotations = map[string]string{}
	}
	maps.Copy(r.Annotations, ann)
	s.bump(r)
	return nil
}

func (s *memStore) PatchStatus(_ context.Context, name string, status map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[name]
	if !ok {
		return errRunNotFound
	}
	// A JSON merge patch of the status, as the API server applies it.
	current, _ := json.Marshal(r.Status)
	var merged map[string]any
	_ = json.Unmarshal(current, &merged)
	if merged == nil {
		merged = map[string]any{}
	}
	patch, _ := json.Marshal(status)
	var p map[string]any
	_ = json.Unmarshal(patch, &p)
	merged = applyMergePatch(merged, p)
	b, _ := json.Marshal(merged)
	r.Status = crewkubev1alpha1.AgentRunStatus{}
	if err := json.Unmarshal(b, &r.Status); err != nil {
		return err
	}
	s.bump(r)
	return nil
}

func (s *memStore) RequestCancel(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.runs[name]
	if !ok {
		return errRunNotFound
	}
	r.Spec.CancelRequested = true
	s.bump(r)
	return nil
}

// asyncCall sends an async call and answers the status, the run ID, and the response.
func asyncCall(t *testing.T, e *env, bearer string, headers map[string]string) (int, string, *http.Response) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/interfaces/ask/v1", strings.NewReader(`{"prompt":"x"}`))
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Prefer", "respond-async")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var ref runRef
	_ = json.NewDecoder(resp.Body).Decode(&ref)
	_ = resp.Body.Close()
	return resp.StatusCode, ref.RunID, resp
}

// getRunView reads a run as bearer; status 0 means the answer was not 200.
func getRunView(t *testing.T, e *env, bearer, id string) (int, runView) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.public.URL+"/v1/runs/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var v runView
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &v)
	return resp.StatusCode, v
}

func waitPhase(t *testing.T, e *env, bearer, id string, want crewkubev1alpha1.RunPhase) runView {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		_, v := getRunView(t, e, bearer, id)
		if v.Status == want {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s: status %s, want %s (%+v)", id, v.Status, want, v)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func work(t *testing.T, g *Gate) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go g.Work(ctx)
}

// TestAsyncRun runs against the in-memory store (the API server's behaviour) and, with make test-postgres,
// the PostgreSQL run store.
func TestAsyncRun(t *testing.T) {
	t.Run("memory", func(t *testing.T) { testAsyncRun(t, newMemStore()) })
	t.Run("postgresql", func(t *testing.T) {
		store, err := NewPostgresRunStore(t.Context(), testPostgres(t, "async-test"), "async-test", "pod-a")
		if err != nil {
			t.Fatal(err)
		}
		testAsyncRun(t, store)
	})
}

func testAsyncRun(t *testing.T, store RunStore) {
	e := newEnv(t, options{runs: store, pod: "pod-a"}, fakemodel.Reply{Text: "done"})
	tok := token(t, e.key, nil)
	status, id, resp := asyncCall(t, e, tok, map[string]string{"Idempotency-Key": "k1"})
	if status != http.StatusAccepted || id == "" || resp.Header.Get("Location") != "/v1/runs/"+id ||
		resp.Header.Get("Crewkube-Run-Id") != id {
		t.Fatalf("accept: %d %q %v", status, id, resp.Header)
	}
	if got := waitPhase(t, e, tok, id, crewkubev1alpha1.RunAccepted); got.Interface != "ask" {
		t.Errorf("queued run: %+v", got)
	}
	work(t, e.gate)
	v := waitPhase(t, e, tok, id, crewkubev1alpha1.RunSucceeded)
	if !strings.Contains(string(v.Output), "done") || v.CompletionTime == nil || len(v.Timeline) != 2 {
		t.Errorf("finished run: %+v", v)
	}
	if r, _ := store.Get(context.Background(), id); r.Status.Pod != "pod-a" || r.Annotations[RunAnnotationPod] != "pod-a" {
		t.Errorf("claimed by: %q %v", r.Status.Pod, r.Annotations)
	}
	if r, _ := store.Get(context.Background(), id); r.Status.ServedModel != agentConfig().Model.Name {
		t.Errorf("the run records the model that answered: %q", r.Status.ServedModel)
	}

	// A CloudEvent is an async run without Prefer; its redelivery (same source and id) returns the same run.
	event := map[string]string{"Prefer": "", "Ce-Specversion": "1.0", "Ce-Source": "/alerts", "Ce-Id": "e1", "Ce-Type": "alert"}
	status, first, _ := asyncCall(t, e, tok, event)
	if status != http.StatusAccepted || first == "" || first == id {
		t.Errorf("event: %d %s", status, first)
	}
	if status, again, _ := asyncCall(t, e, tok, event); status != 202 || again != first {
		t.Errorf("redelivered event: %d %s, want %s", status, again, first)
	}
	event["Ce-Id"] = "e2"
	if _, next, _ := asyncCall(t, e, tok, event); next == first {
		t.Error("another event must be another run")
	}

	// The same key returns the same run; another caller neither sees nor reuses it.
	if status, again, _ := asyncCall(t, e, tok, map[string]string{"Idempotency-Key": "k1"}); status != 202 || again != id {
		t.Errorf("idempotent call: %d %s", status, again)
	}
	other := token(t, e.key, func(c *jwt.Claims) { c.Subject = "system:serviceaccount:shop:other" })
	if status, _ := getRunView(t, e, other, id); status != http.StatusNotFound {
		t.Errorf("another caller's run: %d", status)
	}
	if status, _ := getRunView(t, e, tok, "missing"); status != http.StatusNotFound {
		t.Errorf("unknown run: %d", status)
	}

	// The list holds the caller's runs, newest first, without payloads; another caller's list is empty.
	listRuns := func(bearer string) []runView {
		req, _ := http.NewRequest(http.MethodGet, e.public.URL+"/v1/runs", nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		var out struct{ Runs []runView }
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("list: %d %v", resp.StatusCode, err)
		}
		return out.Runs
	}
	mine := listRuns(tok)
	if len(mine) != 3 || mine[len(mine)-1].RunID != id || mine[len(mine)-1].Output != nil ||
		mine[len(mine)-1].Status != crewkubev1alpha1.RunSucceeded {
		t.Errorf("own runs: %+v", mine)
	}
	if theirs := listRuns(other); len(theirs) != 0 {
		t.Errorf("another caller lists %+v", theirs)
	}
}

func TestAsyncClaimRace(t *testing.T) {
	store := newMemStore()
	var executions atomic.Int64
	runner := fakeRunner(t, goodDescriptor, func(w http.ResponseWriter, r *http.Request) {
		executions.Add(1)
		output(`{"text":"ok"}`)(w, r)
	})
	a := newEnv(t, options{runs: store, pod: "pod-a", runnerURL: runner})
	b := newEnv(t, options{runs: store, pod: "pod-b", runnerURL: runner, concurrency: 2})
	tok := token(t, a.key, nil)
	ids := make([]string, 0, 12)
	for range 12 {
		_, id, _ := asyncCall(t, a, tok, nil)
		ids = append(ids, id)
	}
	work(t, a.gate)
	work(t, b.gate)
	for _, id := range ids {
		waitPhase(t, a, tok, id, crewkubev1alpha1.RunSucceeded)
	}
	if executions.Load() != 12 {
		t.Errorf("12 runs executed %d times", executions.Load())
	}
	pods := map[string]int{}
	for _, id := range ids {
		r, _ := store.Get(context.Background(), id)
		pods[r.Status.Pod]++
	}
	if pods["pod-a"]+pods["pod-b"] != 12 {
		t.Errorf("claimed by %v", pods)
	}
}

func TestAsyncCancel(t *testing.T) {
	store := newMemStore()
	e := newEnv(t, options{runs: store, pod: "pod-a"}, fakemodel.Reply{Text: "late", Delay: time.Minute})
	tok := token(t, e.key, nil)
	cancelRun := func(id string) int {
		req, _ := http.NewRequest(http.MethodPost, e.public.URL+"/v1/runs/"+id+":cancel", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	// Queued: cancelled at once.
	_, queued, _ := asyncCall(t, e, tok, nil)
	if cancelRun(queued) != http.StatusAccepted {
		t.Error("cancel a queued run")
	}
	waitPhase(t, e, tok, queued, crewkubev1alpha1.RunCancelled)

	// Running: the replica that runs it stops the runner.
	_, running, _ := asyncCall(t, e, tok, nil)
	work(t, e.gate)
	waitPhase(t, e, tok, running, crewkubev1alpha1.RunRunning)
	start := time.Now()
	cancelRun(running)
	if v := waitPhase(t, e, tok, running, crewkubev1alpha1.RunCancelled); v.Error == nil || time.Since(start) > 5*time.Second {
		t.Errorf("cancelled run: %+v after %s", v, time.Since(start))
	}
}

func TestAsyncInterruptedAndBounded(t *testing.T) {
	store := newMemStore()
	ctx := context.Background()
	// A run this Pod claimed before the gate restarted.
	_ = store.Create(ctx, &crewkubev1alpha1.AgentRun{Name: "old", Labels: map[string]string{
		crewkubev1alpha1.RunLabelAgent: "support", RunLabelPhase: "Accepted"}, Spec: crewkubev1alpha1.AgentRunSpec{Agent: "support"}})
	_ = store.SetPhase(ctx, "old", "", crewkubev1alpha1.RunRunning, map[string]string{RunAnnotationPod: "pod-a"})
	e := newEnv(t, options{runs: store, pod: "pod-a"})
	e.gate.interruptOwn(ctx, "restarted")
	if r, _ := store.Get(ctx, "old"); r.Labels[RunLabelPhase] != "Interrupted" || r.Status.Error.Code != "Interrupted" {
		t.Errorf("run of a restarted gate: %v %+v", r.Labels, r.Status)
	}

	for i := range maxQueuedRuns {
		_ = store.Create(ctx, &crewkubev1alpha1.AgentRun{Name: fmt.Sprint("q", i),
			Labels: map[string]string{crewkubev1alpha1.RunLabelAgent: "support", RunLabelPhase: "Accepted"}})
	}
	status, _, resp := asyncCall(t, e, token(t, e.key, nil), nil)
	if status != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Errorf("full queue: %d", status)
	}
}

func TestAsyncToolCallsInTimeline(t *testing.T) {
	p := &peer{status: http.StatusOK, body: `{"status":"shipped"}`}
	srv := httptest.NewServer(p)
	t.Cleanup(srv.Close)
	store := newMemStore()
	e := newEnv(t, options{runs: store, pod: "pod-a", tools: []Tool{lookupTool(t, srv.URL)}},
		fakemodel.Reply{ToolCalls: []fakemodel.ToolCall{{ID: "c1", Name: "lookupOrder", Arguments: `{"orderId":"4711"}`}}},
		fakemodel.Reply{Text: "It shipped."})
	tok := token(t, e.key, nil)
	_, id, _ := asyncCall(t, e, tok, nil)
	work(t, e.gate)
	v := waitPhase(t, e, tok, id, crewkubev1alpha1.RunSucceeded)
	var tools []crewkubev1alpha1.TimelineEntry
	for _, entry := range v.Timeline {
		if entry.Tool != "" {
			tools = append(tools, entry)
		}
	}
	if len(tools) != 1 || tools[0].Tool != "lookupOrder" || tools[0].Status != 200 || tools[0].IdempotencyKey != id+"-1" {
		t.Errorf("timeline: %+v", v.Timeline)
	}
	if b, _ := json.Marshal(v.Timeline); strings.Contains(string(b), "4711") {
		t.Error("the timeline must not hold payloads")
	}
}

func TestAsyncRunRequeuedWhenTheRunnerIsGone(t *testing.T) {
	store := newMemStore()
	e := newEnv(t, options{runs: store, pod: "pod-a"})
	ctx := context.Background()
	_ = store.Create(ctx, &crewkubev1alpha1.AgentRun{Name: "r1", Labels: map[string]string{
		crewkubev1alpha1.RunLabelAgent: "support", RunLabelPhase: "Accepted"},
		Spec: crewkubev1alpha1.AgentRunSpec{Agent: "support", Interface: "ask", Version: "v1", Caller: caller,
			Input: apiextensionsv1.JSON{Raw: []byte(`{"prompt":"x"}`)}}})
	_ = store.SetPhase(ctx, "r1", "", crewkubev1alpha1.RunRunning, map[string]string{RunAnnotationPod: "pod-a"})
	e.gate.cfg.RunnerURL = "http://127.0.0.1:1" // nothing listens: the runner never sees the run
	if !e.gate.slot() {
		t.Fatal("no slot")
	}
	e.gate.runAsync(ctx, "r1")
	if r, _ := store.Get(ctx, "r1"); r.Labels[RunLabelPhase] != "Accepted" || r.Status.Phase != crewkubev1alpha1.RunAccepted {
		t.Errorf("a run the runner never saw goes back to the queue: %v %s", r.Labels, r.Status.Phase)
	}
	if e.gate.claim(ctx) {
		t.Error("a gate whose runner is not ready claims nothing")
	}
}

// runEventsCall opens a run's event stream as bearer; it returns once the headers arrived.
func runEventsCall(t *testing.T, e *env, bearer, id, lastEventID string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, e.public.URL+"/v1/runs/"+id+"/events", nil)
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "text/event-stream")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestRunEvents(t *testing.T) {
	store := newMemStore()
	e := newEnv(t, options{runs: store, pod: "pod-a"}, fakemodel.Reply{Text: "done"})
	tok := token(t, e.key, nil)
	_, id, _ := asyncCall(t, e, tok, nil)

	// The stream opens while the run is queued and follows it to its end.
	resp := runEventsCall(t, e, tok, id, "")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("events: %d %v", resp.StatusCode, resp.Header)
	}
	work(t, e.gate)
	b, _ := io.ReadAll(resp.Body)
	body := string(b)
	for _, want := range []string{"event: timeline\nid: 1\ndata: {", `"phase":"Running"`, "event: timeline\nid: 2\n",
		`"phase":"Succeeded"`, "event: result\ndata: {\"runId\":\"" + id + "\",\"status\":\"Succeeded\""} {
		if !strings.Contains(body, want) {
			t.Errorf("events lack %q: %s", want, body)
		}
	}
	if !strings.Contains(body[strings.Index(body, "event: result"):], `"output":{"text":"done"}`) {
		t.Errorf("result: %s", body)
	}

	// Last-Event-ID continues after the entry it names.
	b, _ = io.ReadAll(runEventsCall(t, e, tok, id, "1").Body)
	if body := string(b); strings.Contains(body, "id: 1\n") || !strings.HasPrefix(body, "event: timeline\nid: 2\n") ||
		!strings.Contains(body, "event: result") {
		t.Errorf("resumed: %s", body)
	}
	other := token(t, e.key, func(c *jwt.Claims) { c.Subject = "system:serviceaccount:shop:other" })
	if resp := runEventsCall(t, e, other, id, ""); resp.StatusCode != http.StatusNotFound {
		t.Errorf("another caller's run: %d", resp.StatusCode)
	}
}

// countingStore counts status writes.
type countingStore struct {
	*memStore
	writes atomic.Int32
}

func (s *countingStore) PatchStatus(ctx context.Context, name string, status map[string]any) error {
	s.writes.Add(1)
	return s.memStore.PatchStatus(ctx, name, status)
}

func TestTimelineWritesAreBatched(t *testing.T) {
	defer func(d time.Duration) { timelineInterval = d }(timelineInterval)
	timelineInterval = 200 * time.Millisecond
	store := &countingStore{memStore: newMemStore()}
	if err := store.Create(t.Context(), &crewkubev1alpha1.AgentRun{Name: "r1", Labels: map[string]string{}}); err != nil {
		t.Fatal(err)
	}
	g := &Gate{cfg: Config{Runs: store}}
	current := &run{id: "r1", stored: &asyncRun{name: "r1"}}
	ctx := t.Context()
	_ = current.stored.write(ctx, store, &crewkubev1alpha1.TimelineEntry{Phase: crewkubev1alpha1.RunRunning}, map[string]any{})
	for i := range 5 {
		g.recordToolCall(ctx, current, crewkubev1alpha1.TimelineEntry{Tool: fmt.Sprint("t", i)})
	}
	if n := store.writes.Load(); n != 1 {
		t.Fatalf("tool calls right after a write must wait for the interval: %d writes", n)
	}
	deadline := time.Now().Add(2 * time.Second)
	for store.writes.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	r, _ := store.Get(ctx, "r1")
	if n := store.writes.Load(); n != 2 || len(r.Status.Timeline) != 6 {
		t.Fatalf("one delayed write with every tool call: %d writes, %d entries", n, len(r.Status.Timeline))
	}

	// A result is written at once and carries tool calls still waiting; the delayed write is dropped.
	g.recordToolCall(ctx, current, crewkubev1alpha1.TimelineEntry{Tool: "late"})
	_ = current.stored.write(ctx, store, &crewkubev1alpha1.TimelineEntry{Phase: crewkubev1alpha1.RunSucceeded}, map[string]any{})
	time.Sleep(2 * timelineInterval)
	r, _ = store.Get(ctx, "r1")
	if n := store.writes.Load(); n != 3 || len(r.Status.Timeline) != 8 || r.Status.Timeline[7].Phase != crewkubev1alpha1.RunSucceeded {
		t.Fatalf("result write: %d writes, timeline %+v", n, r.Status.Timeline)
	}
}
