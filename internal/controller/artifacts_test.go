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
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"k8s.io/apimachinery/pkg/api/resource"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/test/fakes3"
)

func TestProbeS3(t *testing.T) {
	s3 := fakes3.New("agents", map[string]string{"shop": "shop/", "wide": "", "prefix": "shop"})
	srv := httptest.NewServer(s3)
	defer srv.Close()
	store := func(key string) *crewkubev1alpha1.StateStore {
		return &crewkubev1alpha1.StateStore{Namespace: "shop", Spec: crewkubev1alpha1.StateStoreSpec{
			Type: crewkubev1alpha1.StateStoreS3, URL: srv.URL + "/agents", Username: key}}
	}
	for key, want := range map[string]string{"shop": "", "wide": reasonStoreNotIsolated,
		"prefix": reasonStoreNotIsolated, "unknown": reasonStoreAccessDenied} {
		if reason, msg, _ := ProbeS3(t.Context(), store(key), "secret"); reason != want {
			t.Errorf("access key %s: %q %s, want %q", key, reason, msg, want)
		}
	}
	if reason, _, _ := ProbeS3(t.Context(), &crewkubev1alpha1.StateStore{Namespace: "shop", Spec: crewkubev1alpha1.StateStoreSpec{
		Type: crewkubev1alpha1.StateStoreS3, URL: "http://127.0.0.1:1/agents", Username: "shop"}}, "secret"); reason != reasonStoreUnreachable {
		t.Errorf("unreachable: %q", reason)
	}

	// The check deletes the namespace's expired artifacts and keeps the others.
	c, bucket, err := gate.S3Client(srv.URL+"/agents", "wide", "secret")
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"shop/a/r1/old.txt", "shop/a/r2/new.txt", "other/a/r1/old.txt"} {
		if _, err := c.PutObject(t.Context(), bucket, key, strings.NewReader("x"), 1, minio.PutObjectOptions{}); err != nil {
			t.Fatal(err)
		}
		s3.Age(key, gate.ArtifactRetention+time.Hour)
	}
	s3.Age("shop/a/r2/new.txt", -gate.ArtifactRetention)
	if reason, msg, _ := ProbeS3(t.Context(), store("shop"), "secret"); reason != "" {
		t.Fatalf("%s %s", reason, msg)
	}
	if keys := s3.Keys(); slices.Contains(keys, "shop/a/r1/old.txt") || !slices.Contains(keys, "shop/a/r2/new.txt") ||
		!slices.Contains(keys, "other/a/r1/old.txt") {
		t.Errorf("after the sweep: %v", keys)
	}
}

func TestArtifactLimits(t *testing.T) {
	a := testAgent()
	a.Spec.Limits = &crewkubev1alpha1.Limits{MaxArtifactBytes: new(resource.MustParse("10Mi"))}
	e, err := effectiveConfig(a, testProvider(), &references{}, "r")
	if err != nil || e.gate.MaxArtifactBytes != 10<<20 {
		t.Fatalf("own limit: %v %d", err, e.gate.MaxArtifactBytes)
	}
	low := testPolicy("low", func(s *crewkubev1alpha1.AgentPolicySpec) {
		s.Limits = &crewkubev1alpha1.LimitsRule{Enforcement: crewkubev1alpha1.EnforcementSoft, MaxArtifactBytes: new(resource.MustParse("1Mi"))}
	})
	high := testPolicy("high", func(s *crewkubev1alpha1.AgentPolicySpec) {
		s.Limits = &crewkubev1alpha1.LimitsRule{Enforcement: crewkubev1alpha1.EnforcementHard, MaxArtifactBytes: new(resource.MustParse("1Gi"))}
	})
	res := e.evaluatePolicies(a, []crewkubev1alpha1.AgentPolicy{high, low}, &references{})
	if res.file.MaxArtifactBytes != 1<<20 || !slices.Equal(res.violations, []string{"AgentPolicy low: limits rule, spec.limits.maxArtifactBytes"}) {
		t.Errorf("ceiling %d, violations %q", res.file.MaxArtifactBytes, res.violations)
	}

	a.Spec.Limits.MaxArtifactBytes = new(resource.MustParse("0"))
	var invalid *invalidSpec
	if _, err := effectiveConfig(a, testProvider(), &references{}, "r"); !errors.As(err, &invalid) || invalid.reason != "InvalidLimits" {
		t.Errorf("a zero limit: %v", err)
	}
	a.Spec.Limits = nil
	if _, err := effectiveConfig(a, testProvider(), &references{artifactsClaimed: true}, "r"); !errors.As(err, &invalid) ||
		invalid.reason != gate.ArtifactStoreUnavailable {
		t.Errorf("a claimed store that is not ready: %v", err)
	}
	ready := &crewkubev1alpha1.StateStore{Spec: crewkubev1alpha1.StateStoreSpec{Type: crewkubev1alpha1.StateStoreS3,
		URL: "https://s3.example.com/agents", Username: "AK", PresignedURLs: true,
		CredentialRef: crewkubev1alpha1.SecretKeyRef{Name: "s3", Key: "secret"}}}
	e, err = effectiveConfig(a, testProvider(), &references{artifactsClaimed: true, artifactStore: ready}, "r")
	if err != nil || e.gate.ArtifactStore == nil || e.gate.ArtifactStore.URL != ready.Spec.URL || !e.gate.PresignArtifacts ||
		e.toolSecrets[artifactsFile].Name != "s3" {
		t.Errorf("a ready store: %v %+v", err, e.gate.ArtifactStore)
	}
}
