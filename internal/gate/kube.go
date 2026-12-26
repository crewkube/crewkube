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
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// KubernetesVerifier verifies ServiceAccount tokens locally with the API server's issuer keys
// (decision 8): it reads the issuer from the API server's discovery document once and fetches
// the keys from its JWKS endpoint, again only when a token names an unknown key.
// The gate authenticates to the API server with its own projected token in tokenFile.
func KubernetesVerifier(ctx context.Context, apiURL, caFile, tokenFile, audience string) (*oidc.IDTokenVerifier, error) {
	client, err := apiClient(caFile, tokenFile)
	if err != nil {
		return nil, err
	}
	ctx = oidc.ClientContext(ctx, client)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL+"/.well-known/openid-configuration", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("issuer discovery: %s", resp.Status)
	}
	var discovery struct {
		Issuer string `json:"issuer"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&discovery); err != nil || discovery.Issuer == "" {
		return nil, fmt.Errorf("issuer discovery: no issuer in the answer")
	}

	// The keys come from the in-cluster address, not the discovery document's jwks_uri,
	// which names the API server's external address.
	keys := oidc.NewRemoteKeySet(ctx, apiURL+"/openid/v1/jwks")
	return oidc.NewVerifier(discovery.Issuer, keys, &oidc.Config{
		ClientID:             audience,
		SkipClientIDCheck:    audience == "", // the caller checks the audience itself
		SupportedSigningAlgs: []string{oidc.RS256, oidc.ES256},
	}), nil
}

// apiClient talks to the API server with the cluster CA and the token in tokenFile.
func apiClient(caFile, tokenFile string) (*http.Client, error) {
	ca, err := os.ReadFile(caFile)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("no certificates in %s", caFile)
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: &tokenTransport{
		file: tokenFile,
		base: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
	}}, nil
}

// tokenTransport adds the token in file to every request, read each time because the kubelet rotates it.
type tokenTransport struct {
	file string
	base http.RoundTripper
}

func (t *tokenTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	token, err := os.ReadFile(t.file)
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))
	return t.base.RoundTrip(r)
}

// TokenReviewVerifier verifies caller tokens with the API server's TokenReview, the fallback for
// clusters whose issuer keys Pods cannot read (0001 §14.1 decision 8). It needs one permission: create
// tokenreviews. A valid result is reused for ten seconds, so not every call costs a request.
type TokenReviewVerifier struct {
	apiURL, audience string
	client           *http.Client

	mu    sync.Mutex
	valid map[[32]byte]reviewed
}

type reviewed struct {
	subject string
	until   time.Time
}

// reviewTTL is how long a reviewed token counts as valid without asking again.
const reviewTTL = 10 * time.Second

// NewTokenReviewVerifier returns a verifier that asks the API server at apiURL, as the gate.
func NewTokenReviewVerifier(apiURL, caFile, tokenFile, audience string) (*TokenReviewVerifier, error) {
	client, err := apiClient(caFile, tokenFile)
	if err != nil {
		return nil, err
	}
	return &TokenReviewVerifier{apiURL: apiURL, audience: audience, client: client, valid: map[[32]byte]reviewed{}}, nil
}

// Verify returns the token's subject if the API server authenticates it for the audience.
func (v *TokenReviewVerifier) Verify(ctx context.Context, raw string) (*oidc.IDToken, error) {
	key, now := sha256.Sum256([]byte(raw)), time.Now()
	v.mu.Lock()
	r, ok := v.valid[key]
	v.mu.Unlock()
	if ok && now.Before(r.until) {
		return &oidc.IDToken{Subject: r.subject, Audience: []string{v.audience}}, nil
	}

	body, _ := json.Marshal(map[string]any{
		fieldAPIVersion: "authentication.k8s.io/v1", fieldKind: "TokenReview",
		"spec": map[string]any{"token": raw, "audiences": []string{v.audience}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		v.apiURL+"/apis/authentication.k8s.io/v1/tokenreviews", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := v.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("token review: %s", resp.Status)
	}
	var review struct {
		Status struct {
			Authenticated bool     `json:"authenticated"`
			Audiences     []string `json:"audiences"`
			User          struct {
				Username string `json:"username"`
			} `json:"user"`
		} `json:"status"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&review); err != nil {
		return nil, err
	}
	if !review.Status.Authenticated || !slices.Contains(review.Status.Audiences, v.audience) {
		return nil, errors.New("token review: not authenticated for this audience")
	}
	v.mu.Lock()
	if len(v.valid) > 10000 { // bounded: forget everything rather than grow without limit
		clear(v.valid)
	}
	v.valid[key] = reviewed{subject: review.Status.User.Username, until: now.Add(reviewTTL)}
	v.mu.Unlock()
	return &oidc.IDToken{Subject: review.Status.User.Username, Audience: []string{v.audience}}, nil
}

