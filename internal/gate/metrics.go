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

// labelInterface labels series by interface name.
const labelInterface = "interface"

// metrics are the gate's Prometheus metrics, in a registry of their own.
type metrics struct {
	registry *prometheus.Registry
	calls    *prometheus.CounterVec
	duration *prometheus.HistogramVec
	inflight prometheus.Gauge
	queued   prometheus.Gauge

	modelRetries prometheus.Counter
	modelAnswers *prometheus.CounterVec
	cost         prometheus.Counter
	memory       *prometheus.CounterVec
	approvals    *prometheus.CounterVec
	adapters     *prometheus.CounterVec
	decisions    *prometheus.CounterVec
	guardrails   *prometheus.CounterVec
	sessionTurns *prometheus.CounterVec

	policyApplied *prometheus.GaugeVec
	policyErrors  prometheus.Counter
}

func newMetrics() *metrics {
	m := &metrics{
		registry: prometheus.NewRegistry(),
		calls: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "crewkube_gate_calls_total",
			Help: "Interface calls by interface, version, and result code (OK or the error code).",
		}, []string{labelInterface, "version", "code"}),
		duration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "crewkube_gate_call_duration_seconds",
			Help:    "Duration of interface calls, from the request to the response.",
			Buckets: []float64{.05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60, 120},
		}, []string{labelInterface, "version"}),
		inflight: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "crewkube_gate_calls_in_flight",
			Help: "Interface calls being served right now.",
		}),
	}
	m.queued = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "crewkube_gate_async_runs_queued",
		Help: "Async runs of the agent waiting for a replica, as this replica last listed them.",
	})
	m.modelRetries = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crewkube_gate_model_retries_total",
		Help: "Model calls retried after a provider 429 with Retry-After.",
	})
	m.modelAnswers = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "crewkube_gate_model_answers_total",
		Help: "Model answers by the requested model and the model that answered, so a gateway switching models shows.",
	}, []string{"requested", "served"})
	m.cost = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crewkube_gate_cost_total",
		Help: "Cost of this agent's model answers in the cluster's currency: estimated from the model's price, or reported by a model gateway.",
	})
	m.memory = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "crewkube_gate_memory_calls_total",
		Help: "Memory tool calls by memory and operation (search, save, forget).",
	}, []string{"memory", "operation"})
	m.approvals = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "crewkube_gate_approvals_total",
		Help: "Answered tool approvals by tool and decision (approved, rejected, timedOut).",
	}, []string{"tool", "decision"})
	m.adapters = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "crewkube_gate_adapter_calls_total",
		Help: "Calls that arrived over an adapter (mcp, a2a), by adapter and the HTTP status of the route they map to.",
	}, []string{"adapter", "status"})
	m.decisions = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "crewkube_decisions_total",
		Help: "Decisions of decision interfaces by option, and whether they were unsure.",
	}, []string{labelInterface, "version", "decision", "unsure"})
	m.guardrails = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "crewkube_guardrail_decisions_total",
		Help: "Guardrail matches by interface, point (input or output), check, and action.",
	}, []string{labelInterface, "version", "point", "check", "action"})
	m.sessionTurns = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "crewkube_gate_session_turns_total",
		Help: "Session turns appended, by interface and whether the turn started the session (first) or continued it.",
	}, []string{labelInterface, "version", "turn"})
	m.policyApplied = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "crewkube_gate_policy_applied",
		Help: "1 for the digest of the policy settings this replica applies (empty: none), so a change shows when it reached every replica.",
	}, []string{"digest"})
	m.policyErrors = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "crewkube_gate_policy_reload_errors_total",
		Help: "Policy files the gate refused as invalid; it keeps the last valid one.",
	})
	m.registry.MustRegister(m.calls, m.duration, m.inflight, m.queued, m.modelRetries, m.modelAnswers, m.cost, m.memory, m.approvals, m.adapters, m.decisions, m.guardrails,
		m.sessionTurns, m.policyApplied, m.policyErrors)
	return m
}

// gate registers the metrics read from the gate's state: its concurrency limit and the model breaker.
func (m *metrics) gate(g *Gate) {
	m.registry.MustRegister(
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "crewkube_gate_concurrency_limit",
			Help: "Calls this replica serves at once; in flight divided by this is its concurrency use.",
		}, func() float64 { return float64(g.limit()) }),
		prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "crewkube_gate_model_breaker_open",
			Help: "1 while the circuit breaker for the agent's model is open.",
		}, func() float64 {
			if g.breaker.open() {
				return 1
			}
			return 0
		}),
	)
}

// observe records one call. Unknown interfaces share one label value, so callers cannot create series.
func (m *metrics) observe(iface protocol.Interface, known bool, code string, d time.Duration) {
	if !known {
		iface = protocol.Interface{Name: unknown, Version: unknown}
	}
	m.calls.WithLabelValues(iface.Name, iface.Version, code).Inc()
	m.duration.WithLabelValues(iface.Name, iface.Version).Observe(d.Seconds())
}

// sessionTurn counts an appended session turn; count is the session's turn count after it.
func (m *metrics) sessionTurn(iface protocol.Interface, count int) {
	turn := "later"
	if count == 1 {
		turn = "first"
	}
	m.sessionTurns.WithLabelValues(iface.Name, iface.Version, turn).Inc()
}

func (m *metrics) handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}
