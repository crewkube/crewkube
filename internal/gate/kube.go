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
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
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
		"apiVersion": "authentication.k8s.io/v1", "kind": "TokenReview",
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
