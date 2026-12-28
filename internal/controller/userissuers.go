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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

const (
	// userIssuersName is the ConfigMap with the trusted issuers and their keys in every agent namespace.
	userIssuersName = "crewkube-user-issuers"
	// userIssuersFile is where the gate finds it, in its credentials volume.
	userIssuersFile = "user-issuers.json"
	issuersRefresh  = 10 * time.Minute
	issuersRetry    = 30 * time.Second // while an issuer's keys could not be read
)

// UserIssuers keeps the keys of the OIDC issuers the cluster trusts for user tokens (0001 §7.3, D4).
// Agent Pods never reach outside the cluster, so the operator reads each issuer's keys and writes
// them, with the issuers, to a ConfigMap in every namespace with Agents; gates read it as it changes.
type UserIssuers struct {
	Client  client.Client
	Issuers []gate.UserIssuer // as configured, without keys
	HTTP    *http.Client

	mu       sync.Mutex
	data     string // the ConfigMap's content, once read
	complete bool   // every issuer's keys were read
}

// names lists the issuers with a name, which allowedCallers[].issuer may name; none without issuers.
func (u *UserIssuers) names() []string {
	if u == nil {
		return nil
	}
	var names []string
	for _, is := range u.Issuers {
		if is.Name != "" {
			names = append(names, is.Name)
		}
	}
	return names
}

// Start reads the keys now and then every 10 minutes, or every 30 s while one failed, and writes them
// to every namespace with Agents.
func (u *UserIssuers) Start(ctx context.Context) error {
	for {
		u.refresh(ctx)
		if err := u.applyAll(ctx); err != nil {
			logf.FromContext(ctx).Error(err, "Writing the user issuers failed")
		}
		wait := issuersRefresh
		if !u.ready() {
			wait = issuersRetry
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

func (u *UserIssuers) ready() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.complete
}

// refresh reads every issuer's keys; an issuer whose keys cannot be read keeps the keys it had.
func (u *UserIssuers) refresh(ctx context.Context) {
	u.mu.Lock()
	var previous []gate.UserIssuer
	_ = json.Unmarshal([]byte(u.data), &previous)
	u.mu.Unlock()
	out := make([]gate.UserIssuer, 0, len(u.Issuers))
	complete := true
	for _, is := range u.Issuers {
		keys, err := u.keys(ctx, is.Issuer)
		if err != nil {
			logf.FromContext(ctx).Error(err, "Reading an issuer's keys failed", "issuer", is.Issuer)
			complete = false
			if i := slices.IndexFunc(previous, func(p gate.UserIssuer) bool { return p.Issuer == is.Issuer }); i >= 0 {
				keys = previous[i].Keys
			}
		}
		is.Keys = keys
		out = append(out, is)
	}
	b, _ := json.Marshal(out)
	u.mu.Lock()
	u.data, u.complete = string(b), complete
	u.mu.Unlock()
}

// keys reads an issuer's key set through its discovery document.
func (u *UserIssuers) keys(ctx context.Context, issuer string) (json.RawMessage, error) {
	var discovery struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := u.getJSON(ctx, strings.TrimSuffix(issuer, "/")+"/.well-known/openid-configuration", &discovery); err != nil {
		return nil, err
	}
	if discovery.Issuer != issuer {
		return nil, fmt.Errorf("the discovery document names issuer %q", discovery.Issuer)
	}
	var keys json.RawMessage
	return keys, u.getJSON(ctx, discovery.JWKSURI, &keys)
}

func (u *UserIssuers) getJSON(ctx context.Context, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := u.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", url, resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// applyAll writes the ConfigMap to every namespace that has an Agent.
func (u *UserIssuers) applyAll(ctx context.Context) error {
	var agents crewkubev1alpha1.AgentList
	if err := u.Client.List(ctx, &agents); err != nil {
		return err
	}
	namespaces := map[string]bool{}
	for _, a := range agents.Items {
		namespaces[a.Namespace] = true
	}
	for ns := range namespaces {
		if err := u.Apply(ctx, ns); err != nil {
			return err
		}
	}
	return nil
}

// Apply writes the issuers known so far to the namespace; the Agent reconciler calls it for a new namespace.
func (u *UserIssuers) Apply(ctx context.Context, namespace string) error {
	u.mu.Lock()
	data := u.data
	u.mu.Unlock()
	if data == "" {
		return nil // nothing read yet: Start writes it once it has
	}
	return applyObject(ctx, u.Client, &corev1.ConfigMap{
		APIVersion: "v1", Kind: "ConfigMap",
		Name: userIssuersName, Namespace: namespace,
		Data: map[string]string{"issuers.json": data},
	})
}

// userIssuerKeys gives the gate the namespace's trusted issuers, when the cluster has any. The
// ConfigMap is optional, so a Pod starts before the operator first wrote it, and it changes in place.
func userIssuerKeys(c cluster) []corev1.VolumeProjection {
	if !c.userIssuers {
		return nil
	}
	return []corev1.VolumeProjection{{ConfigMap: &corev1.ConfigMapProjection{
		Name: userIssuersName, Optional: new(true),
		Items: []corev1.KeyToPath{{Key: "issuers.json", Path: userIssuersFile}},
	}}}
}
