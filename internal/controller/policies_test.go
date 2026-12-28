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
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

func testPolicy(name string, change func(*crewkubev1alpha1.AgentPolicySpec)) crewkubev1alpha1.AgentPolicy {
	p := crewkubev1alpha1.AgentPolicy{Name: name, Namespace: "shop"}
	change(&p.Spec)
	return p
}

func TestPolicyMerge(t *testing.T) {
	a := testAgent()
	a.Spec.Limits = &crewkubev1alpha1.Limits{Budget: &crewkubev1alpha1.Budget{MaxModelCalls: new(int32(30)), MaxCost: "0.5"}}
	a.Spec.Interfaces = []crewkubev1alpha1.Interface{{Name: "ask", Version: "v1", InputSchema: jsonOf(askInput),
		OutputSchema: new(jsonOf(askOutput)), AllowedCallers: []crewkubev1alpha1.Caller{{ServiceAccount: "frontend"}},
		Guardrails: &crewkubev1alpha1.Guardrails{
			Input:  []crewkubev1alpha1.Guardrail{{Check: "pii", Action: "flag"}},
			Output: []crewkubev1alpha1.Guardrail{{CEL: "true"}},
		}}}
	e, err := effectiveConfig(a, testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	// The rule matches refund by name (it has an approval) and charge by its Service; lookup matches neither.
	a.Spec.Tools = []crewkubev1alpha1.Tool{
		{Name: "refund", Target: crewkubev1alpha1.ToolTarget{Service: &crewkubev1alpha1.ServiceTarget{
			ServiceRef: crewkubev1alpha1.ServiceRef{Name: "billing"}}},
			Approval: &crewkubev1alpha1.ToolApproval{Approvers: []crewkubev1alpha1.Caller{{ServiceAccount: "console"}}}},
		{Name: "charge", Target: crewkubev1alpha1.ToolTarget{Service: &crewkubev1alpha1.ServiceTarget{
			ServiceRef: crewkubev1alpha1.ServiceRef{Name: "billing"}}}},
		{Name: "lookup", Target: crewkubev1alpha1.ToolTarget{Agent: &crewkubev1alpha1.AgentTarget{Name: "orders"}}},
	}
	a.Spec.Interfaces[0].Session = &crewkubev1alpha1.Session{TTL: &metav1.Duration{Duration: 48 * time.Hour}} // only the spec counts
	policies := []crewkubev1alpha1.AgentPolicy{
		testPolicy("a", func(s *crewkubev1alpha1.AgentPolicySpec) {
			s.Models = &crewkubev1alpha1.ModelRule{Enforcement: crewkubev1alpha1.EnforcementHard,
				Allowed: []crewkubev1alpha1.AllowedModel{{Provider: "local"}}}
			s.Limits = &crewkubev1alpha1.LimitsRule{Enforcement: crewkubev1alpha1.EnforcementSoft,
				Budget: crewkubev1alpha1.Budget{MaxModelCalls: new(int32(20)), MaxDuration: &metav1.Duration{Duration: 2 * time.Minute},
					MaxCost: "0.4"}}
			s.Guardrails = &crewkubev1alpha1.Guardrails{Input: []crewkubev1alpha1.Guardrail{{Check: "pii", Action: "redact"}},
				Output: []crewkubev1alpha1.Guardrail{{Check: "secrets"}}}
		}),
		testPolicy("b", func(s *crewkubev1alpha1.AgentPolicySpec) {
			s.Models = &crewkubev1alpha1.ModelRule{Enforcement: crewkubev1alpha1.EnforcementSoft,
				Allowed: []crewkubev1alpha1.AllowedModel{{Provider: "local", Name: "qwen3:4b"}}}
			s.Limits = &crewkubev1alpha1.LimitsRule{Enforcement: crewkubev1alpha1.EnforcementHard,
				Budget: crewkubev1alpha1.Budget{MaxModelCalls: new(int32(40)), MaxToolCalls: new(int32(5)),
					MaxDuration: &metav1.Duration{Duration: 30 * time.Second}, MaxCost: "1"}}
			s.Sessions = &crewkubev1alpha1.SessionsRule{Enforcement: crewkubev1alpha1.EnforcementSoft,
				MaxTTL: metav1.Duration{Duration: 24 * time.Hour}}
			s.Approvals = &crewkubev1alpha1.ApprovalsRule{Enforcement: crewkubev1alpha1.EnforcementSoft,
				Tools: []string{"refund"}, Services: []string{"billing"}}
		}),
	}
	res := e.evaluatePolicies(a, policies, &references{})

	// a allows the model, b allows another one only: the intersection refuses it, under b's Soft rule.
	// a's ceiling of 20 model calls is below the Agent's 30: a violation of a's Soft rule; b's 40 is not.
	want := []string{"AgentPolicy a: limits rule, spec.limits.budget.maxModelCalls", "AgentPolicy a: limits rule, spec.limits.budget.maxCost",
		"AgentPolicy b: models rule, spec.model", "AgentPolicy b: sessions rule, spec.interfaces[0].session.ttl",
		"AgentPolicy b: approvals rule, spec.tools[1].approval"}
	if strings.Join(res.violations, "|") != strings.Join(want, "|") || len(res.hard) != 0 {
		t.Errorf("violations %q, hard %q", res.violations, res.hard)
	}
	f := res.file
	if f.TimeoutSeconds != 30 || f.Limits.ModelCalls != 20 || f.Limits.ToolCalls != 5 || f.MaxCost != 400_000 {
		t.Errorf("the lowest ceilings: %+v", f)
	}
	if *res.budget.MaxModelCalls != 20 || *res.budget.MaxToolCalls != 5 || res.budget.MaxDuration.Duration != 30*time.Second ||
		res.budget.MaxCost != "0.4" {
		t.Errorf("effective budget: %+v", res.budget)
	}
	g := f.Guardrails["ask/v1"]
	if b, _ := json.Marshal(g); string(b) != `{"input":[{"check":"pii","action":"redact"}],"output":[{"cel":"true"},{"check":"secrets"}]}` {
		t.Errorf("policy input first, output last, the stronger action of the same check: %s", b)
	}

	strict := testPolicy("c", func(s *crewkubev1alpha1.AgentPolicySpec) {
		s.Models = &crewkubev1alpha1.ModelRule{Enforcement: crewkubev1alpha1.EnforcementHard,
			Allowed: []crewkubev1alpha1.AllowedModel{{Provider: "other"}}}
	})
	if res := e.evaluatePolicies(a, []crewkubev1alpha1.AgentPolicy{strict}, &references{}); len(res.hard) != 1 {
		t.Errorf("a Hard rule: %v", res.hard)
	}
}

func TestCallersByLabel(t *testing.T) {
	g := guardAgent()
	g.Spec.Interfaces[0].AllowedCallers = []crewkubev1alpha1.Caller{{AgentSelector: &metav1.LabelSelector{
		MatchLabels: map[string]string{"team": "support"}}}}
	others := []crewkubev1alpha1.Agent{{Name: "a", Labels: map[string]string{"team": "support"}},
		{Name: "b", Labels: map[string]string{"team": "sales"}}, {Name: "prompt-guard", Labels: map[string]string{"team": "support"}}}
	g.Labels = map[string]string{"team": "support"}
	e, err := effectiveConfig(g, testProvider(), &references{namespaceAgents: others}, "r")
	if err != nil {
		t.Fatal(err)
	}
	if got := e.gate.Callers["check/v1"]; len(got) != 1 || got[0] != "system:serviceaccount:shop:a" {
		t.Errorf("only other Agents with the labels: %v", got)
	}
}

var _ = Describe("AgentPolicy", func() {
	policyFile := func(ns string) func() gate.PolicyFile {
		return func() gate.PolicyFile {
			var cm corev1.ConfigMap
			var f gate.PolicyFile
			if k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper-policy"}, &cm) == nil {
				_ = json.Unmarshal([]byte(cm.Data["policy.json"]), &f)
			}
			return f
		}
	}

	It("refuses a violating Agent change under Hard, suspends a running Agent after a policy change, and reports", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(deploymentOf(ns)).ShouldNot(BeNil())
		markAvailable(ns)
		good := configMapRef(deploymentOf(ns)())

		p := &crewkubev1alpha1.AgentPolicy{Name: "production", Namespace: ns, Spec: crewkubev1alpha1.AgentPolicySpec{
			Models: &crewkubev1alpha1.ModelRule{Enforcement: crewkubev1alpha1.EnforcementHard,
				Allowed: []crewkubev1alpha1.AllowedModel{{Provider: "local", Name: "qwen3:0.6b"}}},
			Guardrails: &crewkubev1alpha1.Guardrails{Input: []crewkubev1alpha1.Guardrail{{Check: "pii", Action: "redact"}}},
		}}
		Expect(k8sClient.Create(ctx, p)).To(Succeed())
		Eventually(condition(ns, condPolicyCompliant)).Should(hasReason(metav1.ConditionTrue, "Compliant"))
		Eventually(func() int { return len(policyFile(ns)().Guardrails["ask/v1"].Input) }).Should(Equal(1))
		Expect(configMapRef(deploymentOf(ns)())).To(Equal(good), "a policy change never rolls out")

		// An Agent change to another model is not rolled out.
		updateAgent(a, func(a *crewkubev1alpha1.Agent) { a.Spec.Model.Name = "qwen3:4b" })
		Eventually(condition(ns, condPolicyCompliant)).Should(hasReason(metav1.ConditionFalse, reasonPolicyViolation))
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionTrue, "LastConfiguration"))
		Expect(configMapRef(deploymentOf(ns)())).To(Equal(good))
		Expect(policyFile(ns)().Suspended).To(BeEmpty())

		// Soft rolls it out.
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
				return err
			}
			p.Spec.Models.Enforcement = crewkubev1alpha1.EnforcementSoft
			return k8sClient.Update(ctx, p)
		}).Should(Succeed())
		Eventually(func() string { return configMapRef(deploymentOf(ns)()) }).ShouldNot(Equal(good))
		Eventually(func() []crewkubev1alpha1.PolicyViolation {
			_ = k8sClient.Get(ctx, client.ObjectKeyFromObject(p), p)
			return p.Status.Violations
		}).Should(Equal([]crewkubev1alpha1.PolicyViolation{{Agent: "helper", Rule: ruleModels, Field: "spec.model",
			Enforcement: crewkubev1alpha1.EnforcementSoft}}))
		Expect(p.Status.MatchedAgents).To(Equal(int32(1)))

		// Back to Hard: the running Agent is suspended, without a rollout.
		running := configMapRef(deploymentOf(ns)())
		Eventually(func() error {
			if err := k8sClient.Get(ctx, client.ObjectKeyFromObject(p), p); err != nil {
				return err
			}
			p.Spec.Models.Enforcement = crewkubev1alpha1.EnforcementHard
			return k8sClient.Update(ctx, p)
		}).Should(Succeed())
		Eventually(func() string { return policyFile(ns)().Suspended }).Should(ContainSubstring("spec.model"))
		Eventually(condition(ns, condReady)).Should(hasReason(metav1.ConditionFalse, reasonPolicyViolation))
		Expect(configMapRef(deploymentOf(ns)())).To(Equal(running))

		Expect(k8sClient.Delete(ctx, p)).To(Succeed())
		Eventually(func() string { return policyFile(ns)().Suspended }).Should(BeEmpty())
		Eventually(condition(ns, condPolicyCompliant)).Should(BeNil())
	})
})

