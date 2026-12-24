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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestTriggerInput(t *testing.T) {
	at := time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)
	got, err := TriggerInput([]byte(`{"day":"${trigger.scheduledTime}","who":"${trigger.name + '!'}","keep":"$x","list":["${trigger.name}",1]}`),
		"nightly", at)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"day":"2026-12-24T06:00:00Z","keep":"$x","list":["nightly",1],"who":"nightly!"}`; string(got) != want {
		t.Errorf("got %s", got)
	}
	if got, _ := TriggerInput(nil, "nightly", at); string(got) != "{}" {
		t.Errorf("no input: %s", got)
	}
	if _, err := TriggerInput([]byte(`{"x":"${trigger.nope}"}`), "nightly", at); err == nil {
		t.Error("an unknown key must fail")
	}
	for raw, want := range map[string]bool{`{"a":"b"}`: false, `{"a":["${trigger.name}"]}`: true} {
		if found, err := CheckTriggerInput([]byte(raw)); err != nil || found != want {
			t.Errorf("%s: %v %v", raw, found, err)
		}
	}
	if _, err := CheckTriggerInput([]byte(`{"a":"${trigger.}"}`)); err == nil {
		t.Error("an invalid expression must fail")
	}
}

func TestScheduledTime(t *testing.T) {
	now := time.Date(2026, 12, 24, 6, 1, 2, 300, time.UTC)
	if got := ScheduledTime("nightly-29961000", now); !got.Equal(time.Unix(29961000*60, 0)) {
		t.Errorf("got %s", got)
	}
	if got := ScheduledTime("by-hand", now); !got.Equal(now.Truncate(time.Second)) {
		t.Errorf("got %s", got)
	}
}

func TestCall(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var keys, auth []string
	polls := 0
	final := `{"runId":"r1","status":"Succeeded"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		auth = append(auth, r.Header.Get("Authorization"))
		switch r.Method + " " + r.URL.Path {
		case "POST /v1/interfaces/report/v1":
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			if r.Header.Get("Prefer") != "respond-async" {
				http.Error(w, "sync", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"runId":"r1","status":"Accepted"}`))
		case "GET /v1/runs/r1":
			polls++
			if polls == 1 {
				_ = os.WriteFile(token, []byte("second"), 0o600) // the kubelet refreshed it
				_, _ = w.Write([]byte(`{"runId":"r1","status":"Running"}`))
				return
			}
			_, _ = w.Write([]byte(final))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	o := CallOptions{URL: srv.URL + "/v1/interfaces/report/v1", Input: json.RawMessage(`{"day":"${trigger.scheduledTime}"}`),
		Trigger: "nightly", Key: "uid-1", Scheduled: time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC), TokenFile: token,
		HTTP: srv.Client(), Poll: time.Millisecond}
	res, err := Call(t.Context(), o)
	if err != nil || res.RunID != "r1" || res.Status != "Succeeded" {
		t.Fatalf("got %+v %v", res, err)
	}
	if keys[0] != "uid-1/2026-12-24T06:00:00Z" || auth[0] != "Bearer first" || auth[len(auth)-1] != "Bearer second" {
		t.Errorf("keys %v auth %v", keys, auth)
	}

	// A retried Job sends the same key; a failed run is reported with its error.
	final = `{"runId":"r1","status":"Failed","error":{"code":"ModelUnavailable","detail":"down"}}`
	res, err = Call(t.Context(), o)
	if err != nil || res.Status != "Failed" || res.Error.Code != "ModelUnavailable" || keys[1] != keys[0] {
		t.Errorf("got %+v %v %v", res, err, keys)
	}
	o.URL = srv.URL + "/v1/interfaces/missing/v1"
	if _, err := Call(t.Context(), o); err == nil {
		t.Error("a refused call must fail")
	}
}
