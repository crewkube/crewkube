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
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/crewkube/crewkube/internal/gate"
)

// An agent Pod may connect only to what its Agent declares (0001 §7.1): the cluster DNS, the API
// server, and the Pods behind its model, its tools, its OCI skill registries, and the trace
// collector. A NetworkPolicy applies to the whole Pod, so these rules also bound a custom runner.

// destination is one address an agent Pod connects to.
type destination struct {
	url string
	// pods selects the destination's Pods directly, for addresses whose Pods CrewKube labels itself:
	// peer agents and the model gateway. Otherwise the URL's Service is looked up.
	pods map[string]string
}

// destinations lists the addresses of an effective configuration and of the cluster's collector.
func destinations(e *effective, otlpEndpoint string) []destination {
	var out []destination
	if e.viaGateway {
		out = append(out, destination{url: e.gate.ModelURL, pods: gatewayLabels()})
	} else {
		out = append(out, destination{url: e.gate.ModelURL})
	}
	for _, em := range e.embeddings() {
		if em.TokenFile != "" {
			out = append(out, destination{url: em.URL, pods: gatewayLabels()})
		} else {
			out = append(out, destination{url: em.URL})
		}
	}
	for _, t := range e.gate.Tools {
		switch {
		case t.Peer:
			out = append(out, destination{url: t.URL, pods: map[string]string{labelAgent: peerName(t.URL)}})
		case peerName(t.URL) == egressName:
			out = append(out, destination{url: t.URL, pods: egressLabels()})
		default:
			out = append(out, destination{url: t.URL})
		}
	}
	guards := maps.Clone(e.gate.Guards)
	if e.policy != nil {
		guards = gate.MergeGuards(guards, e.policy.file.Guards)
	}
	for _, key := range slices.Sorted(maps.Keys(guards)) {
		u := guards[key].URL
		out = append(out, destination{url: u, pods: map[string]string{labelAgent: peerName(u)}})
	}
	if s := e.gate.SessionStore; s != nil {
		out = append(out, destination{url: s.URL})
	}
	if s := e.gate.RunStore; s != nil {
		out = append(out, destination{url: s.URL})
	}
	if s := e.gate.MemoryStore; s != nil {
		out = append(out, destination{url: s.URL})
	}
	if s := e.gate.ArtifactStore; s != nil {
		out = append(out, destination{url: s.URL})
	}
	for _, s := range e.ociSkills {
		out = append(out, destination{url: "oci://" + s.Reference})
	}
	if otlpEndpoint != "" {
		out = append(out, destination{url: otlpEndpoint})
	}
	return out
}

// peerName is the agent a peer tool's URL addresses: http://<agent>.<namespace>.svc/...
func peerName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	name, _, _ := strings.Cut(u.Hostname(), ".")
	return name
}

// serviceOf names the Service a URL addresses inside the cluster: a single-label host is a Service
// of the given namespace; <service>.<namespace>, with or without .svc or .svc.<cluster domain>, one of
// that namespace. Other hosts, and IP addresses, name no Service.
func serviceOf(raw, namespace string) (types.NamespacedName, bool) {
	u, err := url.Parse(raw)
	if err != nil {
		return types.NamespacedName{}, false
	}
	host := u.Hostname()
	if host == "" || net.ParseIP(host) != nil {
		return types.NamespacedName{}, false
	}
	host = strings.TrimSuffix(strings.TrimSuffix(host, "."+ClusterDomain), ".svc")
	labels := strings.Split(host, ".")
	switch len(labels) {
	case 1:
		return types.NamespacedName{Namespace: namespace, Name: labels[0]}, true
	case 2:
		return types.NamespacedName{Namespace: labels[1], Name: labels[0]}, true
	}
	return types.NamespacedName{}, false
}

// egressPeers resolves the destinations to the Pods a NetworkPolicy admits, sorted and without
// duplicates so that an unchanged Agent renders an unchanged policy. A Service that does not exist,
// or has no selector, gives no peer: its endpoints are no Pods a NetworkPolicy can name.
// shortcut: Services are read at reconcile; a changed selector of a Service in another namespace or
// behind a ToolProvider reaches the policy at the Agent's next reconcile; watch them when that matters.
func egressPeers(ctx context.Context, r client.Reader, namespace, kedaNamespace string,
	dests []destination) ([]networkingv1.NetworkPolicyPeer, error) {
	var peers []networkingv1.NetworkPolicyPeer
	seen := map[string]bool{}
	add := func(ns string, pods map[string]string) {
		key := ns + "/" + labelsKey(pods)
		if seen[key] {
			return
		}
		seen[key] = true
		peer := networkingv1.NetworkPolicyPeer{PodSelector: &metav1.LabelSelector{MatchLabels: pods}}
		if ns != namespace {
			peer.NamespaceSelector = &metav1.LabelSelector{MatchLabels: map[string]string{namespaceLabel: ns}}
		}
		peers = append(peers, peer)
	}
	for _, d := range dests {
		name, ok := serviceOf(d.url, namespace)
		if !ok {
			continue
		}
		if d.pods != nil {
			add(name.Namespace, d.pods)
			// A peer agent in mode OnDemand is reached through the HTTP add-on's interceptor.
			if pods, err := interceptorOf(ctx, r, name.Namespace, d.pods[labelAgent], kedaNamespace); err != nil {
				return nil, err
			} else if pods != nil {
				add(kedaNamespace, pods)
			}
			continue
		}
		var svc corev1.Service
		if err := r.Get(ctx, name, &svc); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return nil, fmt.Errorf("reading Service %s for the egress policy: %w", name, err)
		}
		if len(svc.Spec.Selector) > 0 {
			add(name.Namespace, svc.Spec.Selector)
		}
	}
	slices.SortFunc(peers, func(a, b networkingv1.NetworkPolicyPeer) int {
		return strings.Compare(peerKey(a), peerKey(b))
	})
	return peers, nil
}

// namespaceLabel is the label Kubernetes sets on every namespace with its name.
const namespaceLabel = "kubernetes.io/metadata.name"

func peerKey(p networkingv1.NetworkPolicyPeer) string {
	ns := ""
	if p.NamespaceSelector != nil {
		ns = p.NamespaceSelector.MatchLabels[namespaceLabel]
	}
	return ns + "/" + labelsKey(p.PodSelector.MatchLabels)
}

func labelsKey(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k, v := range labels {
		keys = append(keys, k+"="+v)
	}
	slices.Sort(keys)
	return strings.Join(keys, ",")
}
