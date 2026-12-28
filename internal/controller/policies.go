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
	"slices"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8slabels "k8s.io/apimachinery/pkg/labels"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
)

const (
	condPolicyCompliant                  = "PolicyCompliant"
	reasonPolicyViolation                = "PolicyViolation"
	ruleModels, ruleLimits, ruleSessions = "models", "limits", "sessions"
	ruleApprovals                        = "approvals"
	ruleMemory                           = "memory"
	ruleEgress                           = "egress"
)

// policiesFor lists the AgentPolicies of the Agent's namespace that cover it, by name (0001 §7.4).
func policiesFor(ctx context.Context, c client.Reader, a *crewkubev1alpha1.Agent) ([]crewkubev1alpha1.AgentPolicy, error) {
	var list crewkubev1alpha1.AgentPolicyList
	if err := c.List(ctx, &list, client.InNamespace(a.Namespace)); err != nil {
		return nil, err
	}
	var out []crewkubev1alpha1.AgentPolicy
	for _, p := range list.Items {
		if selects(&p.Spec.AgentSelector, a.Labels) {
			out = append(out, p)
		}
	}
	slices.SortFunc(out, func(x, y crewkubev1alpha1.AgentPolicy) int { return strings.Compare(x.Name, y.Name) })
	return out, nil
}

// selects reports whether a label selector picks an object with these labels; an invalid one picks none.
func selects(s *metav1.LabelSelector, labels map[string]string) bool {
	sel, err := metav1.LabelSelectorAsSelector(s)
	return err == nil && sel.Matches(k8slabels.Set(labels))
}

// budgetFields are the budget's fields as numbers (durations in nanoseconds, cost in millionths), for ceilings.
var budgetFields = []struct {
	name string
	get  func(*crewkubev1alpha1.Budget) (int64, bool)
	set  func(*crewkubev1alpha1.Budget, int64)
}{
	{"maxDuration", func(b *crewkubev1alpha1.Budget) (int64, bool) {
		if b.MaxDuration == nil {
			return 0, false
		}
		return int64(b.MaxDuration.Duration), true
	}, func(b *crewkubev1alpha1.Budget, v int64) {
		b.MaxDuration = &metav1.Duration{Duration: time.Duration(v)}
	}},
	int32Field("maxDelegationDepth", func(b *crewkubev1alpha1.Budget) **int32 { return &b.MaxDelegationDepth }),
	int32Field("maxAgentInvocations", func(b *crewkubev1alpha1.Budget) **int32 { return &b.MaxAgentInvocations }),
	int32Field("maxModelCalls", func(b *crewkubev1alpha1.Budget) **int32 { return &b.MaxModelCalls }),
	{"maxTokens", func(b *crewkubev1alpha1.Budget) (int64, bool) {
		if b.MaxTokens == nil {
			return 0, false
		}
		return *b.MaxTokens, true
	}, func(b *crewkubev1alpha1.Budget, v int64) { b.MaxTokens = new(v) }},
	int32Field("maxToolCalls", func(b *crewkubev1alpha1.Budget) **int32 { return &b.MaxToolCalls }),
	{"maxCost", func(b *crewkubev1alpha1.Budget) (int64, bool) {
		v, err := protocol.ParseAmount(b.MaxCost)
		return v, err == nil // empty is unset; the CRD's pattern admits only amounts
	}, func(b *crewkubev1alpha1.Budget, v int64) { b.MaxCost = protocol.FormatAmount(v) }},
}

func int32Field(name string, f func(*crewkubev1alpha1.Budget) **int32) struct {
	name string
	get  func(*crewkubev1alpha1.Budget) (int64, bool)
	set  func(*crewkubev1alpha1.Budget, int64)
} {
	return struct {
		name string
		get  func(*crewkubev1alpha1.Budget) (int64, bool)
		set  func(*crewkubev1alpha1.Budget, int64)
	}{name, func(b *crewkubev1alpha1.Budget) (int64, bool) {
		if p := *f(b); p != nil {
			return int64(*p), true
		}
		return 0, false
	}, func(b *crewkubev1alpha1.Budget, v int64) { *f(b) = new(int32(v)) }}
}

func ownBudget(a *crewkubev1alpha1.Agent) *crewkubev1alpha1.Budget {
	if a.Spec.Limits != nil && a.Spec.Limits.Budget != nil {
		return a.Spec.Limits.Budget
	}
	return &crewkubev1alpha1.Budget{}
}

