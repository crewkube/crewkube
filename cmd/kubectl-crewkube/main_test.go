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

package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestParse(t *testing.T) {
	o, err := parse(strings.Fields("call support ask/v1 --caller web -f in.json -n shop"), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if o.agent != "support" || o.iface != "ask" || o.version != "v1" || o.caller != "web" || o.input != "in.json" ||
		o.namespace != "shop" {
		t.Errorf("%+v", o)
	}
	o, err = parse(strings.Fields("--caller web call support ask/v1"), io.Discard)
	if err != nil || o.input != "-" {
		t.Errorf("flags first, standard input by default: %+v %v", o, err)
	}
	o, err = parse(strings.Fields("catalog --application shop -n shop"), io.Discard)
	if err != nil || o.command != commandCatalog || o.application != "shop" {
		t.Errorf("catalog: %+v %v", o, err)
	}
	o, err = parse(strings.Fields("runs support --caller web"), io.Discard)
	if err != nil || o.command != commandRuns || o.agent != "support" || o.caller != "web" {
		t.Errorf("runs: %+v %v", o, err)
	}
	o, err = parse(strings.Fields("user erase --username alice --issuer https://idp.example.com -n shop"), io.Discard)
	if err != nil || o.command != commandUser+" erase" || o.username != "alice" || o.issuer != "https://idp.example.com" ||
		o.timeout != 11*time.Minute {
		t.Errorf("user erase: %+v %v", o, err)
	}
	o, err = parse(strings.Fields("user export --username alice --timeout 1m"), io.Discard)
	if err != nil || o.command != commandUser+" export" || o.timeout != time.Minute {
		t.Errorf("user export: %+v %v", o, err)
	}
	for _, bad := range []string{"", "call support", "runs support", "runs --caller web",
		"user erase", "user delete --username a",
		"get support ask/v1 --caller web", "call support ask --caller web", "call support ask/v1",
		"call support ask/v1 --nope", "catalog shop"} {
		if _, err := parse(strings.Fields(bad), io.Discard); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

func TestParseDashboard(t *testing.T) {
	o, err := parse(strings.Fields("dashboard --port 8800 -n shop"), io.Discard)
	if err != nil || o.command != commandDashboard || o.port != 8800 || o.namespace != "shop" {
		t.Errorf("dashboard: %+v %v", o, err)
	}
	if _, err := parse(strings.Fields("dashboard shop"), io.Discard); err == nil {
		t.Error("dashboard with an argument: accepted")
	}
}

func TestParseKnowledge(t *testing.T) {
	o, err := parse(strings.Fields("knowledge import support faq --caller sync -f faq.jsonl"), io.Discard)
	if err != nil || o.command != commandKnowledge+" import" || o.agent != "support" || o.knowledge != "faq" ||
		o.input != "faq.jsonl" {
		t.Errorf("knowledge import: %+v %v", o, err)
	}
	for _, bad := range []string{"knowledge import support faq", "knowledge import faq --caller sync", "knowledge"} {
		if _, err := parse(strings.Fields(bad), io.Discard); err == nil {
			t.Errorf("%q: accepted", bad)
		}
	}
}

// TestServesOurVersion: a cluster on another CrewKube API version is refused with both versions named.
func TestServesOurVersion(t *testing.T) {
	group := func(versions ...string) *metav1.APIGroupList {
		g := metav1.APIGroup{Name: "crewkube.com"}
		for _, v := range versions {
			g.Versions = append(g.Versions, metav1.GroupVersionForDiscovery{GroupVersion: "crewkube.com/" + v, Version: v})
		}
		return &metav1.APIGroupList{Groups: []metav1.APIGroup{{Name: "apps"}, g}}
	}
	if err := servesOurVersion(group("v1beta1")); err != nil {
		t.Error(err)
	}
	if err := servesOurVersion(&metav1.APIGroupList{}); err != nil {
		t.Errorf("without CrewKube the command's own request reports it: %v", err)
	}
	err := servesOurVersion(group("v1alpha1"))
	if err == nil || !strings.Contains(err.Error(), "crewkube.com/v1alpha1") ||
		!strings.Contains(err.Error(), "crewkube.com/v1beta1") {
		t.Errorf("another version: %v", err)
	}
}

func TestPrintCatalog(t *testing.T) {
	entry := `{"info":{"title":"support","version":"1"},"servers":[{"url":"http://support.shop.svc"}],` +
		`"paths":{"/v1/interfaces/ask/v1":{"post":{"operationId":"ask_v1"}}},"components":{"schemas":{}}}`
	var out bytes.Buffer
	if err := printCatalog("shop", map[string][]byte{"support": []byte(entry)}, "", &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, `"/support/v1/interfaces/ask/v1"`) || !strings.Contains(s, `"support_ask_v1"`) {
		t.Errorf("catalog: %s", out.String())
	}
	if err := printCatalog("shop", map[string][]byte{"bad": []byte("{")}, "", io.Discard); err == nil {
		t.Error("a broken entry was printed")
	}
}

func TestRunUsage(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"-h"}, nil, io.Discard, &stderr); code != 0 || !strings.Contains(stderr.String(), "--caller") {
		t.Errorf("help: %d %s", code, stderr.String())
	}
	if code := run([]string{"call"}, nil, io.Discard, io.Discard); code != 2 {
		t.Errorf("bad arguments: %d", code)
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	if code := run(strings.Fields("call a ask/v1 --caller web -f "+missing), nil, io.Discard, io.Discard); code != 1 {
		t.Errorf("unreadable input: %d", code)
	}
}

func TestReadInput(t *testing.T) {
	f := filepath.Join(t.TempDir(), "in.json")
	if err := os.WriteFile(f, []byte(`{"a":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := readInput(f, nil); err != nil || string(b) != `{"a":1}` {
		t.Errorf("file: %s %v", b, err)
	}
	if b, err := readInput("-", strings.NewReader(`{"b":2}`)); err != nil || string(b) != `{"b":2}` {
		t.Errorf("stdin: %s %v", b, err)
	}
}

func TestReadyPod(t *testing.T) {
	pod := func(name string, phase corev1.PodPhase, ready corev1.ConditionStatus, deleting bool) corev1.Pod {
		p := corev1.Pod{Name: name, Status: corev1.PodStatus{Phase: phase,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: ready}}}}
		if deleting {
			p.DeletionTimestamp = &metav1.Time{}
		}
		return p
	}
	pods := []corev1.Pod{
		pod("pending", corev1.PodPending, corev1.ConditionFalse, false),
		pod("unready", corev1.PodRunning, corev1.ConditionFalse, false),
		pod("leaving", corev1.PodRunning, corev1.ConditionTrue, true),
		pod("good", corev1.PodRunning, corev1.ConditionTrue, false),
	}
	if got := readyPod(pods); got != "good" {
		t.Errorf("got %q", got)
	}
	if got := readyPod(pods[:3]); got != "" {
		t.Errorf("none ready: %q", got)
	}
}

func TestInvoke(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/interfaces/ask/v1" || r.Header.Get("Authorization") != "Bearer tok" ||
			string(body) != `{"prompt":"hi"}` {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"Forbidden"}`))
			return
		}
		_, _ = w.Write([]byte(`{"text":"hello"}`))
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := invoke(context.Background(), srv.URL, "tok", "ask", "v1", []byte(`{"prompt":"hi"}`), &out); err != nil ||
		out.String() != "{\"text\":\"hello\"}\n" {
		t.Errorf("%q %v", out.String(), err)
	}
	err := invoke(context.Background(), srv.URL, "other", "ask", "v1", nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "Forbidden") {
		t.Errorf("an error status with its problem: %v", err)
	}
}

func TestPostRecords(t *testing.T) {
	var got, contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, contentType = r.Method+" "+r.URL.Path+" "+string(b), r.Header.Get("Content-Type")
		if strings.Contains(string(b), "bad") {
			http.Error(w, `{"code":"InvalidInput"}`, http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{"created":1,"updated":0}`)
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := postRecords(t.Context(), srv.URL, "t", "faq", []byte(`{"key":"a","text":"x"}`), &out); err != nil ||
		out.String() != `{"created":1,"updated":0}`+"\n" {
		t.Fatalf("%q %v", out.String(), err)
	}
	if got != `POST /v1/knowledge/faq/records {"key":"a","text":"x"}` || contentType != "application/x-ndjson" {
		t.Errorf("request %q %q", got, contentType)
	}
	err := postRecords(t.Context(), srv.URL, "t", "faq", []byte("bad"), &out)
	if err == nil || !strings.Contains(err.Error(), "InvalidInput") {
		t.Errorf("a refused import: %v", err)
	}
}
