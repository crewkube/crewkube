package gate

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// TestPublishedOpenAPIMatchesRoutes keeps docs/reference/openapi.yaml and the public routes in step: every
// documented operation is a route of Public, and every public route is documented.
func TestPublishedOpenAPIMatchesRoutes(t *testing.T) {
	b, err := os.ReadFile("../../docs/reference/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]any `json:"paths"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	action := regexp.MustCompile(`/\{id\}:[a-z]+$`) // POST /v1/runs/{id}:cancel and the like share one route
	var documented []string
	for path, item := range doc.Paths {
		for method := range item {
			if method == "parameters" {
				continue
			}
			p := action.ReplaceAllString(path, "/{op}")
			if path == "/mcp" { // served for every method
				documented = append(documented, p)
				continue
			}
			documented = append(documented, strings.ToUpper(method)+" "+p)
		}
	}
	// shortcut: routes are read from the source, since ServeMux cannot list its patterns; a route registered
	// elsewhere than gate.go or discovery.go escapes the check.
	pattern := regexp.MustCompile(`mux\.Handle(?:Func)?\("([^"]+)",`) // "GET "+protectedResourcePath is added below
	var served []string
	for _, f := range []string{"gate.go", "discovery.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range pattern.FindAllStringSubmatch(string(src), -1) {
			route := m[1]
			if strings.Contains(route, "/internal/") || strings.Contains(route, "/health/runner/") {
				continue // loopback routes for the runner (0002), not on the Service
			}
			served = append(served, route)
		}
	}
	served = append(served, "GET "+protectedResourcePath)
	slices.Sort(documented)
	slices.Sort(served)
	served = slices.Compact(served)
	documented = slices.Compact(documented)
	if !slices.Equal(documented, served) {
		t.Errorf("docs/reference/openapi.yaml and the public routes differ\ndocumented: %q\nserved:     %q", documented, served)
	}
}