// limitsViolations are the Agent's own limits above the rule's ceilings.
func limitsViolations(l *crewkubev1alpha1.LimitsRule, a *crewkubev1alpha1.Agent) []string {
	var out []string
	own := ownBudget(a)
	for _, f := range budgetFields {
		ceil, ok := f.get(&l.Budget)
		if v, set := f.get(own); ok && set && v > ceil {
			out = append(out, "spec.limits.budget."+f.name)
		}
	}
	if c := l.MaxArtifactBytes; c != nil && c.Value() < maxArtifactBytes(a) {
		out = append(out, "spec.limits.maxArtifactBytes")
	}
	return out
}

// maxArtifactBytes is the Agent's own artifact limit, or the default.
func maxArtifactBytes(a *crewkubev1alpha1.Agent) int64 {
	if a.Spec.Limits != nil && a.Spec.Limits.MaxArtifactBytes != nil {
		return a.Spec.Limits.MaxArtifactBytes.Value()
	}
	return gate.DefaultMaxArtifactBytes
}

// policyViolations are the rules of one policy an Agent's own spec violates. Required guardrails are
// always applied, so they are never violated.
// memories are the bounds of the Agent's memories by name, for the memory rule; providers are the
// namespace's ToolProviders by name, for the egress rule.
func policyViolations(p *crewkubev1alpha1.AgentPolicy, a *crewkubev1alpha1.Agent,
	memories map[string]memoryBound, providers map[string]*crewkubev1alpha1.ToolProvider) []crewkubev1alpha1.PolicyViolation {
	var out []crewkubev1alpha1.PolicyViolation
	add := func(rule, field string, e crewkubev1alpha1.Enforcement) {
		out = append(out, crewkubev1alpha1.PolicyViolation{Agent: a.Name, Rule: rule, Field: field, Enforcement: e})
	}
	if m := p.Spec.Models; m != nil {
		if len(m.Allowed) > 0 && !slices.ContainsFunc(m.Allowed, func(x crewkubev1alpha1.AllowedModel) bool {
			return x.Provider == a.Spec.Model.Provider && (x.Name == "" || x.Name == a.Spec.Model.Name)
		}) {
			add(ruleModels, "spec.model", m.Enforcement)
		}
		if slices.ContainsFunc(a.Spec.Model.ServerTools, func(t string) bool { return !slices.Contains(m.ServerTools, t) }) {
			add(ruleModels, "spec.model.serverTools", m.Enforcement)
		}
	}
	if l := p.Spec.Limits; l != nil {
		for _, field := range limitsViolations(l, a) {
			add(ruleLimits, field, l.Enforcement)
		}
	}
	if s := p.Spec.Sessions; s != nil {
		for i, in := range a.Spec.Interfaces {
			if in.Session == nil {
				continue
			}
			ttl := defaultSessionTTL
			if in.Session.TTL != nil {
				ttl = in.Session.TTL.Duration
			}
			if ttl > s.MaxTTL.Duration {
				add(ruleSessions, fmt.Sprintf("spec.interfaces[%d].session.ttl", i), s.Enforcement)
			}
		}
	}
	if r := p.Spec.Approvals; r != nil {
		for i, t := range a.Spec.Tools {
			if t.Approval == nil && approvalRequired(r, &t) {
				add(ruleApprovals, fmt.Sprintf("spec.tools[%d].approval", i), r.Enforcement)
			}
		}
	}
	if r := p.Spec.Memory; r != nil {
		for i, m := range a.Spec.Memory {
			b, ok := memories[m.Name]
			if ok && (r.MaxRetention != nil && b.ttl > r.MaxRetention.Duration ||
				r.MaxRecords != nil && (b.maxRecords == 0 || b.maxRecords > int(*r.MaxRecords))) {
				add(ruleMemory, fmt.Sprintf("spec.memory[%d]", i), r.Enforcement)
			}
		}
	}
	if r := p.Spec.Runtime; r != nil && runtimeViolation(r, a) {
		add(ruleRuntime, "spec.workload.runtimeClassName", r.Enforcement)
	}
	if r := p.Spec.Egress; r != nil {
		for _, i := range egressViolations(r, a, providers) {
			add(ruleEgress, fmt.Sprintf("spec.tools[%d]", i), r.Enforcement)
		}
	}
	return out
}

// egressViolations are the indexes of the Agent's tools on a ToolProvider outside the cluster whose
// host the rule does not allow.
func egressViolations(r *crewkubev1alpha1.EgressRule, a *crewkubev1alpha1.Agent,
	providers map[string]*crewkubev1alpha1.ToolProvider) []int {
	var out []int
	for i, t := range a.Spec.Tools {
		if t.Target.ToolProvider == nil {
			continue
		}
		if tp := providers[t.Target.ToolProvider.Name]; tp != nil && outside(tp) && !gate.EgressHostAllowed(r.AllowedHosts, tp.Spec.URL) {
			out = append(out, i)
		}
	}
	return out
}

