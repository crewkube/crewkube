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

package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
)

// Query encodes the arguments of a GET operation as a query string: each property of the JSON object
// becomes a parameter, a string as it is, a number or boolean as its JSON text, an array of those as the
// parameter repeated; null leaves it out. Objects and nested arrays have no query form and are refused.
func Query(args json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(args)) == 0 {
		return "", nil
	}
	var props map[string]json.RawMessage
	if err := json.Unmarshal(args, &props); err != nil || props == nil {
		return "", errors.New("the arguments are not a JSON object")
	}
	q := url.Values{}
	for name, raw := range props {
		var v any
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		if err := d.Decode(&v); err != nil {
			return "", err
		}
		if list, ok := v.([]any); ok {
			for _, item := range list {
				s, ok := scalar(item)
				if !ok {
					return "", fmt.Errorf("argument %s: an array of objects or arrays has no query form", name)
				}
				q.Add(name, s)
			}
			continue
		}
		if v == nil {
			continue
		}
		s, ok := scalar(v)
		if !ok {
			return "", fmt.Errorf("argument %s: an object has no query form", name)
		}
		q.Set(name, s)
	}
	return q.Encode(), nil
}

func scalar(v any) (string, bool) {
	switch v := v.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	case bool:
		return strconv.FormatBool(v), true
	}
	return "", false
}

// QuerySchemaProblem says why an input schema cannot describe GET arguments, or "": its properties must
// be strings, numbers, integers, booleans, or arrays of those.
func QuerySchemaProblem(schema json.RawMessage) string {
	var s struct {
		Properties map[string]struct {
			Type  any `json:"type"`
			Items *struct {
				Type any `json:"type"`
			} `json:"items"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(schema, &s); err != nil {
		return "the input schema is not a JSON object"
	}
	for name, p := range s.Properties {
		t := p.Type
		if t == "array" && p.Items != nil {
			t = p.Items.Type
		}
		switch t {
		case "string", "number", "integer", "boolean":
		default:
			return fmt.Sprintf("property %s: a GET operation takes strings, numbers, integers, booleans, or arrays of those as query parameters", name)
		}
	}
	return ""
}
