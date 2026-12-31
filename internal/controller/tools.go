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
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// servicePort finds a Service's port by number or name.
func servicePort(svc *corev1.Service, port intstr.IntOrString) (int32, bool) {
	for _, sp := range svc.Spec.Ports {
		if (port.Type == intstr.Int && sp.Port == port.IntVal) || (port.Type == intstr.String && sp.Name == port.StrVal) {
			return sp.Port, true
		}
	}
	return 0, false
}

// references are the objects an Agent names that exist, by name: what effectiveConfig resolves against.
type references struct {
	skills        map[string]*crewkubev1beta1.Skill
	agents        map[string]*crewkubev1beta1.Agent
	services      map[string]*corev1.Service
	toolProviders map[string]*crewkubev1beta1.ToolProvider
	// sessionStore is the namespace's ready StateStore serving sessions, for an Agent with sessions.
	sessionStore *crewkubev1beta1.StateStore
	// runStore is the namespace's ready StateStore serving runs; runsClaimed tells whether one claims them.
	runStore    *crewkubev1beta1.StateStore
	runsClaimed bool
	// artifactStore is the namespace's ready StateStore serving artifacts; artifactsClaimed whether one claims them.
	artifactStore    *crewkubev1beta1.StateStore
	artifactsClaimed bool
	// memories are the AgentMemories the Agent names that exist; memoryStore the ready store serving memory.
	memories    map[string]*crewkubev1beta1.AgentMemory
	memoryStore *crewkubev1beta1.StateStore
	// knowledge are the AgentKnowledges the Agent names that exist; their records are in memoryStore.
	knowledge map[string]*crewkubev1beta1.AgentKnowledge
	// embedders are the ModelProviders that vector memories and knowledge name for their embeddings, those that exist.
	embedders map[string]*crewkubev1beta1.ModelProvider
	// policies are the AgentPolicies that cover the Agent; namespaceAgents the namespace's Agents, read
	// when a caller names Agents by label.
	policies        []crewkubev1beta1.AgentPolicy
	namespaceAgents []crewkubev1beta1.Agent
	// issuers names the trusted issuers of user tokens that allowedCallers[].issuer may name.
	issuers []string
}

// peerTokenFile holds the gate's token for peer agents, whose audience is the namespace's (0001 §7.2).
const peerTokenFile = "peer-token"

// interfacesOf returns an Agent's interfaces, the default ask/v1 when it declares none (decision 7).
func interfacesOf(spec *crewkubev1beta1.AgentSpec) []crewkubev1beta1.Interface {
	if len(spec.Interfaces) > 0 {
		return spec.Interfaces
	}
	out := jsonOf(askOutput)
	return []crewkubev1beta1.Interface{{
		Name: defaultInterface, Version: "v1", Description: "Answer a prompt with text.", AllowedCallers: spec.Callers,
		InputSchema: jsonOf(askInput), OutputSchema: &out,
	}}
}

