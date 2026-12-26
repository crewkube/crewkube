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
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
)

// The budget headers (0001 §6.4): the remaining budget sent with a peer call, and the usage a gate reports.
const (
	budgetHeader     = "Crewkube-Budget"
	budgetUsedHeader = "Crewkube-Budget-Used"
)

// The counted budget dimensions, in header order. Duration and depth are not counted: the deadline and
// the depth pass down unchanged but for the one level.
const (
	dimModelCalls       = "modelCalls"
	dimTokens           = "tokens"
	dimToolCalls        = "toolCalls"
	dimAgentInvocations = "agentInvocations"
	dimCost             = "cost" // millionths of the cluster's currency, a decimal amount in the headers
)

var dimensions = []string{dimModelCalls, dimTokens, dimToolCalls, dimAgentInvocations, dimCost}

// costHeader is the cost a model gateway reports for one answer, a decimal amount (0001 §5, gateway contract).
const costHeader = "Crewkube-Cost"

// incoming is a parsed Crewkube-Budget header; a missing value is unlimited.
type incoming struct {
	limits   map[string]int64
	depth    int64         // -1: unlimited
	duration time.Duration // -1: not given
}

// parseBudget reads a Crewkube-Budget header such as "duration=40s, depth=2, toolCalls=10".
// Unknown keys are ignored, so a newer caller can send more.
func parseBudget(header string) (incoming, error) {
	in := incoming{limits: map[string]int64{}, depth: -1, duration: -1}
	for item := range strings.SplitSeq(header, ",") {
		if item = strings.TrimSpace(item); item == "" {
			continue
		}
		key, value, _ := strings.Cut(item, "=")
		if key == "duration" {
			d, err := time.ParseDuration(value)
			if err != nil || d < 0 {
				in.duration = -1
				return in, fmt.Errorf("%s: duration must be a duration such as 40s", budgetHeader)
			}
			in.duration = d
			continue
		}
		if key == dimCost {
			n, err := protocol.ParseAmount(value)
			if err != nil {
				return in, fmt.Errorf("%s: %w", budgetHeader, err)
			}
			in.limits[key] = n
			continue
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 0 {
			return in, fmt.Errorf("%s: %s must be a non-negative integer", budgetHeader, key)
		}
		switch key {
		case "depth":
			in.depth = n
		case dimModelCalls, dimTokens, dimToolCalls, dimAgentInvocations:
			in.limits[key] = n
		}
	}
	return in, nil
}

// parseUsed reads a Crewkube-Budget-Used header; ok is false when it is missing or invalid.
func parseUsed(header string) (map[string]int64, bool) {
	if header == "" {
		return nil, false
	}
	in, err := parseBudget(header)
	return in.limits, err == nil
}

// budget is what one run may still use across its call tree. A dimension without a limit is unlimited.
type budget struct {
	mu       sync.Mutex
	left     map[string]int64 // per limited dimension: the limit minus what is used and reserved
	used     map[string]int64 // own use plus the children's charged use, reported to the caller
	depth    int64            // peer levels still allowed below this agent; -1: unlimited
	inflight int64            // child calls holding a reservation
}

// newBudget applies the smaller of each own limit (0: none) and the incoming one.
func newBudget(own map[string]int64, ownDepth int64, in incoming) *budget {
	b := &budget{left: map[string]int64{}, used: map[string]int64{}, depth: ownDepth}
	for _, dim := range dimensions {
		l, limited := in.limits[dim]
		if o := own[dim]; o > 0 && (!limited || o < l) {
			l, limited = o, true
		}
		if limited {
			b.left[dim] = l
		}
	}
	if in.depth >= 0 && (b.depth < 0 || in.depth < b.depth) {
		b.depth = in.depth
	}
	return b
}

// errBudget is returned when a budget dimension is used up.
var errBudget = errors.New("budget used up")

// take charges one of a dimension before the work, or fails if that would exceed its limit.
func (b *budget) take(dim string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if l, limited := b.left[dim]; limited {
		if l < 1 {
			return fmt.Errorf("%w: %s", errBudget, dim)
		}
		b.left[dim] = l - 1
	}
	b.used[dim]++
	return nil
}

// charge records use known only afterwards, such as a model answer's tokens. It may overdraw the
// dimension; the next take or check then fails.
func (b *budget) charge(dim string, n int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, limited := b.left[dim]; limited {
		b.left[dim] -= n
	}
	b.used[dim] += n
}

// check fails if a limited dimension has nothing left.
func (b *budget) check(dim string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if l, limited := b.left[dim]; limited && l <= 0 {
		return fmt.Errorf("%w: %s", errBudget, dim)
	}
	return nil
}

// delegate charges one agent invocation for a peer call, or fails when no level or invocation is left.
func (b *budget) delegate() error {
	b.mu.Lock()
	depth := b.depth
	b.mu.Unlock()
	if depth == 0 {
		return fmt.Errorf("%w: no delegation depth left", errBudget)
	}
	return b.take(dimAgentInvocations)
}

// reserve carves a child's allotment out of what is left: share percent of it, or by default an equal
// share among the children in flight and the caller, which keeps one share for itself. Parallel
// calls each reserve before they start, so the tree never spends more than the root budget.
func (b *budget) reserve(share int64) map[string]int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inflight++
	allot := map[string]int64{}
	for dim, l := range b.left {
		n := max(l, 0) / (b.inflight + 1)
		if share > 0 {
			n = max(l, 0) * share / 100
		}
		allot[dim] = n
		b.left[dim] = l - n
	}
	return allot
}

