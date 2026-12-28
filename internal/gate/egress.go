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
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// EgressFilePath is where the operator mounts the egress gateway's configuration.
const EgressFilePath = "/etc/crewkube/egress/config.json"

// EgressAudience is the audience of the gate tokens the namespace's egress gateway accepts (0001 §7.1).
func EgressAudience(namespace string) string { return "crewkube.com/" + namespace + "/egress-gateway" }

// EgressFile is the egress gateway's configuration: the ToolProviders outside the cluster it reaches.
type EgressFile struct {
	Namespace     string                  `json:"namespace"`
	ToolProviders map[string]EgressTarget `json:"toolProviders"`
	// PrivateNetworks are CIDRs outside the cluster that the gateway may reach although they are
	// private, such as a company network (Helm value egressGateway.privateNetworks).
	PrivateNetworks []string `json:"privateNetworks,omitempty"`
	// CAFile holds extra trusted CA certificates (PEM), besides the system's.
	CAFile string `json:"caFile,omitempty"`

	private []netip.Prefix
}

// EgressTarget is one ToolProvider outside the cluster.
type EgressTarget struct {
	// URL is the server's HTTPS endpoint, the only address the gateway sends the ToolProvider's calls to.
	URL string `json:"url"`
	// CredentialFile holds the credential the gateway sends instead of the gate's token, read for every
	// request so a rotated Secret takes effect without a restart. The agent Pod never holds it.
	CredentialFile string `json:"credentialFile,omitempty"`
	// CredentialHeader carries the credential unchanged; empty is Authorization, as "Bearer <credential>".
	CredentialHeader string `json:"credentialHeader,omitempty"`
	// CardURL, for an A2A agent, is where the gateway reads its agent card for GET .../agent-card.
	CardURL string `json:"cardURL,omitempty"`

	target, card *url.URL
}

// egressCardPattern serves an A2A ToolProvider's agent card.
const egressCardPattern = "GET /toolproviders/{name}/agent-card"

// ReadEgressFile reads and checks the egress gateway configuration.
func ReadEgressFile(path string) (*EgressFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f EgressFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Namespace == "" {
		return nil, fmt.Errorf("%s: namespace is required", path)
	}
	for name, t := range f.ToolProviders {
		u, err := url.Parse(t.URL)
		if err != nil || u.Scheme != schemeHTTPS || u.Host == "" {
			return nil, fmt.Errorf("%s: toolProvider %s: url must be an absolute https URL", path, name)
		}
		t.target = u
		if t.CardURL != "" {
			if t.card, err = url.Parse(t.CardURL); err != nil || t.card.Scheme != schemeHTTPS || t.card.Host == "" {
				return nil, fmt.Errorf("%s: toolProvider %s: cardURL must be an absolute https URL", path, name)
			}
		}
		f.ToolProviders[name] = t
	}
	for _, cidr := range f.PrivateNetworks {
		p, err := netip.ParsePrefix(cidr)
		if err != nil {
			return nil, fmt.Errorf("%s: privateNetworks: %w", path, err)
		}
		f.private = append(f.private, p.Masked())
	}
	return &f, nil
}

// ToolAdmitter decides whether the Agent that runs as a ServiceAccount may call a ToolProvider: an
// empty denial admits it, otherwise it says why not.
type ToolAdmitter interface {
	AdmitsTool(ctx context.Context, namespace, serviceAccount, toolProvider string) (denial string, err error)
}

// EgressHostAllowed says whether an https URL's host matches one of an AgentPolicy's allowedHosts:
// a name, or *.name for any name under it, optionally with :port (without one, any port matches).
func EgressHostAllowed(patterns []string, rawURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port == "" {
		port = "443" // outside URLs are https
	}
	for _, p := range patterns {
		name, want, hasPort := strings.Cut(p, ":")
		if hasPort && want != port {
			continue
		}
		if parent, ok := strings.CutPrefix(name, "*."); ok && strings.HasSuffix(host, "."+parent) || host == name {
			return true
		}
	}
	return false
}

// EgressGateway is the gate binary in egress mode (0001 §7.1): it authenticates the gate, checks that
// its Agent uses the ToolProvider, and forwards the call to the ToolProvider's own URL only. The
// caller never names an address, so the gateway is no open proxy; every address it connects to is
// checked after resolution, so a name that resolves into the cluster or a private network is refused.
type EgressGateway struct {
	file      *EgressFile
	verifier  Verifier
	admitter  ToolAdmitter
	transport http.RoundTripper
	draining  atomic.Bool

	registry *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewEgressGateway returns an egress gateway for the configuration.
func NewEgressGateway(f *EgressFile, v Verifier, a ToolAdmitter) (*EgressGateway, error) {
	roots, err := x509.SystemCertPool()
	if err != nil {
		roots = x509.NewCertPool()
	}
	if f.CAFile != "" {
		pem, err := os.ReadFile(f.CAFile)
		if err != nil {
			return nil, err
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s: no CA certificate", f.CAFile)
		}
	}
	g := &EgressGateway{file: f, verifier: v, admitter: a, transport: egressTransport(f.private, roots),
		registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crewkube_egress_gateway_requests_total",
			Help: "Tool requests through the egress gateway by agent, ToolProvider, and HTTP status.",
		}, []string{"agent", "toolprovider", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "crewkube_egress_gateway_request_duration_seconds",
			Help:    "Duration of tool requests through the egress gateway, until the answer ends.",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 300},
		}, []string{"toolprovider"}),
	}
	g.registry.MustRegister(g.requests, g.duration)
	return g, nil
}