// addTools resolves every tool's target into the gate's tool configuration (0001 §3, Tools): a peer
// Agent's interface and version must exist, a Service and its port must exist, and every schema must
// compile. Addresses come from Service identity; nothing waits for Pods or calls a target.
func (e *effective) addTools(a *crewkubev1beta1.Agent, refs *references) error {
	compiler := schema.NewCompiler()
	// Every gate gets the peer token: a policy can require a guard agent without a Pod change (0001 §7.4).
	e.toolAudiences = map[string]string{peerTokenFile: "crewkube.com/" + a.Namespace}
	e.toolSecrets = map[string]corev1.SecretKeySelector{}
	for _, t := range a.Spec.Tools {
		notFound := func(format string, args ...any) error {
			return &invalidSpec{"ToolTargetNotFound", "tool " + t.Name + ": " + fmt.Sprintf(format, args...)}
		}
		invalid := func(format string, args ...any) error {
			return &invalidSpec{reasonInvalidTool, "tool " + t.Name + ": " + fmt.Sprintf(format, args...)}
		}
		gt := gate.Tool{Name: t.Name, Description: t.Description}
		switch {
		case t.Target.Agent != nil:
			target := t.Target.Agent
			name, version := target.Interface, target.Version
			if name == "" {
				name = defaultInterface
			}
			if version == "" {
				version = "v1"
			}
			if target.Name == a.Name {
				return invalid("an agent cannot call itself")
			}
			peer, ok := refs.agents[target.Name]
			if !ok {
				return notFound("Agent %s does not exist in namespace %s", target.Name, a.Namespace)
			}
			i := slices.IndexFunc(interfacesOf(&peer.Spec), func(in crewkubev1beta1.Interface) bool {
				return in.Name == name && in.Version == version
			})
			if i < 0 {
				return notFound("Agent %s has no interface %s/%s", target.Name, name, version)
			}
			gt.InputSchema = compact(interfacesOf(&peer.Spec)[i].InputSchema.Raw)
			gt.URL = fmt.Sprintf("http://%s.%s.svc/v1/interfaces/%s/%s", target.Name, a.Namespace, name, version)
			gt.Method = http.MethodPost
			gt.TokenFile = serviceAccountDir + peerTokenFile
			gt.Peer = true
			if t.BudgetShare != nil {
				gt.BudgetShare = int(*t.BudgetShare)
			}
			e.toolAudiences[peerTokenFile] = "crewkube.com/" + a.Namespace
		case t.Target.Service != nil:
			target := t.Target.Service
			svc, ok := refs.services[target.ServiceRef.Name]
			if !ok {
				return notFound("Service %s does not exist in namespace %s", target.ServiceRef.Name, a.Namespace)
			}
			port, ok := servicePort(svc, target.ServiceRef.Port)
			if !ok {
				return notFound("Service %s has no port %s", svc.Name, target.ServiceRef.Port.String())
			}
			gt.InputSchema = compact(target.InputSchema.Raw)
			if target.OutputSchema != nil {
				gt.OutputSchema = compact(target.OutputSchema.Raw)
			}
			gt.Method = target.Method
			if gt.Method == "" {
				gt.Method = http.MethodPost
			}
			if gt.Method == http.MethodGet {
				if p := protocol.QuerySchemaProblem(gt.InputSchema); p != "" {
					return &invalidSpec{reasonInvalidSchema, "tool " + t.Name + ": " + p}
				}
			}
			gt.URL = fmt.Sprintf("http://%s.%s.svc:%d%s", svc.Name, a.Namespace, port, target.Path)
			file := "service-token-" + svc.Name
			gt.TokenFile = serviceAccountDir + file
			e.toolAudiences[file] = "crewkube.com/" + a.Namespace + "/" + svc.Name
		case t.Target.ToolProvider != nil:
			if err := e.addToolProviderTool(a, t, refs, &gt); err != nil {
				return err
			}
		}
		if t.Approval != nil {
			approvers, _ := callerSubjects(a, t.Approval.Approvers, refs.namespaceAgents)
			gt.Approval = &gate.ToolApproval{Approvers: approvers}
			if t.Approval.Timeout != nil {
				gt.Approval.TimeoutSeconds = int(t.Approval.Timeout.Seconds())
			}
		}
		if len(gt.InputSchema) > 0 { // an MCP tool without a pinned schema gets its schema from the server
			if _, err := compiler.Compile("tool/"+t.Name+"/input", gt.InputSchema); err != nil {
				return invalid("input schema: %v", err)
			}
		}
		if len(gt.OutputSchema) > 0 {
			if _, err := compiler.Compile("tool/"+t.Name+"/output", gt.OutputSchema); err != nil {
				return invalid("output schema: %v", err)
			}
		}
		e.gate.Tools = append(e.gate.Tools, gt)
	}
	return e.addToolSearch(a)
}

// addToolSearch turns tool search on when the Agent declares more tools than its threshold (0001 §3).
// Pinned tools must be declared.
func (e *effective) addToolSearch(a *crewkubev1beta1.Agent) error {
	s := a.Spec.ToolSearch
	if s == nil {
		return nil
	}
	for _, name := range s.Pinned {
		if !slices.ContainsFunc(a.Spec.Tools, func(t crewkubev1beta1.Tool) bool { return t.Name == name }) {
			return &invalidSpec{reasonInvalidTool, "toolSearch: pinned tool " + name + " is not declared"}
		}
	}
	if len(a.Spec.Tools) > int(s.Threshold) {
		e.gate.ToolSearch = &gate.ToolSearch{Pinned: s.Pinned}
	}
	return nil
}

