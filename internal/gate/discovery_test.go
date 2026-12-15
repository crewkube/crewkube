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

package gate

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

func get(t *testing.T, target, bearer string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, target, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestDiscoveryListsOnlyWhatTheCallerMayCall(t *testing.T) {
	e := newEnv(t, options{})
	delete(e.gate.cfg.Callers, protocol.Interface{Name: "classify", Version: "v1"})
	tok := token(t, e.key, nil)

	status, body := get(t, e.public.URL+"/v1/interfaces", tok)
	if status != 200 || !strings.Contains(body, `"name":"ask"`) || strings.Contains(body, "classify") {
		t.Errorf("list: %d %s", status, body)
	}
	status, body = get(t, e.public.URL+"/v1/interfaces/ask/v1", tok)
	if status != 200 || !strings.Contains(body, `"inputSchema"`) || !strings.Contains(body, `"outputSchema"`) {
		t.Errorf("one interface: %d %s", status, body)
	}
	if status, body = get(t, e.public.URL+"/v1/interfaces/classify/v1", tok); status != 403 {
		t.Errorf("an interface the caller may not call: %d %s", status, body)
	}
	if status, body = get(t, e.public.URL+"/v1/interfaces/nope/v1", tok); status != 404 {
		t.Errorf("unknown interface: %d %s", status, body)
	}
	for _, path := range []string{"/v1/interfaces", "/v1/interfaces/ask/v1", "/v1/openapi.json"} {
		if status, _ := get(t, e.public.URL+path, ""); status != 401 {
			t.Errorf("%s without a token: %d", path, status)
		}
	}
	stranger := token(t, e.key, func(c *jwt.Claims) { c.Subject = "system:serviceaccount:shop:stranger" })
	if status, body := get(t, e.public.URL+"/v1/interfaces", stranger); status != 200 || body != `{"interfaces":[]}`+"\n" {
		t.Errorf("a stranger sees nothing: %d %q", status, body)
	}
}

func TestOpenAPIDocument(t *testing.T) {
	e := newEnv(t, options{})
	status, body := get(t, e.public.URL+"/v1/openapi.json", token(t, e.key, nil))
	if status != 200 {
		t.Fatalf("%d %s", status, body)
	}
	var doc struct {
		OpenAPI    string `json:"openapi"`
		Dialect    string `json:"jsonSchemaDialect"`
		Info       struct{ Title, Version string }
		Paths      map[string]map[string]any `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.OpenAPI != "3.1.0" || doc.Dialect != "https://json-schema.org/draft/2020-12/schema" || doc.Info.Version == "" {
		t.Errorf("header: %+v", doc)
	}
	for _, p := range []string{"/v1/interfaces/ask/v1", "/v1/interfaces/classify/v1"} {
		if _, ok := doc.Paths[p]["post"]; !ok {
			t.Errorf("missing path %s", p)
		}
	}
	// Every component is a JSON Schema 2020-12 that compiles on its own.
	c := schema.NewCompiler()
	for name, raw := range doc.Components.Schemas {
		if _, err := c.Compile("openapi/"+name, raw); err != nil {
			t.Errorf("component %s: %v", name, err)
		}
	}
	if !strings.Contains(string(doc.Components.Schemas["ask_v1_input"]), `"$id":"urn:crewkube:`) {
		t.Errorf("schemas get an $id: %s", doc.Components.Schemas["ask_v1_input"])
	}
}

func TestOpenAPIKeepsReferencesInsideSchemas(t *testing.T) {
	agent := agentConfig()
	agent.Interfaces[0].InputSchema = json.RawMessage(`{"$defs":{"p":{"type":"string"}},"type":"object","properties":{"prompt":{"$ref":"#/$defs/p"}}}`)
	doc := openAPI(agent, agent.Interfaces)
	b, _ := json.Marshal(doc["components"].(map[string]any)["schemas"].(map[string]any)["ask_v1_input"])
	c := schema.NewCompiler()
	s, err := c.Compile("withdefs", b)
	if err != nil {
		t.Fatal(err)
	}
	if problem := schema.Validate(s, []byte(`{"prompt":1}`)); !strings.Contains(problem, "prompt") {
		t.Errorf("the $ref still applies: %q", problem)
	}
}
