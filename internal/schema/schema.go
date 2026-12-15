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

// Package schema compiles and applies interface schemas (JSON Schema 2020-12),
// so the gate and nano judge a document the same way.
package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Schema is a compiled schema.
type Schema = jsonschema.Schema

// Compiler compiles the schemas of one configuration; names must be unique within it.
type Compiler struct {
	c *jsonschema.Compiler
}

// NewCompiler returns a compiler that treats schemas without $schema as JSON Schema 2020-12.
func NewCompiler() *Compiler {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	return &Compiler{c: c}
}

// Compile compiles raw under name, which only identifies it in errors.
func (c *Compiler) Compile(name string, raw json.RawMessage) (*Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("schema %s is not JSON: %w", name, err)
	}
	loc := "urn:crewkube:" + name
	if err := c.c.AddResource(loc, doc); err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	s, err := c.c.Compile(loc)
	if err != nil {
		return nil, fmt.Errorf("schema %s: %w", name, err)
	}
	return s, nil
}

// Validate checks one JSON document against s and returns what is wrong, or "" if it is valid.
func Validate(s *Schema, data []byte) string {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "not JSON"
	}
	if dec.More() {
		return "more than one JSON value"
	}
	err := s.Validate(v)
	if err == nil {
		return ""
	}
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return err.Error()
	}
	var problems []string
	for _, u := range ve.BasicOutput().Errors {
		if u.Error != nil && !strings.HasPrefix(u.Error.String(), "validation failed") {
			problems = append(problems, fmt.Sprintf("at '%s': %s", u.InstanceLocation, u.Error))
		}
	}
	slices.Sort(problems) // the library reports causes in no fixed order; the same input gets the same detail
	return strings.Join(problems, "; ")
}
