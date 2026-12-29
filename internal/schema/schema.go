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
	"io"
	"slices"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"golang.org/x/text/language"
	"golang.org/x/text/message"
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
	// More is false at a stray } or ], so read on: only the end of the data is valid after the value.
	if _, err := dec.Token(); err != io.EOF {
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
	leaves(ve, &problems)
	if len(problems) == 0 {
		return "the data does not match the schema" // never "", which would mean valid
	}
	slices.Sort(problems) // the library reports causes in no fixed order; the same input gets the same detail
	return strings.Join(problems, "; ")
}

var printer = message.NewPrinter(language.English)

// leaves collects the innermost errors with their own messages; the library's basic output
// labels some of them, such as those found through $ref, only "validation failed".
func leaves(ve *jsonschema.ValidationError, out *[]string) {
	if len(ve.Causes) == 0 {
		var pointer strings.Builder // JSON Pointer of the instance location; "" is the whole document
		for _, token := range ve.InstanceLocation {
			pointer.WriteString("/" + strings.NewReplacer("~", "~0", "/", "~1").Replace(token))
		}
		*out = append(*out, fmt.Sprintf("at '%s': %s", pointer.String(), ve.ErrorKind.LocalizedString(printer)))
		return
	}
	for _, c := range ve.Causes {
		leaves(c, out)
	}
}
