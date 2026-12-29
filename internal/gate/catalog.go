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
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/crewkube/crewkube/internal/protocol"
)

// The interface catalog of a namespace (0001 §3, Discovery) is one ConfigMap per Agent, labeled
// app.kubernetes.io/component=catalog and crewkube.com/agent=<agent>, whose key CatalogKey holds the
// OpenAPI document of all the Agent's interfaces.
const (
	CatalogComponent = "catalog"
	CatalogKey       = "openapi.json"
)

// CatalogConfigMap names an Agent's catalog ConfigMap.
func CatalogConfigMap(agent string) string { return "crewkube-catalog-" + agent }

// catalogApplication marks the Application an entry belongs to, in the document's info.
const catalogApplication = "x-crewkube-application"

const schemaRefPrefix = "#/components/schemas/"

// CatalogEntry is an Agent's catalog document: every interface, never callers or payloads.
func CatalogEntry(agent *protocol.AgentConfig, application string) ([]byte, error) {
	doc := openAPI(agent, agent.Interfaces)
	if application != "" {
		doc["info"].(map[string]any)[catalogApplication] = application
	}
	return json.Marshal(doc)
}

// MergeCatalog joins catalog entries, keyed by agent name, into one OpenAPI 3.1 document, optionally
// only those of one Application. Paths and schema names get the agent name as their first segment
// so that equal interface names of different agents stay apart; each path names its agent's Service
// as its server, and the request goes to that server without the first segment.
func MergeCatalog(namespace string, entries map[string][]byte, application string) (map[string]any, error) {
	paths, schemas := map[string]any{}, map[string]any{}
	var security, schemes any
	for _, agent := range slices.Sorted(maps.Keys(entries)) {
		var doc map[string]any
		if err := json.Unmarshal(entries[agent], &doc); err != nil {
			return nil, fmt.Errorf("catalog entry %s: %w", agent, err)
		}
		info, _ := doc["info"].(map[string]any)
		if application != "" && info[catalogApplication] != application {
			continue
		}
		components, _ := doc["components"].(map[string]any)
		docSchemas, _ := components["schemas"].(map[string]any)
		for name, s := range docSchemas {
			if name == "Problem" {
				schemas[name] = s
				continue
			}
			schemas[agent+"_"+name] = s
		}
		docPaths, _ := doc["paths"].(map[string]any)
		for p, item := range docPaths {
			it, _ := item.(map[string]any)
			for _, op := range it {
				if o, ok := op.(map[string]any); ok {
					if id, ok := o["operationId"].(string); ok {
						o["operationId"] = agent + "_" + id
					}
					o["tags"] = []string{agent}
				}
			}
			prefixRefs(it, agent)
			it["servers"] = doc["servers"]
			paths["/"+agent+p] = it
		}
		security, schemes = doc["security"], components["securitySchemes"]
	}
	out := map[string]any{
		"openapi":           "3.1.0",
		"jsonSchemaDialect": "https://json-schema.org/draft/2020-12/schema",
		"info":              map[string]any{"title": "Interfaces in " + namespace, "version": "catalog"},
		"paths":             paths,
		"components":        map[string]any{"schemas": schemas},
	}
	if schemes != nil {
		out["security"] = security
		out["components"].(map[string]any)["securitySchemes"] = schemes
	}
	return out, nil
}

// prefixRefs renames component references in an operation to the agent's prefixed schema names.
func prefixRefs(v any, agent string) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if s, ok := val.(string); ok && k == "$ref" && strings.HasPrefix(s, schemaRefPrefix) && s != schemaRefPrefix+"Problem" {
				t[k] = schemaRefPrefix + agent + "_" + strings.TrimPrefix(s, schemaRefPrefix)
				continue
			}
			prefixRefs(val, agent)
		}
	case []any:
		for _, val := range t {
			prefixRefs(val, agent)
		}
	}
}