// memoryBound is a memory's retention and maxRecords (0 without), for the memory rule.
type memoryBound struct {
	ttl        time.Duration
	maxRecords int
}

// memoryBounds are the bounds of a namespace's memories by name, defaults applied.
func memoryBounds(memories []crewkubev1alpha1.AgentMemory) map[string]memoryBound {
	out := map[string]memoryBound{}
	for _, m := range memories {
		b := memoryBound{ttl: defaultMemoryTTL}
		if r := m.Spec.Retention; r != nil && r.TTL != nil {
			b.ttl = r.TTL.Duration
		}
		if m.Spec.MaxRecords != nil {
			b.maxRecords = int(*m.Spec.MaxRecords)
		}
		out[m.Name] = b
	}
	return out
}

// maxRetention is the lowest memory.maxRetention of the policies in seconds, or 0 without one.
func maxRetention(policies []crewkubev1alpha1.AgentPolicy) int {
	low := 0
	for _, p := range policies {
		if r := p.Spec.Memory; r != nil && r.MaxRetention != nil {
			if c := int(r.MaxRetention.Duration / time.Second); low == 0 || c < low {
				low = c
			}
		}
	}
	return low
}

// maxMemoryRecords is the lowest memory.maxRecords of the policies, or 0 without one.
func maxMemoryRecords(policies []crewkubev1alpha1.AgentPolicy) int {
	low := 0
	for _, p := range policies {
		if r := p.Spec.Memory; r != nil && r.MaxRecords != nil {
			if c := int(*r.MaxRecords); low == 0 || c < low {
				low = c
			}
		}
	}
	return low
}

// approvalRequired reports whether the rule matches the tool, by name or by its target.
func approvalRequired(r *crewkubev1alpha1.ApprovalsRule, t *crewkubev1alpha1.Tool) bool {
	target := t.Target
	return slices.Contains(r.Tools, t.Name) ||
		target.Agent != nil && slices.Contains(r.Agents, target.Agent.Name) ||
		target.Service != nil && slices.Contains(r.Services, target.Service.ServiceRef.Name) ||
		target.ToolProvider != nil && slices.Contains(r.ToolProviders, target.ToolProvider.Name)
}

// policyResult is what the covering policies make of an Agent.
type policyResult struct {
	names      []string
	violations []string // "AgentPolicy <name>: <rule> rule, <field>"
	hard       []string // the violations of Hard rules
	file       gate.PolicyFile
	budget     *crewkubev1alpha1.Budget // the Agent's budget under the ceilings
	// gatedBy names the policies that require evaluations before a rollout.
	gatedBy []string
}

// lowerCeilings lowers the merged ceilings to a limits rule's.
func lowerCeilings(ceil *crewkubev1alpha1.Budget, file *gate.PolicyFile, l *crewkubev1alpha1.LimitsRule) {
	if c := l.MaxArtifactBytes; c != nil && (file.MaxArtifactBytes == 0 || c.Value() < file.MaxArtifactBytes) {
		file.MaxArtifactBytes = c.Value()
	}
	for _, f := range budgetFields {
		v, ok := f.get(&l.Budget)
		if old, set := f.get(ceil); ok && (!set || v < old) {
			f.set(ceil, v)
		}
	}
}

