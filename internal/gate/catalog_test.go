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
	"testing"
)

func TestMergeCatalog(t *testing.T) {
	support, err := CatalogEntry(agentConfig(), "shop")
	if err != nil {
		t.Fatal(err)
	}
	other := agentConfig()
	other.Agent.Name = "billing"
	other.Interfaces = other.Interfaces[:1] // the same ask/v1 as support's
	billing, err := CatalogEntry(other, "")
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string][]byte{"support": support, "billing": billing}

	doc, err := MergeCatalog("shop", entries, "")
	if err != nil {
		t.Fatal(err)
	}
	paths := doc["paths"].(map[string]any)
	for _, p := range []string{"/support/v1/interfaces/ask/v1", "/support/v1/interfaces/classify/v1", "/billing/v1/interfaces/ask/v1"} {
		if paths[p] == nil {
			t.Errorf("no path %s in %v", p, paths)
		}
	}
	item := paths["/billing/v1/interfaces/ask/v1"].(map[string]any)
	server := item["servers"].([]any)[0].(map[string]any)["url"]
	if server != "http://billing.shop.svc" {
		t.Errorf("server = %v", server)
	}
	op := item["post"].(map[string]any)
	if op["operationId"] != "billing_ask_v1" {
		t.Errorf("operationId = %v", op["operationId"])
	}
	b, _ := json.Marshal(op)
	var refs struct {
		RequestBody struct {
			Content map[string]struct {
				Schema map[string]string `json:"schema"`
			} `json:"content"`
		} `json:"requestBody"`
	}
	_ = json.Unmarshal(b, &refs)
	ref := refs.RequestBody.Content["application/json"].Schema["$ref"]
	schemas := doc["components"].(map[string]any)["schemas"].(map[string]any)
	if ref != "#/components/schemas/billing_ask_v1_input" || schemas["billing_ask_v1_input"] == nil {
		t.Errorf("input ref %q does not name a prefixed schema", ref)
	}
	if schemas["Problem"] == nil {
		t.Error("the shared Problem schema is missing")
	}

	doc, err = MergeCatalog("shop", entries, "shop")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(doc["paths"].(map[string]any)); n != 2 {
		t.Errorf("application filter kept %d paths, want support's 2", n)
	}

	if _, err := MergeCatalog("shop", map[string][]byte{"x": []byte("{")}, ""); err == nil {
		t.Error("a broken entry was accepted")
	}
}
