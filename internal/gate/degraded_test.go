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
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type report struct {
	dependency string
	failing    bool
	detail     string
}

type reports chan report

func (r reports) Report(_ context.Context, dependency string, failing bool, detail string, _ time.Time) {
	r <- report{dependency, failing, detail}
}

func next(t *testing.T, r reports) report {
	t.Helper()
	select {
	case got := <-r:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("no report")
		return report{}
	}
}

func TestDependenciesReportChangesOnly(t *testing.T) {
	r := make(reports, 10)
	d := NewDependencies(r)
	d.Observe("model/local", "")
	d.Observe("model/local", "HTTP 503")
	if got := next(t, r); got != (report{"model/local", true, "HTTP 503"}) {
		t.Errorf("got %+v, want the failure", got)
	}
	d.Observe("model/local", "HTTP 502")
	d.Observe("model/local", "")
	if got := next(t, r); got.failing {
		t.Errorf("got %+v, want the recovery", got)
	}
	select {
	case got := <-r:
		t.Errorf("reported %+v without a change of state", got)
	case <-time.After(50 * time.Millisecond):
	}
	var none *Dependencies
	none.Observe("model/local", "HTTP 503") // a gate without a reporter ignores outcomes
}

func TestDependenciesRepeatWhileFailing(t *testing.T) {
	r := make(reports, 10)
	d := NewDependencies(r)
	d.every = 10 * time.Millisecond
	d.Observe("model/local", "down")
	next(t, r)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go d.Run(ctx)
	if got := next(t, r); got != (report{"model/local", true, "down"}) {
		t.Errorf("got %+v, want the failure again", got)
	}
}

func TestEventReporter(t *testing.T) {
	var got map[string]any
	var path, auth string
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(http.StatusCreated)
	}))
	defer api.Close()
	dir := t.TempDir()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw})
	if err := os.WriteFile(filepath.Join(dir, "ca.crt"), ca, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte("gate-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := NewEventReporter(api.URL, filepath.Join(dir, "ca.crt"), filepath.Join(dir, "token"), "demo", "hello", "hello-abc", "d1")
	if err != nil {
		t.Fatal(err)
	}
	e.Report(t.Context(), "model/local", true, "HTTP 503", time.Now())

	if path != "/apis/events.k8s.io/v1/namespaces/demo/events" || auth != "Bearer gate-token" {
		t.Fatalf("posted to %s with %q", path, auth)
	}
	meta, _ := got["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)
	annotations, _ := meta["annotations"].(map[string]any)
	regarding, _ := got["regarding"].(map[string]any)
	if got["reason"] != ReasonDepFailing || got["type"] != "Warning" || got["reportingInstance"] != "hello-abc" ||
		labels[EventLabelAgent] != "hello" || labels[EventLabelDigest] != "d1" ||
		annotations[EventAnnotationDep] != "model/local" || regarding["kind"] != "Agent" || regarding["name"] != "hello" ||
		got["note"] != "model/local is failing: HTTP 503" {
		t.Errorf("event: %v", got)
	}
	if _, err := time.Parse(time.RFC3339Nano, got["eventTime"].(string)); err != nil {
		t.Errorf("eventTime: %v", err)
	}
}