// evaluatePolicies merges the covering policies (the most restrictive wins) into the gate's policy file:
// the lowest ceilings, the required guardrails with the Agent's own, and the guard agents they name.
func (e *effective) evaluatePolicies(a *crewkubev1alpha1.Agent, policies []crewkubev1alpha1.AgentPolicy,
	refs *references) *policyResult {
	res := &policyResult{}
	ceil := &crewkubev1alpha1.Budget{}
	var required []*crewkubev1alpha1.Guardrails
	bounds := map[string]memoryBound{}
	for _, m := range e.gate.Memories {
		bounds[m.Name] = memoryBound{ttl: time.Duration(m.TTLSeconds) * time.Second, maxRecords: m.Capacity}
	}
	res.file.MemoryMaxRetentionSeconds = maxRetention(policies)
	res.file.MemoryMaxRecords = maxMemoryRecords(policies)
	for i := range policies {
		p := &policies[i]
		res.names = append(res.names, p.Name)
		for _, v := range policyViolations(p, a, bounds, refs.toolProviders) {
			msg := fmt.Sprintf("AgentPolicy %s: %s rule, %s", p.Name, v.Rule, v.Field)
			res.violations = append(res.violations, msg)
			if v.Enforcement == crewkubev1alpha1.EnforcementHard {
				res.hard = append(res.hard, msg)
			}
		}
		if l := p.Spec.Limits; l != nil {
			lowerCeilings(ceil, &res.file, l)
		}
		if p.Spec.Guardrails != nil {
			required = append(required, p.Spec.Guardrails)
		}
	}
	res.gatedBy = gatingPolicies(policies)

	res.budget = &crewkubev1alpha1.Budget{}
	own := ownBudget(a)
	for _, f := range budgetFields {
		v, set := f.get(own)
		if !set && f.name == "maxDuration" {
			v, set = int64(defaultTimeout), true
		}
		if c, ok := f.get(ceil); ok && (!set || c < v) {
			v, set = c, true
		}
		if set {
			f.set(res.budget, v)
		}
	}
	if ceil.MaxDuration != nil {
		res.file.TimeoutSeconds = int(ceil.MaxDuration.Round(time.Second) / time.Second)
	}
	n := func(v *int32) int {
		if v == nil {
			return 0
		}
		return int(*v)
	}
	res.file.Limits = protocol.Limits{ModelCalls: n(ceil.MaxModelCalls), ToolCalls: n(ceil.MaxToolCalls)}
	if ceil.MaxTokens != nil {
		res.file.Limits.Tokens = int(*ceil.MaxTokens)
	}
	if ceil.MaxDelegationDepth != nil {
		res.file.MaxDelegationDepth = new(int(*ceil.MaxDelegationDepth))
	}
	res.file.MaxAgentInvocations = n(ceil.MaxAgentInvocations)
	res.file.MaxCost, _ = protocol.ParseAmount(ceil.MaxCost)

	if len(required) > 0 {
		res.file.Guardrails = map[string]*crewkubev1alpha1.Guardrails{}
		for key := range e.gate.Callers {
			res.file.Guardrails[key] = mergeGuardrails(e.gate.Guardrails[key], required)
		}
		for _, g := range required {
			for _, r := range slices.Concat(g.Input, g.Output, g.ToolResults) {
				if r.Agent == "" {
					continue
				}
				// A guard that does not resolve is left out: the gate then blocks, as for one that does not answer.
				if key, target, err := resolveGuard(a, r, refs); err == nil {
					if res.file.Guards == nil {
						res.file.Guards = map[string]gate.Guard{}
					}
					res.file.Guards[key] = target
				}
			}
		}
	}
	return res
}

// mergeGuardrails puts required guardrails around an Agent's own: input and tool-result guardrails first,
// so redaction precedes the rest, output guardrails last, so the admin has the final say. The same check
// twice keeps the stronger action, block over redact over flag.
func mergeGuardrails(own *crewkubev1alpha1.Guardrails, required []*crewkubev1alpha1.Guardrails) *crewkubev1alpha1.Guardrails {
	if own == nil {
		own = &crewkubev1alpha1.Guardrails{}
	}
	var in, out, results []crewkubev1alpha1.Guardrail
	for _, g := range required {
		in, out, results = append(in, g.Input...), append(out, g.Output...), append(results, g.ToolResults...)
	}
	return &crewkubev1alpha1.Guardrails{
		Input:       strongest(append(in, own.Input...)),
		Output:      strongest(append(slices.Clone(own.Output), out...)),
		ToolResults: strongest(append(results, own.ToolResults...)),
	}
}

func strongest(list []crewkubev1alpha1.Guardrail) []crewkubev1alpha1.Guardrail {
	rank := map[string]int{"flag": 1, "redact": 2, "block": 3, "": 3}
	var out []crewkubev1alpha1.Guardrail
	keys := []string{}
	for _, r := range list {
		bare := r
		bare.Action = ""
		b, _ := json.Marshal(bare)
		if i := slices.Index(keys, string(b)); i >= 0 {
			if rank[r.Action] > rank[out[i].Action] {
				out[i].Action = r.Action
			}
			continue
		}
		keys, out = append(keys, string(b)), append(out, r)
	}
	return out
}

// policyGuardAgents names the guard agents the policies' guardrails call.
func policyGuardAgents(policies []crewkubev1alpha1.AgentPolicy) []string {
	var names []string
	for _, p := range policies {
		if g := p.Spec.Guardrails; g != nil {
			for _, r := range slices.Concat(g.Input, g.Output, g.ToolResults) {
				if r.Agent != "" && !slices.Contains(names, r.Agent) {
					names = append(names, r.Agent)
				}
			}
		}
	}
	return names
}

