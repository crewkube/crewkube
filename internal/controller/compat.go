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
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/crewkube/crewkube/internal/protocol"
)

// An interface version is a promise (0001 §3, Compatibility): its input may only widen, so what
// callers sent stays valid, and its output may only narrow, so callers get nothing they do not
// expect. A change the rules cannot prove compatible counts as incompatible; a new version is
// the way to change a contract.

type direction int

const (
	inputDir  direction = iota // the new schema must accept everything the old one accepted
	outputDir                  // the new schema may accept only what the old one accepted
)

// Keywords that do not change what a schema accepts.
var annotations = map[string]bool{
	"title": true, "description": true, "examples": true, "default": true, "$comment": true,
	"deprecated": true, "readOnly": true, "writeOnly": true, "$schema": true,
}

var lowerBounds = map[string]bool{"minimum": true, "exclusiveMinimum": true, "minLength": true, "minItems": true, "minProperties": true}
var upperBounds = map[string]bool{"maximum": true, "exclusiveMaximum": true, "maxLength": true, "maxItems": true, "maxProperties": true}

// breakingChange compares every interface version present in both configurations and
// returns why the new one breaks callers, or "" when it does not. Removed versions are allowed.
func breakingChange(prev, next *protocol.AgentConfig) string {
	old := map[string]protocol.InterfaceConfig{}
	for _, ic := range prev.Interfaces {
		old[ic.Name+"/"+ic.Version] = ic
	}
	for _, ic := range next.Interfaces {
		id := ic.Name + "/" + ic.Version
		o, ok := old[id]
		if !ok {
			continue
		}
		if why := incompatible(o.InputSchema, ic.InputSchema, inputDir); why != "" {
			return fmt.Sprintf("interface %s: input: %s; publish a new version instead", id, why)
		}
		if why := incompatible(o.OutputSchema, ic.OutputSchema, outputDir); why != "" {
			return fmt.Sprintf("interface %s: output: %s; publish a new version instead", id, why)
		}
	}
	return ""
}

// incompatible returns why the new schema breaks callers of the old one, or "".
func incompatible(oldRaw, newRaw []byte, dir direction) string {
	var o, n any
	if json.Unmarshal(oldRaw, &o) != nil || json.Unmarshal(newRaw, &n) != nil {
		return "the schema is not JSON"
	}
	return compareSchemas(o, n, dir, "")
}

// asMap treats an absent schema and true as the empty schema, which accepts anything.
func asMap(s any) (map[string]any, bool) {
	switch v := s.(type) {
	case nil:
		return map[string]any{}, true
	case bool:
		if v {
			return map[string]any{}, true
		}
		return nil, false
	case map[string]any:
		return v, true
	}
	return nil, false
}