// settle ends a child's reservation: it charges what the child reports, clamped to the allotment, and
// refunds the rest. Without a report the whole allotment stays charged.
func (b *budget) settle(allot, report map[string]int64, reported bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inflight--
	for _, dim := range dimensions {
		u := max(report[dim], 0)
		n, limited := allot[dim]
		switch {
		case limited && !reported:
			u = n
		case limited:
			u = min(u, n)
			b.left[dim] += n - u
		}
		b.used[dim] += u
	}
}

// childHeader is the Crewkube-Budget of a child call with the given allotment and remaining time.
func (b *budget) childHeader(allot map[string]int64, remaining time.Duration) string {
	parts := []string{fmt.Sprintf("duration=%dms", max(remaining.Milliseconds(), 0))}
	b.mu.Lock()
	if b.depth > 0 {
		parts = append(parts, fmt.Sprintf("depth=%d", b.depth-1))
	}
	b.mu.Unlock()
	for _, dim := range dimensions {
		if n, ok := allot[dim]; ok {
			parts = append(parts, dim+"="+headerValue(dim, n))
		}
	}
	return strings.Join(parts, ", ")
}

// usedHeader is the Crewkube-Budget-Used this gate reports on its answer.
func (b *budget) usedHeader() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	parts := make([]string, 0, len(dimensions))
	for _, dim := range dimensions {
		parts = append(parts, dim+"="+headerValue(dim, b.used[dim]))
	}
	return strings.Join(parts, ", ")
}

// headerValue writes a dimension's amount for a budget header: cost as a decimal, the others as counts.
func headerValue(dim string, n int64) string {
	if dim == dimCost {
		return protocol.FormatAmount(max(n, 0))
	}
	return strconv.FormatInt(n, 10)
}

// limit is a dimension's remaining amount for the runner's limits; 0 means unlimited.
func (b *budget) limit(dim string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	if l, limited := b.left[dim]; limited {
		return int(max(l, 0))
	}
	return 0
}

// newRunBudget is the budget of one call: the agent's own limits, lowered by the caller's budget.
func (g *Gate) newRunBudget(in incoming) *budget {
	p := g.currentPolicy() // its ceilings cap the agent's limits, so also every budget a caller sends
	own := map[string]int64{dimAgentInvocations: ceiling(int64(g.cfg.MaxAgentInvocations), int64(p.MaxAgentInvocations))}
	var l protocol.Limits
	if g.cfg.Limits != nil {
		l = *g.cfg.Limits
	}
	own[dimModelCalls] = ceiling(int64(l.ModelCalls), int64(p.Limits.ModelCalls))
	own[dimTokens] = ceiling(int64(l.Tokens), int64(p.Limits.Tokens))
	own[dimToolCalls] = ceiling(int64(l.ToolCalls), int64(p.Limits.ToolCalls))
	own[dimCost] = ceiling(g.cfg.MaxCost, p.MaxCost)
	depth := int64(-1)
	if d := g.cfg.MaxDelegationDepth; d != nil {
		depth = int64(*d)
	}
	if d := p.MaxDelegationDepth; d != nil && (depth < 0 || int64(*d) < depth) {
		depth = int64(*d)
	}
	return newBudget(own, depth, in)
}

