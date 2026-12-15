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
	"strings"
	"testing"

	"github.com/crewkube/crewkube/internal/protocol"
)

// TestCompatibilityRules is the rules table of 0001 §3 (Compatibility): "" means compatible,
// otherwise a part of the expected reason.
func TestCompatibilityRules(t *testing.T) {
	const obj = `{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`
	for _, tc := range []struct {
		name, old, new string
		dir            direction
		want           string
	}{
		{"same schema", obj, obj, inputDir, ""},
		{"description changed", obj, `{"type":"object","description":"x","properties":{"a":{"type":"string","title":"A"}},"required":["a"]}`, inputDir, ""},
		{"input: new optional field", obj, `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"number"}},"required":["a"]}`, inputDir, ""},
		{"input: new required field", obj, `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"number"}},"required":["a","b"]}`, inputDir, "field b became required"},
		{"input: required dropped", obj, `{"type":"object","properties":{"a":{"type":"string"}}}`, inputDir, ""},
		{"input: type widened", obj, `{"type":"object","properties":{"a":{"type":["string","null"]}},"required":["a"]}`, inputDir, ""},
		{"input: type narrowed", `{"type":"number"}`, `{"type":"integer"}`, inputDir, "type no longer include number"},
		{"input: integer to number", `{"type":"integer"}`, `{"type":"number"}`, inputDir, ""},
		{"input: enum widened", `{"enum":["x"]}`, `{"enum":["x","y"]}`, inputDir, ""},
		{"input: enum narrowed", `{"enum":["x","y"]}`, `{"enum":["x"]}`, inputDir, `allowed values no longer include "y"`},
		{"input: enum added", `{"type":"string"}`, `{"type":"string","enum":["x"]}`, inputDir, "allowed values restricted"},
		{"input: field removed, extras allowed", obj, `{"type":"object","properties":{},"required":[]}`, inputDir, ""},
		{"input: field removed, extras refused", obj, `{"type":"object","properties":{},"additionalProperties":false}`, inputDir, "additional fields restricted"},
		{"input: extras refused", `{"type":"object"}`, `{"type":"object","additionalProperties":false}`, inputDir, "additional fields restricted"},
		{"input: extras allowed", `{"type":"object","additionalProperties":false}`, `{"type":"object"}`, inputDir, ""},
		{"input: nested type narrowed", `{"properties":{"p":{"properties":{"q":{"type":["string","number"]}}}}}`, `{"properties":{"p":{"properties":{"q":{"type":"string"}}}}}`, inputDir, "field p.q: type no longer include"},
		{"input: items narrowed", `{"type":"array","items":{"type":"number"}}`, `{"type":"array","items":{"type":"integer"}}`, inputDir, "field []: type"},
		{"input: maxLength lowered", `{"type":"string","maxLength":10}`, `{"type":"string","maxLength":5}`, inputDir, "maxLength tightened"},
		{"input: maxLength raised", `{"type":"string","maxLength":10}`, `{"type":"string","maxLength":20}`, inputDir, ""},
		{"input: minimum added", `{"type":"number"}`, `{"type":"number","minimum":0}`, inputDir, "minimum tightened"},
		{"input: pattern changed", `{"type":"string","pattern":"a"}`, `{"type":"string","pattern":"b"}`, inputDir, "cannot check a change of pattern"},
		{"input: anyOf added", `{}`, `{"anyOf":[{"type":"string"}]}`, inputDir, "cannot check a change of anyOf"},
		{"output: same", obj, obj, outputDir, ""},
		{"output: new field", obj, `{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"number"}},"required":["a"]}`, outputDir, ""},
		{"output: field removed", obj, `{"type":"object","properties":{},"required":[]}`, outputDir, "field a was removed"},
		{"output: field no longer required", obj, `{"type":"object","properties":{"a":{"type":"string"}}}`, outputDir, "field a is no longer always present"},
		{"output: type widened", obj, `{"type":"object","properties":{"a":{"type":["string","null"]}},"required":["a"]}`, outputDir, "field a: type now include null"},
		{"output: enum widened (option added)", `{"enum":["x","y"]}`, `{"enum":["x","y","z"]}`, outputDir, `allowed values now include "z"`},
		{"output: enum narrowed (option removed)", `{"enum":["x","y"]}`, `{"enum":["x"]}`, outputDir, ""},
		{"output: extras now allowed", `{"type":"object","additionalProperties":false}`, `{"type":"object"}`, outputDir, "additional fields no longer restricted"},
		{"output: maxLength raised", `{"maxLength":5}`, `{"maxLength":6}`, outputDir, "maxLength loosened"},
		{"output: restriction added", `{"type":"string"}`, `{"type":"string","maxLength":5}`, outputDir, ""},
		{"not JSON", `{`, obj, inputDir, "not JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := incompatible([]byte(tc.old), []byte(tc.new), tc.dir)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestBreakingChangeAcrossInterfaces(t *testing.T) {
	cfg := func(ifaces ...protocol.InterfaceConfig) *protocol.AgentConfig {
		return &protocol.AgentConfig{Interfaces: ifaces}
	}
	ask := protocol.InterfaceConfig{Name: "ask", Version: "v1", InputSchema: askInput, OutputSchema: askOutput}
	decide := func(version string, options ...string) protocol.InterfaceConfig {
		d := &protocol.Decision{}
		for _, o := range options {
			d.Options = append(d.Options, protocol.DecisionOption{Name: o})
		}
		return protocol.InterfaceConfig{Name: "decide", Version: version, InputSchema: askInput, OutputSchema: decisionSchema(d), Decision: d}
	}
	if got := breakingChange(cfg(ask, decide("v1", "a", "b")), cfg(decide("v1", "a", "b"), decide("v2", "a", "b", "c"))); got != "" {
		t.Errorf("removing ask/v1 and adding decide/v2 is compatible, got %q", got)
	}
	if got := breakingChange(cfg(decide("v1", "a", "b", "c")), cfg(decide("v1", "a", "c"))); got != "" {
		t.Errorf("removing an option is compatible, got %q", got)
	}
	got := breakingChange(cfg(decide("v1", "a", "b")), cfg(decide("v1", "a", "b", "c")))
	if !strings.Contains(got, "interface decide/v1: output") || !strings.Contains(got, `"c"`) {
		t.Errorf("adding an option: %q", got)
	}
	renamed := breakingChange(cfg(decide("v1", "a", "b")), cfg(decide("v1", "a", "x")))
	if !strings.Contains(renamed, `"x"`) {
		t.Errorf("renaming an option: %q", renamed)
	}
}
