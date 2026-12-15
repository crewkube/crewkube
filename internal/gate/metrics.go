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
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/crewkube/crewkube/internal/protocol"
)

// metrics are the gate's Prometheus metrics, in a registry of their own.
type metrics struct {
	registry *prometheus.Registry
	calls    *prometheus.CounterVec
	duration *prometheus.HistogramVec
	inflight prometheus.Gauge
}

func newMetrics() *metrics {
	m := &metrics{
		registry: prometheus.NewRegistry(),
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crewkube_gate_calls_total",
			Help: "Interface calls by interface, version, and result code (OK or the error code).",
		}, []string{"interface", "version", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "crewkube_gate_call_duration_seconds",
			Help:    "Duration of interface calls, from the request to the response.",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 120},
		}, []string{"interface", "version"}),
		inflight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "crewkube_gate_calls_in_flight",
			Help: "Interface calls being served right now.",
		}),
	}
	m.registry.MustRegister(m.calls, m.duration, m.inflight)
	return m
}

// observe records one call. Unknown interfaces share one label value, so callers cannot create series.
func (m *metrics) observe(iface protocol.Interface, known bool, code string, d time.Duration) {
	if !known {
		iface = protocol.Interface{Name: "unknown", Version: "unknown"}
	}
	m.calls.WithLabelValues(iface.Name, iface.Version, code).Inc()
	m.duration.WithLabelValues(iface.Name, iface.Version).Observe(d.Seconds())
}

func (m *metrics) handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}
