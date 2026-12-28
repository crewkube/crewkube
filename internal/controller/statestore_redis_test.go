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
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/redis/go-redis/v9"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// TestProbeRedis runs against the Redis 8 of make test-redis as its default user: it creates the users an
// administrator would, and checks what the probe accepts (0001 §14.6 D11).
func TestProbeRedis(t *testing.T) {
	raw := os.Getenv("CREWKUBE_TEST_REDIS_URL")
	if raw == "" {
		t.Skip("CREWKUBE_TEST_REDIS_URL is not set; run make test-redis")
	}
	opts, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	admin := redis.NewClient(opts)
	defer func() { _ = admin.Close() }()
	ctx := t.Context()
	const base = "~crewkube:probe:* resetchannels -@all +@connection +@read +@write +@transaction -@dangerous -scan"
	user := func(name, acl string) {
		t.Helper()
		args := make([]any, 0, 16)
		args = append(args, "ACL", "SETUSER", name, "reset", "on", ">"+name+"-test")
		for f := range strings.FieldsSeq(acl) {
			args = append(args, f)
		}
		if err := admin.Do(ctx, args...).Err(); err != nil {
			t.Fatal(err)
		}
	}
	user("documented", base+" +@search -ft._list -ft.dictadd -ft.dictdel -ft.dictdump -ft.config")
	user("lists", base+" +@search")
	user("dicts", base+" +@search -ft._list")
	user("nosearch", base)

	u, _ := url.Parse(raw)
	u.User = nil // the probe takes user and password from the StateStore, as the operator does
	probe := func(name string, serves ...crewkubev1alpha1.StatePurpose) (string, bool) {
		store := &crewkubev1alpha1.StateStore{Namespace: "probe", Spec: crewkubev1alpha1.StateStoreSpec{
			Type: crewkubev1alpha1.StateStoreRedis, URL: u.String(), Username: name, Serves: serves}}
		reason, msg, vector := ProbeRedis(ctx, store, name+"-test")
		t.Log(name, reason, msg)
		return reason, vector
	}
	memory, sessions := crewkubev1alpha1.PurposeMemory, crewkubev1alpha1.PurposeSessions
	if reason, vector := probe("documented", sessions, memory); reason != "" || !vector {
		t.Errorf("the documented ACL: %q %v", reason, vector)
	}
	for _, name := range []string{"lists", "dicts"} {
		if reason, _ := probe(name, memory); reason != "StoreNotIsolated" {
			t.Errorf("%s: %q", name, reason)
		}
	}
	if reason, _ := probe("nosearch", memory); reason != "StoreAccessDenied" {
		t.Errorf("memory without +@search: %q", reason)
	}
	if reason, vector := probe("nosearch", sessions); reason != "" || vector {
		t.Errorf("sessions without +@search: %q %v", reason, vector)
	}
}
