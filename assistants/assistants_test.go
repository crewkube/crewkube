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

// Package assistants holds the Agent Skill CrewKube publishes for coding assistants; this test
// keeps them valid skills and keeps their YAML in step with the API.
package assistants

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

var yamlBlock = regexp.MustCompile("(?s)```yaml\n(.*?)```")

func TestCrewKubeSkill(t *testing.T) {
	raw, err := os.ReadFile("crewkube/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)

	// Agent Skills frontmatter: a name equal to the folder, a description of at most 1024 characters.
	front, body, ok := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
	if !strings.HasPrefix(text, "---\n") || !ok {
		t.Fatal("SKILL.md has no frontmatter")
	}
	var meta struct{ Name, Description string }
	if err := yaml.UnmarshalStrict([]byte(front), &meta); err != nil {
		t.Fatalf("frontmatter: %v", err)
	}
	if meta.Name != "crewkube" || meta.Description == "" || len(meta.Description) > 1024 {
		t.Errorf("frontmatter name %q, description of %d characters", meta.Name, len(meta.Description))
	}

	// Every complete resource decodes strictly into its kind, so a renamed or invented field fails.
	resources := 0
	for _, m := range yamlBlock.FindAllStringSubmatch(body, -1) {
		block := []byte(m[1])
		var head struct{ APIVersion, Kind string }
		if yaml.Unmarshal(block, &head) != nil || head.APIVersion != crewkubev1alpha1.GroupVersion.String() {
			continue // a fragment or another API, such as a Pod's volumes
		}
		var obj any
		switch head.Kind {
		case "Agent":
			obj = &crewkubev1alpha1.Agent{}
		case "ModelProvider":
			obj = &crewkubev1alpha1.ModelProvider{}
		case "Skill":
			obj = &crewkubev1alpha1.Skill{}
		default:
			t.Errorf("unknown kind %q", head.Kind)
			continue
		}
		if err := yaml.UnmarshalStrict(block, obj); err != nil {
			t.Errorf("%s: %v\n%s", head.Kind, err, block)
		}
		resources++
	}
	if resources < 5 {
		t.Errorf("found %d resources, want the five examples", resources)
	}

	if _, err := os.Stat("crewkube/references/api.md"); err != nil {
		t.Errorf("the reference SKILL.md links to is missing: %v", err)
	}
}