// addToolProviderTool resolves one tool of a ToolProvider: it must exist, admit the Agent, and be ready
// for its current generation, whose resolved address the gate calls (0003 §3).
func (e *effective) addToolProviderTool(a *crewkubev1beta1.Agent, t crewkubev1beta1.Tool, refs *references, gt *gate.Tool) error {
	target := t.Target.ToolProvider
	p, ok := refs.toolProviders[target.Name]
	if !ok {
		return &invalidSpec{"ToolProviderNotFound", fmt.Sprintf("tool %s: ToolProvider %s does not exist in namespace %s",
			t.Name, target.Name, a.Namespace)}
	}
	if admitted, err := gate.AccessAdmits(p.Spec.Access, a.Labels); err != nil || !admitted {
		return &invalidSpec{"ToolProviderAccessDenied", fmt.Sprintf(
			"tool %s: ToolProvider %s does not admit this Agent: no entry of its access matches the Agent's labels", t.Name, p.Name)}
	}
	if c := meta.FindStatusCondition(p.Status.Conditions, condReady); c == nil || c.ObservedGeneration != p.Generation ||
		c.Status != metav1.ConditionTrue || p.Status.Address == "" {
		msg := fmt.Sprintf("tool %s: ToolProvider %s is not ready yet", t.Name, p.Name)
		if c != nil && c.Status == metav1.ConditionFalse {
			msg = fmt.Sprintf("tool %s: ToolProvider %s is not ready: %s", t.Name, p.Name, c.Message)
		}
		return &invalidSpec{"ToolProviderNotReady", msg}
	}
	gt.URL = p.Status.Address
	if p.Spec.Protocol == crewkubev1beta1.ProtocolA2A {
		// An agent card describes skills in words only, so the Agent says what the model sends.
		if target.InputSchema == nil {
			return &invalidSpec{"InputSchemaRequired", fmt.Sprintf("tool %s: a tool on an A2A ToolProvider needs an inputSchema", t.Name)}
		}
		gt.A2A = &gate.A2ATool{Provider: p.Name, Skill: target.Tool, CardURL: agentCardURL(p.Status.Address)}
		if outside(p) {
			gt.A2A.CardURL = p.Status.Address + "/agent-card"
		}
	} else {
		gt.MCP = &gate.MCPTool{Provider: p.Name, Tool: target.Tool}
	}
	if target.InputSchema != nil {
		gt.InputSchema = compact(target.InputSchema.Raw)
	}
	if target.OutputSchema != nil {
		gt.OutputSchema = compact(target.OutputSchema.Raw)
	}
	if outside(p) {
		// The egress gateway holds the credential and checks the agent by this token (0001 §7.1).
		e.toolAudiences[egressTokenFile] = gate.EgressAudience(a.Namespace)
		gt.TokenFile = serviceAccountDir + egressTokenFile
		return nil
	}
	if ref := p.Spec.CredentialRef; ref != nil {
		file := "toolprovider-credential-" + p.Name
		e.toolSecrets[file] = corev1.SecretKeySelector{Name: ref.Name, Key: ref.Key}
		gt.TokenFile = serviceAccountDir + file
		if gt.A2A != nil {
			gt.A2A.CredentialHeader = ref.Header
		} else {
			gt.MCP.CredentialHeader = ref.Header
		}
		return nil
	}
	if t := p.Spec.AgentToken; t != nil && t.Omit {
		return nil // no TokenFile: the gate sends no token
	}
	file := "toolprovider-token-" + p.Name
	e.toolAudiences[file] = "crewkube.com/" + a.Namespace + "/" + p.Name
	gt.TokenFile = serviceAccountDir + file
	if t := p.Spec.AgentToken; t != nil {
		if gt.A2A != nil {
			gt.A2A.CredentialHeader = t.Header
		} else {
			gt.MCP.CredentialHeader = t.Header
		}
	}
	return nil
}

// agentCardURL is where an A2A agent with this endpoint publishes its card: the well-known path of
// its origin.
func agentCardURL(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: "/.well-known/agent-card.json"}).String()
}

