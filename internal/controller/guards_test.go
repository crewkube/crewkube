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
	"slices"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// guardAgent is an agent whose check/v1 interface answers a verdict.
func guardAgent() *crewkubev1alpha1.Agent {
	g := testAgent()
	g.Name = "prompt-guard"
	verdict := apiextensionsv1.JSON{Raw: []byte(`{"type":"object","required":["allow"],` +
		`"properties":{"allow":{"type":"boolean"},"reason":{"type":"string"}}}`)}
	g.Spec.Interfaces = []crewkubev1alpha1.Interface{{Name: "check", Version: "v1",
		InputSchema: apiextensionsv1.JSON{Raw: []byte(`{}`)}, OutputSchema: &verdict}}
	return g
}

func TestGuards(t *testing.T) {
	a := testAgent()
	a.Spec.Interfaces = []crewkubev1alpha1.Interface{{Name: "ask", Version: "v1",
		InputSchema: jsonOf(askInput), OutputSchema: new(jsonOf(askOutput)),
		Guardrails: &crewkubev1alpha1.Guardrails{
			Input:       []crewkubev1alpha1.Guardrail{{Agent: "prompt-guard"}},
			ToolResults: []crewkubev1alpha1.Guardrail{{Agent: "prompt-guard", Action: "flag"}},
		}}}
	if got := guardAgents(&a.Spec); !slices.Equal(got, []string{"prompt-guard"}) {
		t.Errorf("guard agents: %v", got)
	}
	refs := &references{agents: map[string]*crewkubev1alpha1.Agent{"prompt-guard": guardAgent()}}
	e, err := effectiveConfig(a, testProvider(), refs, "r")
	if err != nil {
		t.Fatal(err)
	}
	g := e.gate.Guards["prompt-guard/check/v1"]
	if g.URL != "http://prompt-guard.shop.svc/v1/interfaces/check/v1" || g.TokenFile != serviceAccountDir+peerTokenFile ||
		e.toolAudiences[peerTokenFile] != "crewkube.com/shop" {
		t.Errorf("the gate calls the guard as a peer: %+v %v", g, e.toolAudiences)
	}
	if !slices.ContainsFunc(destinations(e, ""), func(d destination) bool { return d.pods[labelAgent] == "prompt-guard" }) {
		t.Error("egress reaches the guard's Pods")
	}

	var invalid *invalidSpec
	for reason, refs := range map[string]*references{
		"GuardNotFound": {agents: map[string]*crewkubev1alpha1.Agent{}},
		reasonInvalidGuardrail: {agents: map[string]*crewkubev1alpha1.Agent{"prompt-guard": func() *crewkubev1alpha1.Agent {
			g := guardAgent()
			g.Spec.Interfaces[0].OutputSchema = new(jsonOf(askOutput))
			return g
		}()}},
	} {
		if _, err := effectiveConfig(a, testProvider(), refs, "r"); !errors.As(err, &invalid) || invalid.reason != reason {
			t.Errorf("%s: got %v", reason, err)
		}
	}
}
