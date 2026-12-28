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
	"slices"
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
	// Name lets allowedCallers[].issuer admit the issuer's tokens as callers (0001 §7.3, V7).
	Name     string `json:"name,omitempty"`
	Issuer   string `json:"issuer"`
	Audience string `json:"audience"`
	// UsernameClaim is the claim that holds the username; default sub.
	UsernameClaim string `json:"usernameClaim,omitempty"`
	// GroupsClaim is the claim that holds the user's groups, for allowedCallers[].issuer.groups; default groups.
	GroupsClaim string          `json:"groupsClaim,omitempty"`
	Keys        json.RawMessage `json:"keys,omitempty"`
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
	verifier    *oidc.IDTokenVerifier
	keys        oidc.KeySet
	issuer      string
	name        string
	claim       string
	groupsClaim string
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
		groups := is.GroupsClaim
		if groups == "" {
			groups = "groups"
		}
		keySet := &oidc.StaticKeySet{PublicKeys: keys}
		verifiers[is.Issuer] = issuerVerifier{claim: claim, keys: keySet, issuer: is.Issuer, name: is.Name, groupsClaim: groups,
			verifier: oidc.NewVerifier(is.Issuer, keySet, &oidc.Config{ClientID: is.Audience, SupportedSigningAlgs: algNames()})}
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
	v, err := u.verifierOf(raw)
	if err != nil {
		return "", "", err
	}
	username, _, issuer, err := v.check(ctx, v.verifier, raw)
	return username, issuer, err
}

// verifierOf is the trusted issuer that a token names, before its signature is checked.
func (u *UserIssuers) verifierOf(raw string) (issuerVerifier, error) {
	verifiers, err := u.load()
	if err != nil {
		return issuerVerifier{}, err
	}
	parsed, err := jwt.ParseSigned(raw, signingAlgs)
	if err != nil {
		return issuerVerifier{}, errors.New("the user token is not a signed JWT")
	}
	var unverified jwt.Claims
	if err := parsed.UnsafeClaimsWithoutVerification(&unverified); err != nil {
		return issuerVerifier{}, errors.New("the user token has no claims")
	}
	v, ok := verifiers[unverified.Issuer]
	if !ok {
		return issuerVerifier{}, fmt.Errorf("the user token's issuer %q is not trusted", unverified.Issuer)
	}
	return v, nil
}

// check verifies a token with verifier and answers its username, groups, and issuer.
func (v issuerVerifier) check(ctx context.Context, verifier *oidc.IDTokenVerifier, raw string) (string, []string, string, error) {
	token, err := verifier.Verify(ctx, raw)
	if err != nil {
		return "", nil, "", fmt.Errorf("the user token is not valid: %w", err)
	}
	var claims map[string]any
	if err := token.Claims(&claims); err != nil {
		return "", nil, "", err
	}
	username, _ := claims[v.claim].(string)
	if username == "" {
		return "", nil, "", fmt.Errorf("the user token has no %s", v.claim)
	}
	var groups []string
	if list, ok := claims[v.groupsClaim].([]any); ok {
		for _, g := range list {
			if s, ok := g.(string); ok {
				groups = append(groups, s)
			}
		}
	}
	return username, groups, token.Issuer, nil
}

// issuerCaller is a caller that came with a token of a named issuer instead of a ServiceAccount token.
type issuerCaller struct {
	name, username, issuer string
	groups                 []string
}

// subject is the caller's identity, as runs and sessions record their owner: issuer:<name>:<username>.
func (c *issuerCaller) subject() string { return issuerPrefix + c.name + ":" + c.username }

// issuerPrefix starts the subjects of issuer callers and the gate config's entries that admit them:
// issuer:<name> admits every user of the issuer, issuer:<name>#<group> the users in one group.
const issuerPrefix = "issuer:"

// verifyCaller checks a caller token of a named issuer, issued for audience (this agent).
func (u *UserIssuers) verifyCaller(ctx context.Context, raw, audience string) (*issuerCaller, error) {
	v, err := u.verifierOf(raw)
	if err != nil {
		return nil, err
	}
	if v.name == "" {
		return nil, errors.New("the token's issuer has no name, so no allowedCallers entry admits it")
	}
	verifier := oidc.NewVerifier(v.issuer, v.keys, &oidc.Config{ClientID: audience, SupportedSigningAlgs: algNames()})
	username, groups, issuer, err := v.check(ctx, verifier, raw)
	if err != nil {
		return nil, err
	}
	return &issuerCaller{name: v.name, username: username, issuer: issuer, groups: groups}, nil
}

// issuerURLs answers the issuer URLs of the named issuers, for the protected resource metadata.
func (u *UserIssuers) issuerURLs(names []string) []string {
	verifiers, err := u.load()
	if err != nil {
		return nil
	}
	urls := []string{}
	for issuer, v := range verifiers {
		if v.name != "" && slices.Contains(names, v.name) {
			urls = append(urls, issuer)
		}
	}
	slices.Sort(urls)
	return urls
}

// requestUser is the user context of a request: the caller itself when it came with an issuer's token,
// else from a verified user token when it carries one, else the headers as sent. A token that cannot
// be verified, or that contradicts the headers, is refused.
func (g *Gate) requestUser(r *http.Request) (user, issuer, token string, status int, code, detail string) {
	user, issuer, token = r.Header.Get(userHeader), r.Header.Get(userIssuerHeader), r.Header.Get(userTokenHeader)
	if c := g.issuerCaller(r); c != nil {
		// The caller's token proves the user; it is for this agent only, so it is not passed on to peers.
		verified := url.PathEscape(c.username)
		if sent, err := url.PathUnescape(user); token != "" || user != "" && (err != nil || sent != c.username) ||
			issuer != "" && issuer != c.issuer {
			return "", "", "", http.StatusBadRequest, protocol.InvalidInput, "the user context headers contradict the caller's token"
		}
		return verified, c.issuer, "", 0, "", ""
	}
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
