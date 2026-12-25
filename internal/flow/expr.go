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

// Package flow runs the steps of a Flow (0001 §3, Flows): expressions, checks, and one step at a time.
// The flow engine and, with the Argo adapter, the gate's step mode share it, so a Flow means the same on
// every engine.
package flow

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types/ref"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

// expression is a whole JSON string value written "${expr}" (0001 §3, Expressions).
var expression = regexp.MustCompile(`^\$\{(.+)\}$`)

// Expand decodes JSON and replaces every "${expr}" string with what f gives for expr. Other values are
// literals; there is no interpolation inside longer strings.
func Expand(raw []byte, f func(expr string) (any, error)) (any, error) {
	if len(raw) == 0 {
		raw = []byte("{}")
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	var walk func(any) (any, error)
	walk = func(v any) (any, error) {
		switch t := v.(type) {
		case string:
			if m := expression.FindStringSubmatch(t); m != nil {
				out, err := f(m[1])
				if err != nil {
					return nil, fmt.Errorf("%s: %w", t, err)
				}
				return out, nil
			}
		case map[string]any:
			for k, e := range t {
				out, err := walk(e)
				if err != nil {
					return nil, err
				}
				t[k] = out
			}
		case []any:
			for i, e := range t {
				out, err := walk(e)
				if err != nil {
					return nil, err
				}
				t[i] = out
			}
		}
		return v, nil
	}
	return walk(v)
}

// Native turns a CEL value into plain JSON values (map[string]any, []any, float64, string, bool, nil).
func Native(v ref.Val) (any, error) {
	native, err := v.ConvertToNative(reflect.TypeFor[*structpb.Value]())
	if err != nil {
		return nil, err
	}
	b, err := protojson.Marshal(native.(*structpb.Value))
	if err != nil {
		return nil, err
	}
	var out any
	return out, json.Unmarshal(b, &out)
}

// Eval compiles and evaluates one expression in env.
func Eval(env *cel.Env, expr string, vars map[string]any) (ref.Val, error) {
	ast, iss := env.Compile(expr)
	if iss.Err() != nil {
		return nil, iss.Err()
	}
	prg, err := env.Program(ast)
	if err != nil {
		return nil, err
	}
	out, _, err := prg.Eval(vars)
	return out, err
}
