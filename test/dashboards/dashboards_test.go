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

// Package dashboards checks the chart's Grafana dashboards against the gate's and the operator's metrics.
package dashboards

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var metricName = regexp.MustCompile(`crewkube_[a-z_]+`)

func TestDashboardsUseOnlyExportedMetrics(t *testing.T) {
	var src []byte
	exporters := []string{"../../internal/gate/metrics.go", "../../internal/gate/egress.go",
		"../../internal/controller/metrics.go"}
	for _, f := range exporters {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src = append(src, b...)
	}
	files, _ := filepath.Glob("../../charts/crewkube/dashboards/*.json")
	if len(files) == 0 {
		t.Fatal("no dashboards")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			UID    string
			Panels []struct {
				Title   string
				Targets []struct{ Expr string }
			}
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if d.UID == "" || len(d.Panels) == 0 {
			t.Errorf("%s: no uid or no panels", f)
		}
		for _, p := range d.Panels {
			if len(p.Targets) == 0 {
				t.Errorf("%s: panel %q has no query", f, p.Title)
			}
			for _, q := range p.Targets {
				for _, m := range metricName.FindAllString(q.Expr, -1) {
					m = strings.TrimSuffix(m, "_bucket")
					if !strings.Contains(string(src), `"`+m+`"`) {
						t.Errorf("%s: panel %q uses %s, which neither the gate nor the operator exports", f, p.Title, m)
					}
				}
			}
		}
	}
}
