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

package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/test/fakeissuer"
)

func TestUserIssuersRefresh(t *testing.T) {
	handler := http.NotFoundHandler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	defer srv.Close()
	is, err := fakeissuer.New(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	u := &UserIssuers{HTTP: srv.Client(), Issuers: []gate.UserIssuer{{Issuer: srv.URL, Audience: "crewkube"}}}

	// Unreachable at first: nothing complete, no keys.
	u.refresh(t.Context())
	if u.ready() || strings.Contains(u.data, `"keys"`) {
		t.Fatalf("data %s", u.data)
	}
	handler = is.Handler()
	u.refresh(t.Context())
	var got []gate.UserIssuer
	if err := json.Unmarshal([]byte(u.data), &got); err != nil || !u.ready() || len(got) != 1 ||
		got[0].Audience != "crewkube" || !strings.Contains(string(got[0].Keys), `"kid":"test"`) {
		t.Fatalf("data %s", u.data)
	}
	// An issuer that fails later keeps the keys it had.
	handler = http.NotFoundHandler()
	u.refresh(t.Context())
	if u.ready() || !strings.Contains(u.data, `"kid":"test"`) {
		t.Errorf("data %s", u.data)
	}
	// A discovery document that names another issuer is refused.
	if _, err := (&UserIssuers{HTTP: srv.Client()}).keys(t.Context(), srv.URL+"/"); err == nil {
		t.Error("a mismatched issuer must fail")
	}
}

func TestUserIssuerKeysMounted(t *testing.T) {
	e, err := effectiveConfig(testAgent(), testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	c := testCluster
	c.userIssuers = true
	d := deployment(e, c)
	found := false
	for _, v := range d.Spec.Template.Spec.Volumes {
		if v.Projected == nil {
			continue
		}
		for _, s := range v.Projected.Sources {
			found = found || s.ConfigMap != nil && s.ConfigMap.Name == userIssuersName && *s.ConfigMap.Optional
		}
	}
	if !found {
		t.Error("the gate does not mount the user issuers")
	}
}