func compareSchemas(o, n any, dir direction, at string) string {
	om, ok1 := asMap(o)
	nm, ok2 := asMap(n)
	if !ok1 || !ok2 {
		if reflect.DeepEqual(o, n) {
			return ""
		}
		return where(at) + "cannot check a change of the schema false"
	}
	keys := slices.Sorted(maps.Keys(om))
	for k := range nm {
		if _, ok := om[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range slices.Compact(keys) {
		if annotations[k] {
			continue
		}
		ov, oin := om[k]
		nv, nin := nm[k]
		var why string
		switch {
		case k == "type":
			why = compareSets(typeSet(ov, oin), typeSet(nv, nin), dir, "type")
		case k == "enum":
			why = compareSets(valueSet(ov, oin), valueSet(nv, nin), dir, "allowed values")
		case k == "required":
			why = compareRequired(ov, nv, dir)
		case k == "properties":
			why = compareProperties(om, nm, dir, at)
			if why != "" {
				return why
			}
		case k == "additionalProperties":
			why = compareAdditional(ov, oin, nv, nin, dir, at)
			if why != "" {
				return why
			}
		case k == "items":
			if why = compareSchemas(ov, nv, dir, at+"[]"); why != "" {
				return why
			}
		case lowerBounds[k]:
			why = compareBound(ov, oin, nv, nin, dir, k, true)
		case upperBounds[k]:
			why = compareBound(ov, oin, nv, nin, dir, k, false)
		default:
			if !reflect.DeepEqual(ov, nv) {
				why = "cannot check a change of " + k
			}
		}
		if why != "" {
			return where(at) + why
		}
	}
	return ""
}

func where(at string) string {
	if at == "" {
		return ""
	}
	return "field " + strings.TrimPrefix(at, ".") + ": "
}

// set is a set of values; all means the keyword is absent, so anything is allowed.
type set struct {
	all    bool
	values map[string]bool
}

func typeSet(v any, present bool) set {
	if !present {
		return set{all: true}
	}
	s := set{values: map[string]bool{}}
	switch t := v.(type) {
	case string:
		s.values[t] = true
	case []any:
		for _, x := range t {
			if str, ok := x.(string); ok {
				s.values[str] = true
			}
		}
	}
	if s.values["number"] {
		s.values["integer"] = true // every integer is a number
	}
	return s
}

func valueSet(v any, present bool) set {
	if !present {
		return set{all: true}
	}
	s := set{values: map[string]bool{}}
	if list, ok := v.([]any); ok {
		for _, x := range list {
			b, _ := json.Marshal(x)
			s.values[string(b)] = true
		}
	}
	return s
}

// compareSets: an input may only allow more, an output only less.
func compareSets(o, n set, dir direction, what string) string {
	wider, narrower := n, o // the side that must allow more, and the other
	if dir == outputDir {
		wider, narrower = o, n
	}
	switch {
	case wider.all:
		return ""
	case narrower.all && dir == inputDir:
		return what + " restricted"
	case narrower.all:
		return what + " no longer restricted"
	}
	for _, v := range slices.Sorted(maps.Keys(narrower.values)) {
		if !wider.values[v] {
			if dir == inputDir {
				return what + " no longer include " + v
			}
			return what + " now include " + v
		}
	}
	return ""
}

func names(v any) map[string]bool {
	out := map[string]bool{}
	if list, ok := v.([]any); ok {
		for _, x := range list {
			if s, ok := x.(string); ok {
				out[s] = true
			}
		}
	}
	return out
}

func compareRequired(ov, nv any, dir direction) string {
	o, n := names(ov), names(nv)
	if dir == inputDir {
		for _, f := range slices.Sorted(maps.Keys(n)) {
			if !o[f] {
				return "field " + f + " became required"
			}
		}
		return ""
	}
	for _, f := range slices.Sorted(maps.Keys(o)) {
		if !n[f] {
			return "field " + f + " is no longer always present"
		}
	}
	return ""
}

func compareProperties(om, nm map[string]any, dir direction, at string) string {
	op, _ := om["properties"].(map[string]any)
	np, _ := nm["properties"].(map[string]any)
	for _, name := range slices.Sorted(maps.Keys(op)) {
		nv, ok := np[name]
		if !ok {
			if dir == outputDir {
				return "field " + strings.TrimPrefix(at+"."+name, ".") + " was removed"
			}
			if nm["additionalProperties"] == false {
				return "field " + strings.TrimPrefix(at+"."+name, ".") + " was removed and is now refused"
			}
			continue
		}
		if why := compareSchemas(op[name], nv, dir, at+"."+name); why != "" {
			return why
		}
	}
	return "" // a new property is compatible: optional in the input, an addition in the output
}

func compareAdditional(ov any, oin bool, nv any, nin bool, dir direction, at string) string {
	kind := func(v any, present bool) int { // 0 nothing allowed, 1 a schema, 2 anything
		switch {
		case !present || v == true:
			return 2
		case v == false:
			return 0
		}
		return 1
	}
	wk, nk := kind(nv, nin), kind(ov, oin) // the side that must allow more, and the other
	if dir == outputDir {
		wk, nk = nk, wk
	}
	switch {
	case nk == 0 || wk == 2:
		return ""
	case wk == 1 && nk == 1:
		return compareSchemas(ov, nv, dir, at+".*")
	}
	if dir == inputDir {
		return where(at) + "additional fields restricted"
	}
	return where(at) + "additional fields no longer restricted"
}

func compareBound(ov any, oin bool, nv any, nin bool, dir direction, k string, lower bool) string {
	o, _ := ov.(float64)
	n, _ := nv.(float64)
	// For an input the new bound must be looser; for an output, tighter.
	looser := func(newIn, oldIn bool, newV, oldV float64) bool {
		if !newIn {
			return true
		}
		if !oldIn {
			return false
		}
		if lower {
			return newV <= oldV
		}
		return newV >= oldV
	}
	if dir == inputDir && !looser(nin, oin, n, o) {
		return k + " tightened"
	}
	if dir == outputDir && !looser(oin, nin, o, n) {
		return k + " loosened"
	}
	return ""
}
