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
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"k8s.io/apimachinery/pkg/labels"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/protocol"
)

// GatewayFilePath is where the operator mounts the model gateway's configuration.
const GatewayFilePath = "/etc/crewkube/gateway/config.json"

// GatewayAudience is the audience of the gate tokens the namespace's model gateway accepts (0001 §5).
func GatewayAudience(namespace string) string { return "crewkube.com/" + namespace + "/model-gateway" }

// GatewayFile is the model gateway's configuration: the providers it forwards to.
type GatewayFile struct {
	Namespace string                     `json:"namespace"`
	Providers map[string]GatewayProvider `json:"providers"`
}

// GatewayProvider is one ModelProvider the gateway serves.
type GatewayProvider struct {
	Protocol string `json:"protocol"`
	Upstream string `json:"upstream"`
	// KeyHeader carries the key: Authorization (as a bearer token), x-api-key, or api-key.
	KeyHeader string `json:"keyHeader,omitempty"`
	// KeyFile holds the key, read for every request so a rotated Secret takes effect without a restart.
	KeyFile string `json:"keyFile,omitempty"`

	upstream *url.URL
}

// ReadGatewayFile reads and checks the gateway configuration.
func ReadGatewayFile(path string) (*GatewayFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f GatewayFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Namespace == "" {
		return nil, fmt.Errorf("%s: namespace is required", path)
	}
	for name, p := range f.Providers {
		u, err := url.Parse(p.Upstream)
		switch {
		case err != nil || u.Scheme == "" || u.Host == "":
			return nil, fmt.Errorf("%s: provider %s: upstream must be an absolute URL", path, name)
		case modelRoutes[p.Protocol] == "":
			return nil, fmt.Errorf("%s: provider %s: unknown protocol %q", path, name, p.Protocol)
		case p.KeyFile != "" && p.KeyHeader != authorization && p.KeyHeader != "x-api-key" && p.KeyHeader != "api-key":
			return nil, fmt.Errorf("%s: provider %s: unknown key header %q", path, name, p.KeyHeader)
		}
		p.upstream = u
		f.Providers[name] = p
	}
	return &f, nil
}

// Admitter decides whether the Agent that runs as a ServiceAccount may use a ModelProvider.
type Admitter interface {
	Admits(ctx context.Context, namespace, serviceAccount, provider string) (bool, error)
}

// Gateway is the gate binary in gateway mode (0001 §5): it authenticates the gate, swaps in the
// provider key, and forwards the request and its streamed answer unchanged.
type Gateway struct {
	file     *GatewayFile
	verifier Verifier
	admitter Admitter
	draining atomic.Bool

	registry *prometheus.Registry
	requests *prometheus.CounterVec
	duration *prometheus.HistogramVec
}

// NewGateway returns a gateway for the configuration.
func NewGateway(f *GatewayFile, v Verifier, a Admitter) *Gateway {
	g := &Gateway{file: f, verifier: v, admitter: a, registry: prometheus.NewRegistry(),
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crewkube_model_gateway_requests_total",
			Help: "Model requests by agent, provider, and HTTP status.",
		}, []string{"agent", "provider", "status"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "crewkube_model_gateway_request_duration_seconds",
			Help:    "Duration of model requests through the gateway, until the answer ends.",
			Buckets: []float64{.1, .25, .5, 1, 2.5, 5, 10, 30, 60, 120},
		}, []string{"provider"}),
	}
	g.registry.MustRegister(g.requests, g.duration)
	return g
}

// Drain makes readiness fail, so no new requests arrive during shutdown.
func (g *Gateway) Drain() { g.draining.Store(true) }

// Metrics serves the gateway's metrics.
func (g *Gateway) Metrics() http.Handler {
	return promhttp.HandlerFor(g.registry, promhttp.HandlerOpts{})
}

// Handler serves health checks and the providers.
func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health/live", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(statusOf(!g.draining.Load()))
	})
	mux.HandleFunc("/providers/{provider}/{path...}", g.forward)
	return mux
}

