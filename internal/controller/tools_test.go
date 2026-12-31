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
	"errors"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

const lookupInput = `{"type":"object","properties":{"orderId":{"type":"string"}},"required":["orderId"]}`

func toolAgent() *crewkubev1beta1.Agent {
	a := testAgent()
	a.Spec.Tools = []crewkubev1beta1.Tool{
		{Name: "summarize", Description: "Summarize logs.", Target: crewkubev1beta1.ToolTarget{
			Agent: &crewkubev1beta1.AgentTarget{Name: "log-summary"}}},
		{Name: "lookupOrder", Description: "Look up an order.", Target: crewkubev1beta1.ToolTarget{
			Service: &crewkubev1beta1.ServiceTarget{
				ServiceRef: crewkubev1beta1.ServiceRef{Name: "orders", Port: intstr.FromString("http")}, Path: "/orders/lookup",
				InputSchema: apiextensionsv1.JSON{Raw: []byte(lookupInput)}}}},
	}
	return a
}

func toolRefs() *references {
	peer := testAgent()
	peer.Name = "log-summary"
	return &references{
		agents:   map[string]*crewkubev1beta1.Agent{"log-summary": peer},
		services: map[string]*corev1.Service{"orders": {Name: "orders", Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{{Name: "http", Port: 8080}}}}},
	}
}

func TestGETServiceTools(t *testing.T) {
	a := toolAgent()
	a.Spec.Tools = a.Spec.Tools[1:]
	a.Spec.Tools[0].Target.Service.Method = "GET"
	e, err := effectiveConfig(a, testProvider(), toolRefs(), "r")
	if err != nil || e.gate.Tools[0].Method != "GET" {
		t.Fatalf("a GET with scalar arguments: %v", err)
	}
	a.Spec.Tools[0].Target.Service.InputSchema.Raw = []byte(`{"type":"object","properties":{"order":{"type":"object"}}}`)
	var invalid *invalidSpec
	if _, err := effectiveConfig(a, testProvider(), toolRefs(), "r"); !errors.As(err, &invalid) || invalid.reason != "InvalidSchema" {
		t.Errorf("a GET whose argument has no query form: %v", err)
	}
}

