// Command crdref writes the field reference of every CRD in config/crd/bases to docs/reference/fields/,
// one Markdown table per kind. The reference pages include them, so every field is documented once, from
// the Go doc comments of api/.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"sigs.k8s.io/yaml"
)

func main() {
	if err := run("config/crd/bases", "docs/reference/fields"); err != nil {
		fmt.Fprintln(os.Stderr, "crdref:", err)
		os.Exit(1)
	}
}

func run(in, out string) error {
	files, err := filepath.Glob(filepath.Join(in, "*.yaml"))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var crd apiextensionsv1.CustomResourceDefinition
		if err := yaml.Unmarshal(b, &crd); err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		for _, v := range crd.Spec.Versions {
			if !v.Storage || v.Schema == nil || v.Schema.OpenAPIV3Schema == nil {
				continue
			}
			page := table(crd.Spec.Names.Kind, v.Name, v.Schema.OpenAPIV3Schema)
			if err := os.WriteFile(filepath.Join(out, crd.Spec.Names.Singular+".md"), []byte(page), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// table is the Markdown table of the spec and status fields of one kind.
func table(kind, version string, root *apiextensionsv1.JSONSchemaProps) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<!-- Generated from the %s CRD (%s) by hack/crdref; do not edit. -->\n\n", kind, version)
	b.WriteString("| Field | Type | Description |\n|---|---|---|\n")
	for _, top := range []string{"spec", "status"} {
		if p, ok := root.Properties[top]; ok {
			rows(&b, top, &p, false)
		}
	}
	return b.String()
}

func rows(b *strings.Builder, path string, s *apiextensionsv1.JSONSchemaProps, required bool) {
	fmt.Fprintf(b, "| `%s` | %s | %s |\n", path, typeOf(s), describe(s, required))
	if s.Type == "array" && s.Items != nil && s.Items.Schema != nil {
		s, path = s.Items.Schema, path+"[]"
	}
	names := make([]string, 0, len(s.Properties))
	for n := range s.Properties {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		p := s.Properties[n]
		rows(b, path+"."+n, &p, slices.Contains(s.Required, n))
	}
}

func typeOf(s *apiextensionsv1.JSONSchemaProps) string {
	switch {
	case s.XIntOrString:
		return "integer or string"
	case s.XPreserveUnknownFields != nil && *s.XPreserveUnknownFields && s.Type == "":
		return "any"
	case s.Type == "array" && s.Items != nil && s.Items.Schema != nil:
		return "list of " + typeOf(s.Items.Schema)
	case s.Type == "object" && s.AdditionalProperties != nil && s.AdditionalProperties.Schema != nil:
		return "map of " + typeOf(s.AdditionalProperties.Schema)
	case s.Type == "":
		return "any"
	}
	return s.Type
}

func describe(s *apiextensionsv1.JSONSchemaProps, required bool) string {
	parts := []string{strings.Join(strings.Fields(s.Description), " ")}
	if required {
		parts = append(parts, "Required.")
	}
	if len(s.Enum) > 0 {
		vals := make([]string, len(s.Enum))
		for i, e := range s.Enum {
			vals[i] = "`" + strings.Trim(string(e.Raw), `"`) + "`"
		}
		parts = append(parts, "One of "+strings.Join(vals, ", ")+".")
	}
	if s.Default != nil {
		parts = append(parts, "Default `"+strings.Trim(string(s.Default.Raw), `"`)+"`.")
	}
	limit := func(name string, v *int64) {
		if v != nil {
			parts = append(parts, fmt.Sprintf("%s %d.", name, *v))
		}
	}
	limit("At most", s.MaxItems)
	limit("At most", s.MaxLength)
	limit("At least", s.MinItems)
	if s.Maximum != nil {
		parts = append(parts, fmt.Sprintf("Maximum %g.", *s.Maximum))
	}
	if s.Minimum != nil {
		parts = append(parts, fmt.Sprintf("Minimum %g.", *s.Minimum))
	}
	// Descriptions are plain text: <name> placeholders must not become HTML.
	return strings.NewReplacer("|", `\|`, "<", "&lt;", ">", "&gt;").Replace(strings.TrimSpace(strings.Join(parts, " ")))
}