// The type keys of an object sent to the API server.
const (
	fieldAPIVersion = "apiVersion"
	fieldKind       = "kind"
)

// Event labels and annotations the operator reads for the Degraded condition (0001 §8).
const (
	EventLabelAgent      = "crewkube.com/agent"
	EventLabelDigest     = "crewkube.com/config-digest"
	EventAnnotationDep   = "crewkube.com/dependency"
	ReasonDepFailing     = "DependencyFailing"
	ReasonDepRecovered   = "DependencyRecovered"
	eventReportingSource = "crewkube.com/gate"
)

// EventReporter reports dependency states as Kubernetes Events (events.k8s.io/v1) on the gate's
// Agent. It needs one permission in the agent's namespace: create events.
type EventReporter struct {
	apiURL, namespace, agent, pod, digest string
	client                                *http.Client
}

// NewEventReporter returns a reporter for the Agent namespace/agent, as the Pod pod of the
// configuration digest, talking to the API server at apiURL as the gate.
func NewEventReporter(apiURL, caFile, tokenFile, namespace, agent, pod, digest string) (*EventReporter, error) {
	client, err := apiClient(caFile, tokenFile)
	if err != nil {
		return nil, err
	}
	return &EventReporter{apiURL: apiURL, namespace: namespace, agent: agent, pod: pod, digest: digest, client: client}, nil
}

// Report creates one Event. A failure to report is logged, never passed on: Degraded only informs.
func (e *EventReporter) Report(ctx context.Context, dependency string, failing bool, detail string, at time.Time) {
	reason, typ, note := ReasonDepRecovered, "Normal", dependency+" recovered"
	if failing {
		reason, typ, note = ReasonDepFailing, "Warning", dependency+" is failing: "+detail
	}
	body, _ := json.Marshal(map[string]any{
		fieldAPIVersion: "events.k8s.io/v1", fieldKind: "Event",
		"metadata": map[string]any{
			"generateName": e.agent + "-",
			"labels":       map[string]string{EventLabelAgent: e.agent, EventLabelDigest: e.digest},
			"annotations":  map[string]string{EventAnnotationDep: dependency},
		},
		"eventTime":           at.UTC().Format("2006-01-02T15:04:05.000000Z07:00"),
		"reportingController": eventReportingSource, "reportingInstance": e.pod,
		"action": "Call", "reason": reason, "type": typ, "note": truncate(note, 1024),
		"regarding": map[string]string{fieldAPIVersion: "crewkube.com/v1alpha1", fieldKind: "Agent",
			"namespace": e.namespace, "name": e.agent},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		e.apiURL+"/apis/events.k8s.io/v1/namespaces/"+e.namespace+"/events", bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			err = errors.New(resp.Status)
		}
	}
	if err != nil {
		slog.Warn("cannot report a dependency state", "dependency", dependency, "error", err)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// SwitchingVerifier verifies with a fallback until local verification becomes available, then
// switches to it for good: a gate started while the issuer keys were unreachable recovers without
// a restart.
type SwitchingVerifier struct {
	current atomic.Pointer[Verifier]
}

// NewSwitchingVerifier verifies with fallback and calls local every interval until it succeeds.
func NewSwitchingVerifier(ctx context.Context, fallback Verifier, interval time.Duration,
	local func(context.Context) (Verifier, error)) *SwitchingVerifier {
	s := &SwitchingVerifier{}
	s.current.Store(&fallback)
	go func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			if v, err := local(ctx); err == nil {
				s.current.Store(&v)
				slog.Info("issuer keys available again, verifying caller tokens locally")
				return
			}
		}
	}()
	return s
}

// Verify verifies with the current verifier.
func (s *SwitchingVerifier) Verify(ctx context.Context, raw string) (*oidc.IDToken, error) {
	return (*s.current.Load()).Verify(ctx, raw)
}
