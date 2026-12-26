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
	"context"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// TestProbePostgres runs against the database of make test-postgres, as its owner: it creates the roles
// and schemas a database owner would, and checks what the probe accepts.
func TestProbePostgres(t *testing.T) {
	raw := os.Getenv("CREWKUBE_TEST_POSTGRES_URL")
	if raw == "" {
		t.Skip("CREWKUBE_TEST_POSTGRES_URL is not set; run make test-postgres")
	}
	ctx := t.Context()
	owner, err := pgx.Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = owner.Close(context.Background()) }()
	exec := func(sql string) {
		t.Helper()
		if _, err := owner.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, sql := range []string{
		`DROP SCHEMA IF EXISTS crewkube_probe_a CASCADE`, `DROP SCHEMA IF EXISTS crewkube_probe_b CASCADE`,
		`DROP ROLE IF EXISTS probe_a`,
		`CREATE ROLE probe_a LOGIN PASSWORD 'probe-a-test'`,
		`CREATE SCHEMA crewkube_probe_b`,
	} {
		exec(sql)
	}
	u, _ := url.Parse(raw)
	u.User = nil // the probe takes user and password from the StateStore, as the operator does
	store := &crewkubev1alpha1.StateStore{Namespace: "probe-a", Spec: crewkubev1alpha1.StateStoreSpec{
		Type: crewkubev1alpha1.StateStorePostgreSQL, URL: u.String(), Username: "probe_a"}}
	probe := func(password string) string {
		reason, msg, _ := ProbePostgres(ctx, store, password)
		t.Log(reason, msg)
		return reason
	}

	if got := probe("wrong"); got != "StoreAccessDenied" {
		t.Errorf("wrong password: %s", got)
	}
	if got := probe("probe-a-test"); got != "StoreAccessDenied" {
		t.Errorf("no schema yet: %s", got)
	}
	exec(`CREATE SCHEMA crewkube_probe_a`)
	if got := probe("probe-a-test"); got != "StoreAccessDenied" {
		t.Errorf("schema without grants: %s", got)
	}
	exec(`GRANT USAGE, CREATE ON SCHEMA crewkube_probe_a TO probe_a`)
	if got := probe("probe-a-test"); got != "" {
		t.Errorf("isolated role refused: %s", got)
	}
	// make test-postgres installs pgvector in public, which every role may use.
	if _, _, vector := ProbePostgres(ctx, store, "probe-a-test"); !vector {
		t.Error("pgvector installed, but the store cannot hold vectors")
	}
	exec(`GRANT USAGE ON SCHEMA crewkube_probe_b TO probe_a`)
	if got := probe("probe-a-test"); got != "StoreNotIsolated" {
		t.Errorf("role reaching another namespace: %s", got)
	}
	exec(`REVOKE USAGE ON SCHEMA crewkube_probe_b FROM probe_a`)
	exec(`GRANT CREATE ON DATABASE ` + pgx.Identifier{owner.Config().Database}.Sanitize() + ` TO probe_a`)
	if got := probe("probe-a-test"); got != "StoreNotIsolated" {
		t.Errorf("role creating schemas: %s", got)
	}
	exec(`REVOKE CREATE ON DATABASE ` + pgx.Identifier{owner.Config().Database}.Sanitize() + ` FROM probe_a`)
	exec(`GRANT pg_read_all_data TO probe_a`)
	if got := probe("probe-a-test"); got != "StoreNotIsolated" {
		t.Errorf("role reading all data: %s", got)
	}
}