// errBlockedAddress: the gateway refuses to connect to an address in the cluster or a private network.
var errBlockedAddress = errors.New("address not allowed")

// egressTransport connects only to public addresses or the configured private networks, checking the
// address it actually connects to, so DNS rebinding cannot slip a private address in after a check.
// shortcut: no HTTP proxy for clusters whose egress must go through one; add a Helm value when users need it.
func egressTransport(private []netip.Prefix, roots *x509.CertPool) *http.Transport {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if !egressAllowed(ap.Addr(), private) {
			return fmt.Errorf("%w: %s", errBlockedAddress, ap.Addr())
		}
		return nil
	}}
	return &http.Transport{
		DialContext:         d.DialContext,
		TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: 10 * time.Second,
		ForceAttemptHTTP2:   true,
		MaxIdleConnsPerHost: 16,
		IdleConnTimeout:     90 * time.Second,
	}
}

// notPublic are ranges outside netip's own checks that never belong to a server on the internet:
// shared address space (also cloud metadata such as 100.100.100.200), documentation and benchmark
// ranges, reserved space; for IPv6 the protocol assignments (Teredo, benchmarking, ORCHID, AS112),
// documentation, and 6to4, which embeds IPv4 addresses.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

var (
	nat64      = netip.MustParsePrefix("64:ff9b::/96")
	globalIPv6 = netip.MustParsePrefix("2000::/3") // the only IPv6 space with internet servers
)

// egressAllowed says whether the gateway may connect to ip: a public unicast address, or one in the
// configured private networks. Loopback, link-local (cloud metadata at 169.254.169.254), multicast, and
// unspecified addresses are refused even when a private network covers them.
func egressAllowed(ip netip.Addr, private []netip.Prefix) bool {
	ip = ip.Unmap()
	if nat64.Contains(ip) { // judge the IPv4 address a NAT64 gateway would connect to
		b := ip.As16()
		ip = netip.AddrFrom4([4]byte(b[12:]))
	}
	if !ip.IsValid() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() ||
		ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if slices.ContainsFunc(private, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		return true
	}
	if ip.IsPrivate() || slices.ContainsFunc(notPublic, func(p netip.Prefix) bool { return p.Contains(ip) }) {
		return false
	}
	return ip.IsGlobalUnicast() && (ip.Is4() || globalIPv6.Contains(ip))
}

// Drain makes readiness fail, so no new requests arrive during shutdown.
func (g *EgressGateway) Drain() { g.draining.Store(true) }

// Metrics serves the gateway's metrics.
func (g *EgressGateway) Metrics() http.Handler {
	return promhttp.HandlerFor(g.registry, promhttp.HandlerOpts{})
}

// Handler serves health checks and the ToolProviders.
func (g *EgressGateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(statusOf(!g.draining.Load()))
	})
	mux.HandleFunc("/toolproviders/{name}", g.forward)
	mux.HandleFunc(egressCardPattern, g.forward)
	return mux
}

