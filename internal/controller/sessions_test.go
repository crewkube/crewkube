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
	"errors"
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

func sessionAgent() *crewkubev1alpha1.Agent {
	a := testAgent()
	a.Spec.Callers = nil
	a.Spec.Interfaces = []crewkubev1alpha1.Interface{{Name: "chat", Version: "v1",
		InputSchema:    apiextensionsv1.JSON{Raw: []byte(`{"type":"object"}`)},
		OutputSchema:   &apiextensionsv1.JSON{Raw: []byte(`{"type":"object"}`)},
		AllowedCallers: []crewkubev1alpha1.Caller{{ServiceAccount: "frontend"}},
		Session: &crewkubev1alpha1.Session{MaxTurns: new(int32(10)), Owner: crewkubev1alpha1.SessionOwnerCaller,
			StateSchema: &apiextensionsv1.JSON{Raw: []byte(`{"type":"object"}`)}}}}
	return a
}

func TestSessionsNeedAStore(t *testing.T) {
	_, err := effectiveConfig(sessionAgent(), testProvider(), nil, "r")
	var invalid *invalidSpec
	if !errors.As(err, &invalid) || invalid.reason != "SessionStoreUnavailable" {
		t.Fatalf("without a store: %v", err)
	}

	store := &crewkubev1alpha1.StateStore{Name: "sessions", Namespace: "shop", Spec: crewkubev1alpha1.StateStoreSpec{
		URL: "redis://redis.data.svc:6379", Username: "crewkube-shop",
		CredentialRef: crewkubev1alpha1.SecretKeyRef{Name: "redis", Key: "password"}}}
	e, err := effectiveConfig(sessionAgent(), testProvider(), &references{sessionStore: store}, "r")
	if err != nil {
		t.Fatal(err)
	}
	want := gate.SessionConfig{TTLSeconds: 86400, MaxTurns: 10, Owner: "caller"}
	if got := e.gate.Sessions["chat/v1"]; got == nil || *got != want {
		t.Errorf("sessions %+v, want %+v", got, want)
	}
	if s := e.gate.SessionStore; s == nil || s.URL != store.Spec.URL || s.Username != "crewkube-shop" ||
		!strings.HasSuffix(s.PasswordFile, sessionStoreFile) {
		t.Errorf("store %+v", s)
	}
	if ref := e.toolSecrets[sessionStoreFile]; ref.Name != "redis" || ref.Key != "password" {
		t.Errorf("the gate does not mount the store's password: %+v", ref)
	}
	if s := e.agent.Interfaces[0].Session; s == nil || string(s.StateSchema) != `{"type":"object"}` {
		t.Errorf("the runner does not get the session: %+v", s)
	}
	if d := destinations(e, ""); !strings.Contains(d[len(d)-1].url, "redis.data.svc") {
		t.Errorf("no egress to the store: %+v", d)
	}
}