// resolveTargets reads the Agents and Services the Agent's tools name; missing ones are left out for
// addTools to report.
func (r *AgentReconciler) resolveTargets(ctx context.Context, a *crewkubev1beta1.Agent, refs *references) error {
	refs.agents, refs.services = map[string]*crewkubev1beta1.Agent{}, map[string]*corev1.Service{}
	refs.toolProviders = map[string]*crewkubev1beta1.ToolProvider{}
	tools := slices.Clone(a.Spec.Tools)
	for _, name := range slices.Concat(guardAgents(&a.Spec), policyGuardAgents(refs.policies)) { // looked up like a peer
		tools = append(tools, crewkubev1beta1.Tool{Name: "guard " + name,
			Target: crewkubev1beta1.ToolTarget{Agent: &crewkubev1beta1.AgentTarget{Name: name}}})
	}
	for _, t := range tools {
		var obj client.Object
		var name string
		switch {
		case t.Target.ToolProvider != nil:
			name = t.Target.ToolProvider.Name
			p := &crewkubev1beta1.ToolProvider{}
			refs.toolProviders[name], obj = p, p
		case t.Target.Agent != nil:
			name = t.Target.Agent.Name
			peer := &crewkubev1beta1.Agent{}
			refs.agents[name], obj = peer, peer
		case t.Target.Service != nil:
			name = t.Target.Service.ServiceRef.Name
			svc := &corev1.Service{}
			refs.services[name], obj = svc, svc
		default:
			continue
		}
		err := r.Get(ctx, client.ObjectKey{Namespace: a.Namespace, Name: name}, obj)
		if err == nil && t.Target.Agent != nil {
			// The tool takes the peer's input schema, which may come from a contract.
			resolved, cerr := withContracts(ctx, r.Client, refs.agents[name])
			if invalid, ok := errors.AsType[*invalidSpec](cerr); ok {
				return &invalidSpec{"ToolTargetNotFound", "tool " + t.Name + ": Agent " + name + ": " + invalid.message}
			}
			if cerr != nil {
				return cerr
			}
			refs.agents[name] = resolved
		}
		if err != nil {
			if client.IgnoreNotFound(err) != nil {
				return err
			}
			switch {
			case t.Target.Agent != nil:
				delete(refs.agents, name)
			case t.Target.Service != nil:
				delete(refs.services, name)
			default:
				delete(refs.toolProviders, name)
			}
		}
	}
	return nil
}

// agentsCalling maps an Agent, a Service, or a ToolProvider to the Agents of its namespace whose tools target it, so a
// changed interface or a Service that appears reaches its callers.
func (r *AgentReconciler) agentsCalling(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1beta1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	_, isAgent := o.(*crewkubev1beta1.Agent)
	policyGuard := false // a guard a policy requires reaches every Agent: the policies decide whom it covers
	if isAgent {
		var policies crewkubev1beta1.AgentPolicyList
		if err := r.List(ctx, &policies, client.InNamespace(o.GetNamespace())); err != nil {
			return nil
		}
		policyGuard = slices.Contains(policyGuardAgents(policies.Items), o.GetName())
	}
	var reqs []reconcile.Request
	for _, a := range agents.Items {
		// Agents that allow callers by label must see an Agent appear, change labels, or go.
		byLabel := isAgent && a.Name != o.GetName() && callsByLabel(&a.Spec)
		if policyGuard || byLabel || slices.ContainsFunc(a.Spec.Tools, func(t crewkubev1beta1.Tool) bool {
			switch o.(type) {
			case *corev1.Service:
				return t.Target.Service != nil && t.Target.Service.ServiceRef.Name == o.GetName()
			case *crewkubev1beta1.ToolProvider:
				return t.Target.ToolProvider != nil && t.Target.ToolProvider.Name == o.GetName()
			}
			return t.Target.Agent != nil && t.Target.Agent.Name == o.GetName()
		}) || slices.Contains(guardAgents(&a.Spec), o.GetName()) {
			reqs = append(reqs, reconcile.Request{Namespace: a.Namespace, Name: a.Name})
		}
	}
	return reqs
}