// callsByLabel reports whether an interface allows callers by agentSelector.
func callsByLabel(spec *crewkubev1alpha1.AgentSpec) bool {
	for _, in := range interfacesOf(spec) {
		if slices.ContainsFunc(in.AllowedCallers, func(c crewkubev1alpha1.Caller) bool { return c.AgentSelector != nil }) {
			return true
		}
	}
	return false
}

// applyPolicies reports the policies in the Agent's status. A Hard violation by a changed Agent stops
// the rollout (done: the previous revision keeps serving); by the Agent already running, after a policy
// change, it suspends the agent: suspend says why (0001 §7.4).
func (r *AgentReconciler) applyPolicies(ctx context.Context, a *crewkubev1alpha1.Agent, e *effective,
	status *crewkubev1alpha1.AgentStatus, set func(t string, ok bool, reason, msg string)) (suspend string, done bool) {
	p := e.policy
	observeCompliance(client.ObjectKeyFromObject(a), len(p.names) > 0, len(p.violations) == 0)
	status.Policies, status.EffectiveBudget = p.names, nil
	if len(p.names) == 0 {
		meta.RemoveStatusCondition(&status.Conditions, condPolicyCompliant)
		return "", false
	}
	status.EffectiveBudget = p.budget
	if len(p.violations) == 0 {
		set(condPolicyCompliant, true, "Compliant", "covered by AgentPolicy "+strings.Join(p.names, ", "))
		return "", false
	}
	set(condPolicyCompliant, false, reasonPolicyViolation, strings.Join(p.violations, "; "))
	if len(p.hard) == 0 {
		return "", false
	}
	if e.digest == a.Status.ConfigDigest {
		return strings.Join(p.hard, "; "), false
	}
	ready, reason, msg := r.workloadReady(ctx, a)
	set(condWorkloadReady, ready, reason, msg)
	why := "the current spec is not applied, it violates " + strings.Join(p.hard, "; ")
	if ready {
		set(condReady, true, "LastConfiguration", "serving the last valid configuration; "+why)
	} else {
		set(condReady, false, reasonPolicyViolation, why)
	}
	return "", true
}

// AgentPolicyReconciler reports the Agents each policy covers and their violations of it.
type AgentPolicyReconciler struct {
	client.Client
}

// +kubebuilder:rbac:groups=crewkube.com,resources=agentpolicies,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=agentpolicies/status,verbs=get;update;patch

// Reconcile writes the policy's status.
func (r *AgentPolicyReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var p crewkubev1alpha1.AgentPolicy
	if err := r.Get(ctx, req.NamespacedName, &p); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(p.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	// shortcut: a changed AgentMemory ttl or maxRecords shows here at the next policy or Agent change, not at once.
	var memories crewkubev1alpha1.AgentMemoryList
	if err := r.List(ctx, &memories, client.InNamespace(p.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	bounds := memoryBounds(memories.Items)
	// shortcut: like the ttls, a changed ToolProvider url shows here at the next policy or Agent change.
	var tps crewkubev1alpha1.ToolProviderList
	if err := r.List(ctx, &tps, client.InNamespace(p.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	providers := map[string]*crewkubev1alpha1.ToolProvider{}
	for i := range tps.Items {
		providers[tps.Items[i].Name] = &tps.Items[i]
	}
	p.Status = crewkubev1alpha1.AgentPolicyStatus{ObservedGeneration: p.Generation}
	for i := range agents.Items {
		if selects(&p.Spec.AgentSelector, agents.Items[i].Labels) {
			p.Status.MatchedAgents++
			p.Status.Violations = append(p.Status.Violations, policyViolations(&p, &agents.Items[i], bounds, providers)...)
		}
	}
	return ctrl.Result{}, client.IgnoreNotFound(r.Status().Update(ctx, &p))
}

// SetupWithManager reconciles a policy when it or an Agent of its namespace changes.
func (r *AgentPolicyReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.AgentPolicy{}).
		Watches(&crewkubev1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(r.policiesOf)).
		Named("agentpolicy").
		Complete(r)
}

func (r *AgentPolicyReconciler) policiesOf(ctx context.Context, o client.Object) []reconcile.Request {
	var policies crewkubev1alpha1.AgentPolicyList
	if err := r.List(ctx, &policies, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(policies.Items))
	for _, p := range policies.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&p)})
	}
	return reqs
}
