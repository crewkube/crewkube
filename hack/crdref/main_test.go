package main

import (
	"strings"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
)

func TestTable(t *testing.T) {
	type props = map[string]apiextensionsv1.JSONSchemaProps
	maxItems := int64(8)
	item := &apiextensionsv1.JSONSchemaProps{Type: "object", Properties: props{
		"x": {Type: "integer", Description: "a | b"},
	}}
	enum := []apiextensionsv1.JSON{{Raw: []byte(`"a"`)}, {Raw: []byte(`"b"`)}}
	root := &apiextensionsv1.JSONSchemaProps{Properties: props{
		"spec": {Type: "object", Required: []string{"mode"}, Properties: props{
			"mode": {Type: "string", Description: "Mode of <name>.", Enum: enum},
			"items": {Type: "array", MaxItems: &maxItems,
				Items: &apiextensionsv1.JSONSchemaPropsOrArray{Schema: item}},
		}},
	}}
	got := table("Thing", "v1", root)
	for _, want := range []string{
		"| `spec.items` | list of object | At most 8. |",
		"| `spec.items[].x` | integer | a \\| b |",
		"| `spec.mode` | string | Mode of &lt;name&gt;. Required. One of `a`, `b`. |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Index(got, "spec.items") > strings.Index(got, "spec.mode") {
		t.Error("fields are not sorted")
	}
}
