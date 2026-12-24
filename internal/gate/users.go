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
	"crypto"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/crewkube/crewkube/internal/protocol"
)

// userTokenHeader carries the end user's OIDC token for verified user contexts (0001 §7.3).
const userTokenHeader = "Crewkube-User-Token"

// UserIssuer is an OIDC issuer the cluster trusts for user tokens (Helm values, 0001 §14.2 D4), with
// the keys the operator read from it.
type UserIssuer struct {
	Issuer   string `json:"issuer"`
	Audience string `json:"audience"`
	// UsernameClaim is the claim that holds the username; default sub.
	UsernameClaim string          `json:"usernameClaim,omitempty"`
	Keys          json.RawMessage `json:"keys,omitempty"`
}

// signingAlgs are the algorithms a user token may be signed with.
var signingAlgs = []jose.SignatureAlgorithm{jose.RS256, jose.RS384, jose.RS512, jose.ES256, jose.ES384, jose.ES512,
	jose.PS256, jose.PS384, jose.PS512, jose.EdDSA}

// UserIssuers verifies user tokens against the trusted issuers in a file the operator keeps current;
// it reads the file again when it changes, so rotated keys apply without a restart.
type UserIssuers struct {
	file      string
	mu        sync.Mutex
	modified  time.Time
	verifiers map[string]issuerVerifier
}

type issuerVerifier struct {
	verifier *oidc.IDTokenVerifier
	claim    string
}

// NewUserIssuers verifies against the issuers in file; a missing file trusts no issuer.
func NewUserIssuers(file string) *UserIssuers { return &UserIssuers{file: file} }

func (u *UserIssuers) load() (map[string]issuerVerifier, error) {
	info, err := os.Stat(u.file)
	if err != nil {
		return nil, errors.New("no issuer of user tokens is trusted")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if info.ModTime().Equal(u.modified) && u.verifiers != nil {
		return u.verifiers, nil
	}
	raw, err := os.ReadFile(u.file)
	if err != nil {
		return nil, err
	}
	var issuers []UserIssuer
	if err := json.Unmarshal(raw, &issuers); err != nil {
		return nil, fmt.Errorf("the trusted issuers cannot be read: %w", err)
	}
	verifiers := map[string]issuerVerifier{}
	for _, is := range issuers {
		var set jose.JSONWebKeySet
		_ = json.Unmarshal(is.Keys, &set)
		var keys []crypto.PublicKey
		for _, k := range set.Keys {
			if k.Use != "enc" && k.Valid() {
				keys = append(keys, k.Key)
			}
		}
		claim := is.UsernameClaim
		if claim == "" {
			claim = "sub"
		}
		verifiers[is.Issuer] = issuerVerifier{claim: claim, verifier: oidc.NewVerifier(is.Issuer,
			&oidc.StaticKeySet{PublicKeys: keys},
			&oidc.Config{ClientID: is.Audience, SupportedSigningAlgs: algNames()})}
	}
	u.verifiers, u.modified = verifiers, info.ModTime()
	return verifiers, nil
}

func algNames() []string {
	out := make([]string, len(signingAlgs))
	for i, a := range signingAlgs {
		out[i] = string(a)
	}
	return out
}

// verify checks a user token's signature, issuer, audience, and expiry, and answers its username and issuer.
func (u *UserIssuers) verify(ctx context.Context, raw string) (string, string, error) {
	verifiers, err := u.load()
	if err != nil {
		return "", "", err
	}
	parsed, err := jwt.ParseSigned(raw, signingAlgs)
	if err != nil {
		return "", "", errors.New("the user token is not a signed JWT")
	}
	var unverified jwt.Claims
	if err := parsed.UnsafeClaimsWithoutVerification(&unverified); err != nil {
		return "", "", errors.New("the user token has no claims")
	}
	v, ok := verifiers[unverified.Issuer]
	if !ok {
		return "", "", fmt.Errorf("the user token's issuer %q is not trusted", unverified.Issuer)
	}
	token, err := v.verifier.Verify(ctx, raw)
	if err != nil {
		return "", "", fmt.Errorf("the user token is not valid: %w", err)
	}
	var claims map[string]any
	if err := token.Claims(&claims); err != nil {
		return "", "", err
	}
	username, _ := claims[v.claim].(string)
	if username == "" {
		return "", "", fmt.Errorf("the user token has no %s", v.claim)
	}
	return username, token.Issuer, nil
}

// requestUser is the user context of a request: from a verified user token when it carries one, else
// the headers as sent. A token that cannot be verified, or that contradicts the headers, is refused.
func (g *Gate) requestUser(r *http.Request) (user, issuer, token string, status int, code, detail string) {
	user, issuer, token = r.Header.Get(userHeader), r.Header.Get(userIssuerHeader), r.Header.Get(userTokenHeader)
	if token == "" {
		return user, issuer, "", 0, "", ""
	}
	if g.cfg.UserIssuers == nil {
		return "", "", "", http.StatusUnauthorized, protocol.Unauthenticated, "no issuer of user tokens is trusted"
	}
	name, iss, err := g.cfg.UserIssuers.verify(r.Context(), token)
	if err != nil {
		return "", "", "", http.StatusUnauthorized, protocol.Unauthenticated, err.Error()
	}
	verified := url.PathEscape(name)
	if sent, err := url.PathUnescape(user); user != "" && (err != nil || sent != name) || issuer != "" && issuer != iss {
		return "", "", "", http.StatusBadRequest, protocol.InvalidInput, "the user context headers contradict the user token"
	}
	return verified, iss, token, 0, "", ""
}