// runnerLimits are the run's remaining limits for the runner (0002 §3.1), so it can stop in time;
// the gate enforces them either way.
func (b *budget) runnerLimits() *protocol.Limits {
	l := protocol.Limits{ModelCalls: b.limit(dimModelCalls), Tokens: b.limit(dimTokens), ToolCalls: b.limit(dimToolCalls)}
	if l == (protocol.Limits{}) {
		return nil
	}
	return &l
}

// overBudget ends the run with BudgetExceeded, whatever the runner makes of the refusal.
func (r *run) overBudget(w http.ResponseWriter, err error) {
	r.exceeded.CompareAndSwap(nil, err.Error())
	protocol.WriteProblem(w, http.StatusUnprocessableEntity, protocol.BudgetExceeded, err.Error())
}

// overBudgetDetail says why the run used up its budget; "" while it has not.
func (r *run) overBudgetDetail() string {
	d, _ := r.exceeded.Load().(string)
	return d
}

// countTokens charges a model answer's tokens and cost to the budget. It reads the usage of a JSON
// answer in either protocol (OpenAI's prompt and completion tokens, Anthropic's input and output
// tokens); a streamed answer is charged once it has passed (streamUsage).
func (g *Gate) countTokens(resp *http.Response, current *run) error {
	reported := resp.Header.Get(costHeader)
	if resp.StatusCode == http.StatusOK && strings.HasPrefix(resp.Header.Get("Content-Type"), eventStreamType) {
		resp.Body = &streamUsage{ReadCloser: resp.Body, current: current, gate: g, reported: reported}
		return nil
	}
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		return nil
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return err
	}
	var answer struct {
		Model string `json:"model"`
		Usage usage  `json:"usage"`
	}
	if json.Unmarshal(body, &answer) == nil {
		g.chargeAnswer(current, answer.Usage, reported)
		current.setServedModel(answer.Model)
	}
	return nil
}

// usage is a model answer's token counts in either protocol.
type usage struct {
	TotalTokens      int64 `json:"total_tokens"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	InputTokens      int64 `json:"input_tokens"`
	OutputTokens     int64 `json:"output_tokens"`
}

// chargeAnswer charges one model answer: its tokens, and its cost as a model gateway reports it or,
// without a report, as estimated from the model's price (0001 §6.4). An answer without either costs nothing.
func (g *Gate) chargeAnswer(current *run, u usage, reported string) {
	g.charge(current, u, reported, g.cfg.Pricing)
}

// charge charges tokens and cost of a model's answer at the given pricing (nil: no estimate).
func (g *Gate) charge(current *run, u usage, reported string, p *Pricing) {
	in, out := max(u.PromptTokens, u.InputTokens), max(u.CompletionTokens, u.OutputTokens)
	current.budget.charge(dimTokens, max(u.TotalTokens, in+out))
	cost, err := protocol.ParseAmount(strings.TrimSpace(reported))
	switch {
	case reported != "" && err != nil:
		slog.Warn("model gateway reported an invalid cost; estimating it", "error", err)
		fallthrough
	case reported == "":
		if p != nil {
			cost = int64(math.Ceil(float64(in)*p.Input + float64(out)*p.Output))
		}
	}
	if cost > 0 {
		current.budget.charge(dimCost, cost)
		current.cost.Add(cost)
		g.metrics.cost.Add(float64(cost) / 1e6)
	}
}

// noBudget is a call without a Crewkube-Budget header.
var noBudget = incoming{limits: map[string]int64{}, depth: -1, duration: -1}