// models.serverTools caps model.serverTools: absent lists none; a models rule without allowed caps no model.
func TestPolicyServerTools(t *testing.T) {
	a := testAgent()
	rule := func(tools ...string) crewkubev1alpha1.AgentPolicy {
		return testPolicy("p", func(s *crewkubev1alpha1.AgentPolicySpec) {
			s.Models = &crewkubev1alpha1.ModelRule{Enforcement: crewkubev1alpha1.EnforcementSoft, ServerTools: tools}
		})
	}
	if v := policyViolations(new(rule()), a, nil, nil); len(v) != 0 {
		t.Errorf("no server tools: %v", v)
	}
	a.Spec.Model.ServerTools = []string{"web_search", "code_execution"}
	for p, want := range map[*crewkubev1alpha1.AgentPolicy]int{
		new(rule()): 1, new(rule("web_search")): 1, new(rule("code_execution", "web_search")): 0,
	} {
		v := policyViolations(p, a, nil, nil)
		if len(v) != want || want == 1 && v[0].Field != "spec.model.serverTools" {
			t.Errorf("%v: got %v", p.Spec.Models.ServerTools, v)
		}
	}
	e, err := effectiveConfig(a, testProvider(), nil, "r")
	if err != nil || !slices.Equal(e.agent.Model.ServerTools, a.Spec.Model.ServerTools) {
		t.Errorf("effective config: %v %v", e, err)
	}
}

