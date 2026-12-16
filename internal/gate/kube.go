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
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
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
