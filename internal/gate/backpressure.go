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
	"encoding/json"
	"io"
	"math/rand/v2"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
)

// Backpressure toward the model (0001 §8): a provider 429 is retried after its Retry-After while the
// run's deadline allows, and a circuit breaker fails calls fast while the model keeps failing.
const (
	maxModelRetries  = 3
	breakerThreshold = 3 // consecutive failures that open the breaker
	breakerCooldown  = 30 * time.Second
)

// retryAfter reads a Retry-After header: delta seconds or an HTTP date.
func retryAfter(v string, now time.Time) (time.Duration, bool) {
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(t.Sub(now), 0), true
	}
	return 0, false
}

// retry429 is the model call's transport: it is the one retry owner for provider rate limits.
type retry429 struct {
	base     http.RoundTripper
	deadline time.Time
	retried  func()
}

func (t retry429) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil && req.GetBody == nil {
		body, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	}
	for attempt := 0; ; attempt++ {
		resp, err := t.base.RoundTrip(req)
		if err != nil || resp.StatusCode != http.StatusTooManyRequests || attempt == maxModelRetries {
			return resp, err
		}
		wait, ok := retryAfter(resp.Header.Get("Retry-After"), time.Now())
		if !ok {
			return resp, nil
		}
		wait += rand.N(wait/10 + 100*time.Millisecond) // jitter, so replicas do not retry in step
		if !t.deadline.IsZero() && time.Now().Add(wait).After(t.deadline) {
			return resp, nil // the runner gets the 429 and ends the run with ModelUnavailable
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		timer := time.NewTimer(wait)
		select {
		case <-req.Context().Done():
			timer.Stop()
			return nil, req.Context().Err()
		case <-timer.C:
		}
		if t.retried != nil {
			t.retried()
		}
		if req.GetBody != nil {
			body, _ := req.GetBody()
			req = req.Clone(req.Context())
			req.Body = body
		}
	}
}

// breaker is the circuit breaker for the agent's model endpoint. After breakerThreshold consecutive
// failures it opens: calls fail fast for breakerCooldown, then one probe call decides.
type breaker struct {
	mu        sync.Mutex
	failures  int
	openUntil time.Time
	now       func() time.Time
}

// allow answers whether a call may go out, else how long to wait.
func (b *breaker) allow() (bool, time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.failures < breakerThreshold {
		return true, 0
	}
	now := b.now()
	if wait := b.openUntil.Sub(now); wait > 0 {
		return false, wait
	}
	// One probe call; the next one waits a whole cooldown, also if this one is abandoned.
	b.openUntil = now.Add(breakerCooldown)
	return true, 0
}

// done records a call's outcome and reports whether the breaker opened with it.
func (b *breaker) done(ok bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ok {
		b.failures = 0
		return false
	}
	b.failures++
	if b.failures >= breakerThreshold {
		b.openUntil = b.now().Add(breakerCooldown)
	}
	return b.failures == breakerThreshold
}

// recordModel feeds a model call's outcome to the breaker; Degraded follows it (0001 §8): the model is
// reported failing when the breaker opens and recovered at the first success.
func (g *Gate) recordModel(ok bool, detail string) {
	opened := g.breaker.done(ok)
	switch {
	case ok:
		g.cfg.Dependencies.Observe(g.modelDependency(), "")
	case opened:
		g.cfg.Dependencies.Observe(g.modelDependency(), detail)
	}
}

func (b *breaker) open() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.failures >= breakerThreshold
}

// decide applies a decision interface's minConfidence (0001 §3): a decision below it, or without a
// confidence, becomes whenUnsure with unsure true. The runner only reports the confidence. Every
// decision is counted per option; the output schema already limits the option to the fixed set.
func (g *Gate) decide(iface protocol.Interface, d *protocol.Decision, out json.RawMessage) json.RawMessage {
	var v map[string]any
	if json.Unmarshal(out, &v) != nil {
		return out
	}
	if d.MinConfidence != nil {
		if c, ok := v["confidence"].(float64); !ok || c < *d.MinConfidence {
			v["decision"], v["unsure"] = d.WhenUnsure, true
			out, _ = json.Marshal(v)
		}
	}
	option, _ := v["decision"].(string)
	unsure, _ := v["unsure"].(bool)
	g.metrics.decisions.WithLabelValues(iface.Name, iface.Version, option, strconv.FormatBool(unsure)).Inc()
	return out
}