// egress.allowedHosts names the hosts of the ToolProviders outside the cluster an Agent may use; tools
// on ToolProviders in the cluster are not its business.
func TestPolicyEgress(t *testing.T) {
	a := testAgent()
	a.Spec.Tools = []crewkubev1alpha1.Tool{
		{Name: "local", Target: crewkubev1alpha1.ToolTarget{ToolProvider: &crewkubev1alpha1.ToolProviderTarget{Name: "inside"}}},
		{Name: "find", Target: crewkubev1alpha1.ToolTarget{ToolProvider: &crewkubev1alpha1.ToolProviderTarget{Name: "search"}}},
	}
	providers := map[string]*crewkubev1alpha1.ToolProvider{
		"inside": {Spec: crewkubev1alpha1.ToolProviderSpec{URL: "http://mcp.tools.svc/mcp"}},
		"search": {Spec: crewkubev1alpha1.ToolProviderSpec{URL: "https://mcp.search.example/mcp"}},
	}
	for hosts, want := range map[string]int{"*.search.example": 0, "mcp.search.example:443": 0, "crm.example": 1} {
		p := testPolicy("p", func(s *crewkubev1alpha1.AgentPolicySpec) {
			s.Egress = &crewkubev1alpha1.EgressRule{Enforcement: crewkubev1alpha1.EnforcementHard, AllowedHosts: []string{hosts}}
		})
		v := policyViolations(&p, a, nil, providers)
		if len(v) != want || want == 1 && (v[0].Rule != ruleEgress || v[0].Field != "spec.tools[1]") {
			t.Errorf("%s: got %v", hosts, v)
		}
	}
}

func TestIssuerCallers(t *testing.T) {
	g := guardAgent()
	g.Spec.Interfaces[0].AllowedCallers = []crewkubev1alpha1.Caller{{ServiceAccount: "web"},
		{Issuer: &crewkubev1alpha1.IssuerCaller{Name: "login"}},
		{Issuer: &crewkubev1alpha1.IssuerCaller{Name: "partners", Groups: []string{"a", "b"}}}}
	var invalid *invalidSpec
	if _, err := effectiveConfig(g, testProvider(), &references{issuers: []string{"login"}}, "r"); !errors.As(err, &invalid) ||
		invalid.reason != "IssuerNotFound" || !strings.Contains(invalid.message, "partners") {
		t.Errorf("an issuer Helm does not name: %v", err)
	}
	e, err := effectiveConfig(g, testProvider(), &references{issuers: []string{"login", "partners"}}, "r")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"system:serviceaccount:shop:web", "issuer:login", "issuer:partners#a", "issuer:partners#b"}
	if got := e.gate.Callers["check/v1"]; !slices.Equal(got, want) {
		t.Errorf("callers: %v", got)
	}
}