func (g *EgressGateway) forward(w http.ResponseWriter, r *http.Request) {
	start, name := time.Now(), r.PathValue("name")
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	agent := unknown // only admitted agents get their own label value, so callers cannot create series
	t, known := g.file.ToolProviders[name]
	target := t.target
	if r.Pattern == egressCardPattern {
		target, known = t.card, known && t.card != nil
	}
	defer func() {
		if !known {
			name = unknown
		}
		g.requests.WithLabelValues(agent, name, strconv.Itoa(rec.status)).Inc()
		g.duration.WithLabelValues(name).Observe(time.Since(start).Seconds())
	}()
	if !known {
		protocol.WriteProblem(rec, http.StatusNotFound, protocol.NotFound, "unknown ToolProvider")
		return
	}
	raw, ok := strings.CutPrefix(r.Header.Get(authorization), "Bearer ")
	token, err := g.verifier.Verify(r.Context(), raw)
	if !ok || raw == "" || err != nil {
		protocol.WriteProblem(rec, http.StatusUnauthorized, protocol.Unauthenticated, "a gate token for the egress gateway is required")
		return
	}
	sa, inNamespace := strings.CutPrefix(token.Subject, "system:serviceaccount:"+g.file.Namespace+":")
	denial := fmt.Sprintf("%s is not an Agent with a tool of ToolProvider %s that admits it", token.Subject, name)
	if inNamespace {
		denial, err = g.admitter.AdmitsTool(r.Context(), g.file.Namespace, sa, name)
	}
	if err != nil {
		slog.Warn("cannot check an agent's access", "toolProvider", name, "subject", token.Subject, "error", err)
		protocol.WriteProblem(rec, http.StatusServiceUnavailable, protocol.ToolFailed, "the egress gateway cannot check the agent's access")
		return
	}
	if denial != "" {
		protocol.WriteProblem(rec, http.StatusForbidden, protocol.Forbidden, denial)
		return
	}
	agent = sa
	var credential string
	if t.CredentialFile != "" {
		data, err := os.ReadFile(t.CredentialFile)
		if err != nil {
			slog.Warn("ToolProvider credential unavailable", "toolProvider", name, "error", err)
			protocol.WriteProblem(rec, http.StatusServiceUnavailable, protocol.ToolFailed, "the ToolProvider's credential is unavailable")
			return
		}
		credential = strings.TrimSpace(string(data))
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = &url.URL{Scheme: target.Scheme, Host: target.Host, Path: target.Path,
				RawPath: target.RawPath, RawQuery: target.RawQuery}
			pr.Out.Host = target.Host
			pr.Out.Header.Del(authorization) // the gate token never leaves the cluster
			pr.Out.Header.Del("Cookie")
			switch {
			case credential == "":
			case t.CredentialHeader == "" || strings.EqualFold(t.CredentialHeader, authorization):
				pr.Out.Header.Set(authorization, "Bearer "+credential)
			default:
				pr.Out.Header.Set(t.CredentialHeader, credential)
			}
		},
		Transport:     g.transport,
		FlushInterval: -1, // pass streamed answers (MCP over SSE) on as they arrive
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			detail := "the ToolProvider did not answer"
			if errors.Is(err, errBlockedAddress) {
				detail = "the ToolProvider's address is in the cluster or a private network, which the egress gateway does not reach"
			}
			slog.Warn("ToolProvider did not answer", "toolProvider", name, "error", err)
			protocol.WriteProblem(w, http.StatusBadGateway, protocol.ToolFailed, detail)
		},
	}
	proxy.ServeHTTP(rec, r)
}

// AdmitsTool says whether the Agent named like the ServiceAccount has a tool on the ToolProvider, the
// ToolProvider's access admits it, and no Hard egress rule of an AgentPolicy covering the Agent
// refuses its host. Answers are cached briefly, like Admits.
func (a *KubernetesAdmitter) AdmitsTool(ctx context.Context, namespace, serviceAccount, toolProvider string) (string, error) {
	key := "toolprovider/" + namespace + "/" + serviceAccount + "/" + toolProvider
	a.mu.Lock()
	c, ok := a.cache[key]
	a.mu.Unlock()
	if ok && time.Now().Before(c.until) {
		return c.denial, nil
	}
	denial, err := a.lookupTool(ctx, namespace, serviceAccount, toolProvider)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.cache[key] = admission{denial: denial, until: time.Now().Add(a.ttl)}
	a.mu.Unlock()
	return denial, nil
}

func (a *KubernetesAdmitter) lookupTool(ctx context.Context, namespace, agentName, toolProvider string) (string, error) {
	notAdmitted := fmt.Sprintf("Agent %s has no tool of ToolProvider %s that admits it", agentName, toolProvider)
	var agent crewkubev1alpha1.Agent
	if found, err := a.get(ctx, namespace, "agents", agentName, &agent); err != nil || !found {
		return notAdmitted, err
	}
	if !slices.ContainsFunc(agent.Spec.Tools, func(t crewkubev1alpha1.Tool) bool {
		return t.Target.ToolProvider != nil && t.Target.ToolProvider.Name == toolProvider
	}) {
		return notAdmitted, nil
	}
	var p crewkubev1alpha1.ToolProvider
	if found, err := a.get(ctx, namespace, "toolproviders", toolProvider, &p); err != nil || !found {
		return notAdmitted, err
	}
	if ok, err := AccessAdmits(p.Spec.Access, agent.Labels); err != nil || !ok {
		return notAdmitted, err
	}
	var policies crewkubev1alpha1.AgentPolicyList
	if _, err := a.get(ctx, namespace, "agentpolicies", "", &policies); err != nil {
		return "", err
	}
	for _, pol := range policies.Items {
		r := pol.Spec.Egress
		if r == nil || r.Enforcement != crewkubev1alpha1.EnforcementHard {
			continue
		}
		sel, err := metav1.LabelSelectorAsSelector(&pol.Spec.AgentSelector)
		if err != nil {
			return "", err
		}
		if sel.Matches(labels.Set(agent.Labels)) && !EgressHostAllowed(r.AllowedHosts, p.Spec.URL) {
			return fmt.Sprintf("AgentPolicy %s does not allow the host of ToolProvider %s", pol.Name, toolProvider), nil
		}
	}
	return "", nil
}