func TestToolsResolveToTheirTargets(t *testing.T) {
	a := toolAgent()
	a.Spec.Limits = &crewkubev1beta1.Limits{Budget: &crewkubev1beta1.Budget{MaxToolCalls: new(int32(5)),
		MaxDelegationDepth: new(int32(0)), MaxAgentInvocations: new(int32(7))}}
	a.Spec.Tools[0].BudgetShare = new(int32(30))
	e, err := effectiveConfig(a, testProvider(), toolRefs(), "r")
	if err != nil {
		t.Fatal(err)
	}
	if d := e.gate.MaxDelegationDepth; d == nil || *d != 0 || e.gate.MaxAgentInvocations != 7 {
		t.Errorf("call tree limits: depth %v, invocations %d", d, e.gate.MaxAgentInvocations)
	}
	tools := e.gate.Tools
	if len(tools) != 2 {
		t.Fatalf("tools: %+v", tools)
	}
	peer, svc := tools[0], tools[1]
	if peer.URL != "http://log-summary.shop.svc/v1/interfaces/ask/v1" || peer.Method != "POST" ||
		string(peer.InputSchema) != string(askInput) || peer.TokenFile != serviceAccountDir+peerTokenFile ||
		!peer.Peer || peer.BudgetShare != 30 || svc.Peer {
		t.Errorf("peer tool: %+v", peer)
	}
	if svc.URL != "http://orders.shop.svc:8080/orders/lookup" || svc.Method != "POST" ||
		svc.TokenFile != serviceAccountDir+"service-token-orders" || len(svc.OutputSchema) != 0 {
		t.Errorf("service tool: %+v", svc)
	}
	if e.gate.Limits == nil || e.gate.Limits.ToolCalls != 5 {
		t.Errorf("limits: %+v", e.gate.Limits)
	}

	objs, err := render(e, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	audiences := map[string]string{}
	for _, o := range objs {
		if d, ok := o.(*appsv1.Deployment); ok {
			for _, s := range d.Spec.Template.Spec.Volumes[0].Projected.Sources {
				if s.ServiceAccountToken != nil {
					audiences[s.ServiceAccountToken.Path] = s.ServiceAccountToken.Audience
				}
			}
		}
	}
	if audiences[peerTokenFile] != "crewkube.com/shop" || audiences["service-token-orders"] != "crewkube.com/shop/orders" {
		t.Errorf("token audiences: %v", audiences)
	}

	without, _ := effectiveConfig(testAgent(), testProvider(), nil, "r")
	if without.digest == e.digest {
		t.Error("tools must be part of the configuration digest")
	}
}

func TestToolsRefused(t *testing.T) {
	for _, tc := range []struct {
		name, reason, message string
		change                func(*crewkubev1beta1.Agent, *references)
	}{
		{"missing peer", "ToolTargetNotFound", "Agent log-summary does not exist",
			func(_ *crewkubev1beta1.Agent, r *references) { delete(r.agents, "log-summary") }},
		{"missing interface", "ToolTargetNotFound", "Agent log-summary has no interface summarize/v2",
			func(a *crewkubev1beta1.Agent, _ *references) {
				a.Spec.Tools[0].Target.Agent.Interface, a.Spec.Tools[0].Target.Agent.Version = "summarize", "v2"
			}},
		{"missing service", "ToolTargetNotFound", "Service orders does not exist",
			func(_ *crewkubev1beta1.Agent, r *references) { delete(r.services, "orders") }},
		{"missing port", "ToolTargetNotFound", "Service orders has no port 9000",
			func(a *crewkubev1beta1.Agent, _ *references) {
				a.Spec.Tools[1].Target.Service.ServiceRef.Port = intstr.FromInt32(9000)
			}},
		{"itself", "InvalidTool", "an agent cannot call itself",
			func(a *crewkubev1beta1.Agent, r *references) {
				a.Spec.Tools[0].Target.Agent.Name = a.Name
				r.agents[a.Name] = a
			}},
		{"pinned not declared", "InvalidTool", "pinned tool refund is not declared",
			func(a *crewkubev1beta1.Agent, _ *references) {
				a.Spec.ToolSearch = &crewkubev1beta1.ToolSearch{Threshold: 1, Pinned: []string{"refund"}}
			}},
		{"bad schema", "InvalidTool", "tool lookupOrder: input schema",
			func(a *crewkubev1beta1.Agent, _ *references) {
				a.Spec.Tools[1].Target.Service.InputSchema.Raw = []byte(`{"type":"nonsense"}`)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, refs := toolAgent(), toolRefs()
			tc.change(a, refs)
			_, err := effectiveConfig(a, testProvider(), refs, "r")
			var invalid *invalidSpec
			if !errors.As(err, &invalid) || invalid.reason != tc.reason || !strings.Contains(invalid.message, tc.message) {
				t.Errorf("got %v", err)
			}
		})
	}
}

func TestSkillRequiresADeclaredTool(t *testing.T) {
	a, refs := toolAgent(), toolRefs()
	a.Spec.Skills = []crewkubev1beta1.SkillRef{{Name: "incident-triage"}}
	s := testSkill()
	s.Spec.Requires = &crewkubev1beta1.SkillRequirements{Tools: []string{"lookupOrder"}}
	refs.skills = map[string]*crewkubev1beta1.Skill{s.Name: s}
	if _, err := effectiveConfig(a, testProvider(), refs, "r"); err != nil {
		t.Errorf("a declared required tool: %v", err)
	}
	s.Spec.Requires.Tools = []string{"refundOrder"}
	var invalid *invalidSpec
	if _, err := effectiveConfig(a, testProvider(), refs, "r"); !errors.As(err, &invalid) || invalid.reason != "SkillToolMissing" {
		t.Errorf("an undeclared required tool: %v", err)
	}
}

func readyToolProvider(name string) *crewkubev1beta1.ToolProvider {
	return &crewkubev1beta1.ToolProvider{
		Name: name, Namespace: "shop", Generation: 2,
		Spec: crewkubev1beta1.ToolProviderSpec{Protocol: crewkubev1beta1.ProtocolMCP},
		Status: crewkubev1beta1.ToolProviderStatus{Address: "http://" + name + ".shop.svc:80/mcp", Conditions: []metav1.Condition{
			{Type: condReady, Status: metav1.ConditionTrue, ObservedGeneration: 2}}},
	}
}

func mcpAgent(pinned bool) *crewkubev1beta1.Agent {
	a := testAgent()
	target := &crewkubev1beta1.ToolProviderTarget{Name: "github", Tool: "search_issues"}
	if pinned {
		target.InputSchema = &apiextensionsv1.JSON{Raw: []byte(lookupInput)}
	}
	a.Spec.Tools = []crewkubev1beta1.Tool{{Name: "searchIssues", Description: "Search issues.",
		Target: crewkubev1beta1.ToolTarget{ToolProvider: target}}}
	return a
}

func TestToolProviderTool(t *testing.T) {
	refs := &references{toolProviders: map[string]*crewkubev1beta1.ToolProvider{"github": readyToolProvider("github")}}
	e, err := effectiveConfig(mcpAgent(false), testProvider(), refs, "r")
	if err != nil {
		t.Fatal(err)
	}
	tl := e.gate.Tools[0]
	if tl.URL != "http://github.shop.svc:80/mcp" || tl.MCP == nil || tl.MCP.Provider != "github" || tl.MCP.Tool != "search_issues" ||
		len(tl.InputSchema) != 0 || tl.TokenFile != serviceAccountDir+"toolprovider-token-github" {
		t.Errorf("tool: %+v", tl)
	}
	if e.toolAudiences["toolprovider-token-github"] != "crewkube.com/shop/github" {
		t.Errorf("audiences: %v", e.toolAudiences)
	}
	pinned, err := effectiveConfig(mcpAgent(true), testProvider(), refs, "r")
	if err != nil || string(pinned.gate.Tools[0].InputSchema) != lookupInput {
		t.Errorf("pinned: %v %s", err, pinned.gate.Tools[0].InputSchema)
	}

	// agentToken: the token in another header, or none.
	refs.toolProviders["github"].Spec.AgentToken = &crewkubev1beta1.ToolAgentToken{Header: "Crewkube-Agent-Token"}
	e, err = effectiveConfig(mcpAgent(false), testProvider(), refs, "r")
	if tl := e.gate.Tools[0]; err != nil || tl.TokenFile != serviceAccountDir+"toolprovider-token-github" || tl.MCP.CredentialHeader != "Crewkube-Agent-Token" {
		t.Errorf("token in a header: %v %+v", err, tl)
	}
	refs.toolProviders["github"].Spec.AgentToken = &crewkubev1beta1.ToolAgentToken{Omit: true}
	e, err = effectiveConfig(mcpAgent(false), testProvider(), refs, "r")
	if tl := e.gate.Tools[0]; err != nil || tl.TokenFile != "" || e.toolAudiences["toolprovider-token-github"] != "" {
		t.Errorf("no token: %v %+v %v", err, tl, e.toolAudiences)
	}
	refs.toolProviders["github"].Spec.AgentToken = nil

	// A credential replaces the token and reaches the gate as a Secret projection.
	refs.toolProviders["github"].Spec.CredentialRef = &crewkubev1beta1.ToolCredentialRef{Name: "gh", Key: "token", Header: "X-Api-Key"}
	e, err = effectiveConfig(mcpAgent(false), testProvider(), refs, "r")
	if err != nil {
		t.Fatal(err)
	}
	if tl := e.gate.Tools[0]; tl.TokenFile != serviceAccountDir+"toolprovider-credential-github" || tl.MCP.CredentialHeader != "X-Api-Key" ||
		len(e.toolAudiences) != 1 { // only the peer token every gate has
		t.Errorf("credential tool: %+v, audiences %v", tl, e.toolAudiences)
	}
	objs, err := render(e, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, o := range objs {
		if d, ok := o.(*appsv1.Deployment); ok {
			for _, s := range d.Spec.Template.Spec.Volumes[0].Projected.Sources {
				found = found || (s.Secret != nil && s.Secret.Name == "gh" && s.Secret.Items[0].Path == "toolprovider-credential-github")
			}
		}
	}
	if !found {
		t.Error("the credential is not projected into the gate's volume")
	}
}

func TestToolProviderToolRefused(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		change       func(*crewkubev1beta1.ToolProvider) *crewkubev1beta1.ToolProvider
	}{
		{"missing", "ToolProviderNotFound", func(*crewkubev1beta1.ToolProvider) *crewkubev1beta1.ToolProvider { return nil }},
		{"access", "ToolProviderAccessDenied", func(p *crewkubev1beta1.ToolProvider) *crewkubev1beta1.ToolProvider {
			p.Spec.Access = []crewkubev1beta1.ProviderAccess{{AgentSelector: metav1.LabelSelector{MatchLabels: map[string]string{"team": "other"}}}}
			return p
		}},
		{"not ready", "ToolProviderNotReady", func(p *crewkubev1beta1.ToolProvider) *crewkubev1beta1.ToolProvider {
			p.Status.Conditions[0].Status, p.Status.Conditions[0].Message = metav1.ConditionFalse, "Service gh does not exist"
			return p
		}},
		{"stale status", "ToolProviderNotReady", func(p *crewkubev1beta1.ToolProvider) *crewkubev1beta1.ToolProvider {
			p.Generation = 3
			return p
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			refs := &references{toolProviders: map[string]*crewkubev1beta1.ToolProvider{}}
			if p := tc.change(readyToolProvider("github")); p != nil {
				refs.toolProviders["github"] = p
			}
			_, err := effectiveConfig(mcpAgent(false), testProvider(), refs, "r")
			var inv *invalidSpec
			if !errors.As(err, &inv) || inv.reason != tc.reason {
				t.Errorf("got %v", err)
			}
		})
	}
}

// Tool search turns on only above the threshold, with the pinned tools (0001 §3, Tool search).
func TestToolSearch(t *testing.T) {
	a := toolAgent()
	a.Spec.ToolSearch = &crewkubev1beta1.ToolSearch{Threshold: 2, Pinned: []string{"lookupOrder"}}
	e, err := effectiveConfig(a, testProvider(), toolRefs(), "r")
	if err != nil || e.gate.ToolSearch != nil {
		t.Errorf("two tools at threshold 2: no tool search: %v %+v", err, e.gate.ToolSearch)
	}
	a.Spec.ToolSearch.Threshold = 1
	e, err = effectiveConfig(a, testProvider(), toolRefs(), "r")
	if err != nil || e.gate.ToolSearch == nil || e.gate.ToolSearch.Pinned[0] != "lookupOrder" {
		t.Errorf("two tools above threshold 1: tool search with the pinned tool: %v %+v", err, e.gate.ToolSearch)
	}
}

// An A2A ToolProvider's tool is one skill; its card is read from the endpoint's origin, or through the
// egress gateway for an agent outside the cluster.
func TestA2AToolProviderTool(t *testing.T) {
	p := readyToolProvider("github")
	p.Spec.Protocol, p.Status.Address = crewkubev1beta1.ProtocolA2A, "http://github.shop.svc:80/a2a"
	refs := &references{toolProviders: map[string]*crewkubev1beta1.ToolProvider{"github": p}}
	var invalid *invalidSpec
	if _, err := effectiveConfig(mcpAgent(false), testProvider(), refs, "r"); !errors.As(err, &invalid) || invalid.reason != "InputSchemaRequired" {
		t.Errorf("an A2A tool without an inputSchema: %v", err)
	}
	e, err := effectiveConfig(mcpAgent(true), testProvider(), refs, "r")
	if err != nil {
		t.Fatal(err)
	}
	tl := e.gate.Tools[0]
	if tl.MCP != nil || tl.A2A == nil || tl.A2A.Skill != "search_issues" || tl.URL != "http://github.shop.svc:80/a2a" ||
		tl.A2A.CardURL != "http://github.shop.svc:80/.well-known/agent-card.json" {
		t.Errorf("tool: %+v %+v", tl, tl.A2A)
	}
	p.Spec.URL = "https://agent.example.com/a2a/v1"
	p.Status.Address = egressURL("shop", "github")
	e, err = effectiveConfig(mcpAgent(true), testProvider(), refs, "r")
	if err != nil || e.gate.Tools[0].A2A.CardURL != egressURL("shop", "github")+"/agent-card" {
		t.Errorf("outside: %v %+v", err, e.gate.Tools[0].A2A)
	}
	objs, err := renderEgress("shop", []*crewkubev1beta1.ToolProvider{p}, egressSettings{}, cluster{})
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range objs {
		if cm, ok := o.(*corev1.ConfigMap); ok && !strings.Contains(cm.Data["config.json"], `"cardURL":"https://agent.example.com/.well-known/agent-card.json"`) {
			t.Errorf("the gateway reads the card at the origin: %s", cm.Data["config.json"])
		}
	}
}