func (g *Gateway) forward(w http.ResponseWriter, r *http.Request) {
	start, name := time.Now(), r.PathValue("provider")
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	agent := unknown // only admitted agents get their own label value, so callers cannot create series
	defer func() {
		if _, ok := g.file.Providers[name]; !ok {
			name = unknown
		}
		g.requests.WithLabelValues(agent, name, strconv.Itoa(rec.status)).Inc()
		g.duration.WithLabelValues(name).Observe(time.Since(start).Seconds())
	}()

	p, ok := g.file.Providers[name]
	if !ok || r.Method != http.MethodPost || r.PathValue("path") != modelRoutes[p.Protocol] {
		protocol.WriteProblem(rec, http.StatusNotFound, protocol.NotFound, "unknown model provider or route")
		return
	}
	raw, ok := strings.CutPrefix(r.Header.Get(authorization), "Bearer ")
	token, err := g.verifier.Verify(r.Context(), raw)
	if !ok || raw == "" || err != nil {
		protocol.WriteProblem(rec, http.StatusUnauthorized, protocol.Unauthenticated, "a gate token for the model gateway is required")
		return
	}
	sa, inNamespace := strings.CutPrefix(token.Subject, "system:serviceaccount:"+g.file.Namespace+":")
	admitted, err := false, error(nil)
	if inNamespace {
		admitted, err = g.admitter.Admits(r.Context(), g.file.Namespace, sa, name)
	}
	if err != nil {
		slog.Warn("cannot check an agent's access", "provider", name, "subject", token.Subject, "error", err)
		protocol.WriteProblem(rec, http.StatusServiceUnavailable, protocol.ModelUnavailable, "the gateway cannot check the agent's access")
		return
	}
	if !admitted {
		protocol.WriteProblem(rec, http.StatusForbidden, protocol.Forbidden,
			fmt.Sprintf("%s is not an Agent that ModelProvider %s admits", token.Subject, name))
		return
	}
	agent = sa
	var key string
	if p.KeyFile != "" {
		data, err := os.ReadFile(p.KeyFile)
		if err != nil {
			slog.Warn("provider key unavailable", "provider", name, "error", err)
			protocol.WriteProblem(rec, http.StatusServiceUnavailable, protocol.ModelUnavailable, "the provider key is unavailable")
			return
		}
		key = strings.TrimSpace(string(data))
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Path, pr.Out.URL.RawPath = "/"+r.PathValue("path"), ""
			pr.SetURL(p.upstream)
			for _, h := range []string{authorization, "X-Api-Key", "Api-Key"} {
				pr.Out.Header.Del(h)
			}
			switch {
			case key == "":
			case p.KeyHeader == authorization:
				pr.Out.Header.Set(authorization, "Bearer "+key)
			default:
				pr.Out.Header.Set(p.KeyHeader, key)
			}
		},
		FlushInterval: -1, // pass streamed answers on as they arrive
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			slog.Warn("provider did not answer", "provider", name, "error", err)
			protocol.WriteProblem(w, http.StatusBadGateway, protocol.ModelUnavailable, "the model provider did not answer")
		},
	}
	proxy.ServeHTTP(rec, r)
}

// statusRecorder remembers the status for metrics and keeps flushing, which streaming needs.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// KubernetesAdmitter reads the Agent and the ModelProvider from the API server, so access follows
// changes to either without a restart. Answers are cached briefly.
type KubernetesAdmitter struct {
	client *http.Client
	apiURL string
	ttl    time.Duration

	mu    sync.Mutex
	cache map[string]admission
}

type admission struct {
	admitted bool
	denial   string // for AdmitsTool
	until    time.Time
}

// NewKubernetesAdmitter authenticates to the API server with the token in tokenFile.
func NewKubernetesAdmitter(apiURL, caFile, tokenFile string) (*KubernetesAdmitter, error) {
	client, err := apiClient(caFile, tokenFile)
	if err != nil {
		return nil, err
	}
	return &KubernetesAdmitter{client: client, apiURL: apiURL, ttl: 10 * time.Second, cache: map[string]admission{}}, nil
}

// Admits says whether the Agent named like the ServiceAccount (the operator names each Agent's
// ServiceAccount after it) uses the provider and matches its access.
func (a *KubernetesAdmitter) Admits(ctx context.Context, namespace, serviceAccount, provider string) (bool, error) {
	key := namespace + "/" + serviceAccount + "/" + provider
	a.mu.Lock()
	c, ok := a.cache[key]
	a.mu.Unlock()
	if ok && time.Now().Before(c.until) {
		return c.admitted, nil
	}
	admitted, err := a.lookup(ctx, namespace, serviceAccount, provider)
	if err != nil {
		return false, err
	}
	a.mu.Lock()
	a.cache[key] = admission{admitted: admitted, until: time.Now().Add(a.ttl)}
	a.mu.Unlock()
	return admitted, nil
}

