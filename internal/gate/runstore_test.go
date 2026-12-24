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
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

func TestKubeRunStoreWatch(t *testing.T) {
	var query string
	answer := ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	s := &kubeRunStore{client: srv.Client(), base: srv.URL + "/agentruns"}
	var seen []string
	collect := func(r *crewkubev1alpha1.AgentRun) bool {
		seen = append(seen, r.ResourceVersion)
		return r.Spec.CancelRequested
	}
	event := func(kind, rv string, cancel bool) string {
		c := "false"
		if cancel {
			c = "true"
		}
		return `{"type":"` + kind + `","object":{"metadata":{"name":"r1","resourceVersion":"` + rv + `"},"spec":{"cancelRequested":` + c + `}}}` + "\n"
	}

	answer = event("MODIFIED", "6", false) + event("MODIFIED", "7", false)
	if done, err := s.Watch(t.Context(), "r1", "5", collect); done || err != nil || len(seen) != 2 {
		t.Errorf("a watch that ends: %v %v %v", done, err, seen)
	}
	if query != "fieldSelector=metadata.name%3Dr1&resourceVersion=5&timeoutSeconds=300&watch=1" {
		t.Errorf("query %s", query)
	}
	answer = event("MODIFIED", "8", true) + event("MODIFIED", "9", false)
	if done, err := s.Watch(t.Context(), "r1", "7", collect); !done || err != nil || seen[len(seen)-1] != "8" {
		t.Errorf("done at a cancel: %v %v %v", done, err, seen)
	}
	answer = `{"type":"DELETED","object":{}}` + "\n"
	if done, err := s.Watch(t.Context(), "r1", "9", collect); !done || err != nil {
		t.Errorf("a deleted run: %v %v", done, err)
	}
	answer = `{"type":"ERROR","object":{}}` + "\n"
	if _, err := s.Watch(t.Context(), "r1", "1", collect); err == nil {
		t.Error("a watch error must fail")
	}
}
