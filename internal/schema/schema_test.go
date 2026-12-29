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

package schema

import (
	"encoding/json"
	"strings"
	"testing"
)

const order = `{"type":"object","properties":{"id":{"type":"integer"},"state":{"enum":["open","closed"]}},
"required":["id"],"additionalProperties":false}`

func TestValidate(t *testing.T) {
	s, err := NewCompiler().Compile("order", json.RawMessage(order))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct{ doc, want string }{
		{`{"id":4711}`, ""},
		{`{"id":4711,"state":"open"}`, ""},
		{`{"id":12345678901234567890}`, ""}, // big integers stay exact
		{`{"id":1.5}`, "at '/id': got number, want integer"},
		{`{}`, "at '': missing property 'id'"},
		{`{"id":1,"x":true}`, "at '': additional properties 'x' not allowed"},
		{`{"id":1,"state":"lost"}`, "at '/state': value must be one of 'open', 'closed'"},
		{`{"id":1.5,"state":"lost"}`, "at '/id': got number, want integer; at '/state': value must be one of 'open', 'closed'"},
		{`nope`, "not JSON"},
		{`{"id":1} {"id":2}`, "more than one JSON value"},
		{`{"id":1}}`, "more than one JSON value"}, // a stray closing brace
		{`{"id":1}]`, "more than one JSON value"},
		{"{\"id\":1}\n", ""},
	}
	for _, tt := range tests {
		if got := Validate(s, []byte(tt.doc)); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.doc, got, tt.want)
		}
	}
}

func TestCompileRefuses(t *testing.T) {
	c := NewCompiler()
	for name, raw := range map[string]string{
		"not-json":     `{`,
		"unknown-type": `{"type":"no-such-type"}`,
		"bad-ref":      `{"$ref":"#/$defs/missing"}`,
	} {
		if _, err := c.Compile(name, json.RawMessage(raw)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := c.Compile("x", json.RawMessage(`{}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Compile("x", json.RawMessage(`{}`)); err == nil {
		t.Error("a duplicate name was accepted")
	}
}

// Regression: an error found through $ref was dropped, so invalid data passed as valid.
func TestValidateThroughRef(t *testing.T) {
	s, err := NewCompiler().Compile("ref", []byte(`{"$defs":{"p":{"type":"string"}},"type":"object","properties":{"prompt":{"$ref":"#/$defs/p"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := Validate(s, []byte(`{"prompt":1}`)); !strings.Contains(got, "/prompt") || !strings.Contains(got, "want string") {
		t.Errorf("got %q", got)
	}
	if got := Validate(s, []byte(`{"prompt":"x"}`)); got != "" {
		t.Errorf("valid data: %q", got)
	}
}