func (a *KubernetesAdmitter) lookup(ctx context.Context, namespace, agentName, provider string) (bool, error) {
	var agent crewkubev1alpha1.Agent
	if found, err := a.get(ctx, namespace, "agents", agentName, &agent); err != nil || !found {
		return false, err
	}
	if agent.Spec.Model.Provider == "" && agent.Spec.Profile != "" { // the model comes from the Agent's profile
		var profile crewkubev1alpha1.AgentProfile
		if found, err := a.get(ctx, namespace, "agentprofiles", agent.Spec.Profile, &profile); err != nil || !found {
			return false, err
		}
		if profile.Spec.Model != nil {
			agent.Spec.Model = *profile.Spec.Model
		}
	}
	if agent.Spec.Model.Provider != provider {
		if embeds, err := a.embedsWith(ctx, namespace, &agent, provider); err != nil || !embeds {
			return false, err
		}
	}
	var p crewkubev1alpha1.ModelProvider
	if found, err := a.get(ctx, namespace, "modelproviders", provider, &p); err != nil || !found {
		return false, err
	}
	return ProviderAdmits(&p, agent.Labels)
}

// embedsWith says whether one of the Agent's memories or knowledge grants it access and embeds with the provider.
func (a *KubernetesAdmitter) embedsWith(ctx context.Context, namespace string, agent *crewkubev1alpha1.Agent,
	provider string) (bool, error) {
	grants := func(e *crewkubev1alpha1.MemoryEmbedding, selectors []*metav1.LabelSelector) (bool, error) {
		if e == nil || e.Provider != provider {
			return false, nil
		}
		for _, s := range selectors {
			sel, err := metav1.LabelSelectorAsSelector(s)
			if err != nil || sel.Matches(labels.Set(agent.Labels)) {
				return err == nil, err
			}
		}
		return false, nil
	}
	for _, ref := range agent.Spec.Memory {
		var m crewkubev1alpha1.AgentMemory
		if found, err := a.get(ctx, namespace, "agentmemories", ref.Name, &m); err != nil || !found {
			if err != nil {
				return false, err
			}
			continue
		}
		var selectors []*metav1.LabelSelector
		for i := range m.Spec.Access {
			selectors = append(selectors, &m.Spec.Access[i].AgentSelector)
		}
		if ok, err := grants(m.Spec.Embedding, selectors); ok || err != nil {
			return ok, err
		}
	}
	for _, ref := range agent.Spec.Knowledge {
		var k crewkubev1alpha1.AgentKnowledge
		if found, err := a.get(ctx, namespace, "agentknowledges", ref.Name, &k); err != nil || !found {
			if err != nil {
				return false, err
			}
			continue
		}
		var selectors []*metav1.LabelSelector
		for i := range k.Spec.Access {
			selectors = append(selectors, &k.Spec.Access[i].AgentSelector)
		}
		if ok, err := grants(k.Spec.Embedding, selectors); ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}

// ProviderAdmits says whether a provider's access admits an Agent with these labels; no access list admits every Agent.
func ProviderAdmits(p *crewkubev1alpha1.ModelProvider, agentLabels map[string]string) (bool, error) {
	return AccessAdmits(p.Spec.Access, agentLabels)
}

// AccessAdmits says whether an access list admits an Agent with these labels; an empty list admits every Agent.
func AccessAdmits(access []crewkubev1alpha1.ProviderAccess, agentLabels map[string]string) (bool, error) {
	if len(access) == 0 {
		return true, nil
	}
	for _, acc := range access {
		sel, err := metav1.LabelSelectorAsSelector(&acc.AgentSelector)
		if err != nil {
			return false, err
		}
		if sel.Matches(labels.Set(agentLabels)) {
			return true, nil
		}
	}
	return false, nil
}

func (a *KubernetesAdmitter) get(ctx context.Context, namespace, resource, name string, into any) (bool, error) {
	u := fmt.Sprintf("%s/apis/%s/%s/namespaces/%s/%s", a.apiURL, crewkubev1alpha1.GroupVersion.Group,
		crewkubev1alpha1.GroupVersion.Version, url.PathEscape(namespace), resource)
	if name != "" { // an empty name lists them
		u += "/" + url.PathEscape(name)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, json.NewDecoder(resp.Body).Decode(into)
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("reading %s %s: %s", resource, name, resp.Status)
	}
}
