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
	"fmt"
	"slices"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

const reasonInvalidGuardrail = "InvalidGuardrail"

// guardrailsOf lists every guardrail of the agent's interfaces, at every point.
func guardrailsOf(spec *crewkubev1alpha1.AgentSpec) []crewkubev1alpha1.Guardrail {
	var all []crewkubev1alpha1.Guardrail
	for _, in := range spec.Interfaces {
		if g := in.Guardrails; g != nil {
			all = slices.Concat(all, g.Input, g.Output, g.ToolResults)
		}
	}
	return all
}

// guardAgents names the guard agents the agent's guardrails call, sorted and once each.
func guardAgents(spec *crewkubev1alpha1.AgentSpec) []string {
	var names []string
	for _, r := range guardrailsOf(spec) {
		if r.Agent != "" && !slices.Contains(names, r.Agent) {
			names = append(names, r.Agent)
		}
	}
	slices.Sort(names)
	return names
}

// addGuards resolves every guard agent the Agent's guardrails name (0001 §3).
func (e *effective) addGuards(a *crewkubev1alpha1.Agent, refs *references) error {
	for _, r := range guardrailsOf(&a.Spec) {
		if r.Agent == "" {
			continue
		}
		key, target, err := resolveGuard(a, r, refs)
		if err != nil {
			return err
		}
		if e.gate.Guards == nil {
			e.gate.Guards = map[string]gate.Guard{}
		}
		e.gate.Guards[key] = target
	}
	return nil
}

// resolveGuard checks a guard agent: it must exist, and its interface must answer {allow, reason}. The
// gate calls it with the peer token, the namespace's audience, which every agent's gate has.
func resolveGuard(a *crewkubev1alpha1.Agent, r crewkubev1alpha1.Guardrail, refs *references) (string, gate.Guard, error) {
	key := gate.GuardKey(r)
	parts := strings.Split(key, "/")
	name, version := parts[1], parts[2]
	invalid := func(format string, args ...any) error {
		return &invalidSpec{reasonInvalidGuardrail, "guard " + r.Agent + ": " + fmt.Sprintf(format, args...)}
	}
	if r.Agent == a.Name {
		return "", gate.Guard{}, invalid("an agent cannot guard itself")
	}
	guard, ok := refs.agents[r.Agent]
	if !ok {
		return "", gate.Guard{}, &invalidSpec{"GuardNotFound", fmt.Sprintf("Agent %s does not exist in namespace %s", r.Agent, a.Namespace)}
	}
	i := slices.IndexFunc(interfacesOf(&guard.Spec), func(in crewkubev1alpha1.Interface) bool {
		return in.Name == name && in.Version == version
	})
	if i < 0 {
		return "", gate.Guard{}, &invalidSpec{"GuardNotFound", fmt.Sprintf("Agent %s has no interface %s/%s", r.Agent, name, version)}
	}
	if !answersVerdict(interfacesOf(&guard.Spec)[i].OutputSchema) {
		return "", gate.Guard{}, invalid("interface %s/%s must answer an object with a required boolean allow", name, version)
	}
	return key, gate.Guard{
		URL:       fmt.Sprintf("http://%s.%s.svc/v1/interfaces/%s/%s", r.Agent, a.Namespace, name, version),
		TokenFile: serviceAccountDir + peerTokenFile,
	}, nil
}

// answersVerdict reports whether an output schema is a guard's verdict: an object with a required boolean allow.
func answersVerdict(output *apiextensionsv1.JSON) bool {
	if output == nil {
		return false
	}
	var s struct {
		Type       string
		Required   []string
		Properties map[string]struct{ Type string }
	}
	return json.Unmarshal(output.Raw, &s) == nil && s.Type == "object" && slices.Contains(s.Required, "allow") &&
		s.Properties["allow"].Type == "boolean"
}
