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

import "testing"

func TestQuery(t *testing.T) {
	for _, c := range []struct{ args, want string }{
		{``, ``},
		{`{}`, ``},
		{`{"query":"rate(http_requests_total[5m])","limit":100,"exact":1.5e3,"all":false}`,
			`all=false&exact=1.5e3&limit=100&query=rate%28http_requests_total%5B5m%5D%29`},
		{`{"label":["app","pod"],"since":null}`, `label=app&label=pod`},
		{`{"big":12345678901234567890}`, `big=12345678901234567890`}, // as written, never rounded
	} {
		got, err := Query([]byte(c.args))
		if err != nil || got != c.want {
			t.Errorf("Query(%s) = %q, %v; want %q", c.args, got, err, c.want)
		}
	}
	for _, args := range []string{`[]`, `"x"`, `null`, `{"a":{"b":1}}`, `{"a":[[1]]}`, `{"a":[{"b":1}]}`, `{"a":`} {
		if got, err := Query([]byte(args)); err == nil {
			t.Errorf("Query(%s) = %q, want an error", args, got)
		}
	}
}

func TestQuerySchemaProblem(t *testing.T) {
	ok := `{"type":"object","properties":{"query":{"type":"string"},"limit":{"type":"integer"},` +
		`"step":{"type":"number"},"exact":{"type":"boolean"},"label":{"type":"array","items":{"type":"string"}}}}`
	if p := QuerySchemaProblem([]byte(ok)); p != "" {
		t.Errorf("scalar properties: %s", p)
	}
	for _, s := range []string{
		`{"properties":{"filter":{"type":"object"}}}`,
		`{"properties":{"rows":{"type":"array","items":{"type":"object"}}}}`,
		`{"properties":{"rows":{"type":"array"}}}`,
		`{"properties":{"any":{}}}`,
		`[]`,
	} {
		if QuerySchemaProblem([]byte(s)) == "" {
			t.Errorf("%s: want a problem", s)
		}
	}
}
