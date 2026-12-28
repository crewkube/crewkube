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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/crewkube/crewkube/internal/protocol"
)

// authenticate returns the verified caller's subject, or a reason the token was refused.
func (g *Gate) authenticate(r *http.Request) (subject, refused string) {
	raw, ok := strings.CutPrefix(r.Header.Get(authorization), "Bearer ")
	if !ok || raw == "" {
		return "", "a bearer token is required"
	}
	token, err := g.verifier.Verify(r.Context(), raw)
	if err != nil {
		if c := g.issuerCaller(r); c != nil {
			return c.subject(), ""
		}
		return "", "the token is not valid for this agent"
	}
	return token.Subject, ""
}

// CallerAudience is the audience of caller tokens of named issuers for one agent (0001 §7.3, V7).
func CallerAudience(namespace, agent string) string { return "crewkube.com/" + namespace + "/" + agent }

// issuerCaller is the request's caller when it came with a valid token of a named issuer that an
// allowedCallers entry of the agent names, else nil.
func (g *Gate) issuerCaller(r *http.Request) *issuerCaller {
	if g.cfg.UserIssuers == nil || len(g.callerIssuers()) == 0 {
		return nil
	}
	raw, _ := strings.CutPrefix(r.Header.Get(authorization), "Bearer ")
	agent := g.cfg.Agent.Agent
	c, err := g.cfg.UserIssuers.verifyCaller(r.Context(), raw, CallerAudience(agent.Namespace, agent.Name))
	if err != nil || !slices.Contains(g.callerIssuers(), c.name) {
		return nil
	}
	return c
}

// callerIssuers names the issuers some interface admits callers of.
func (g *Gate) callerIssuers() []string {
	var names []string
	for _, allowed := range g.cfg.Callers {
		for _, a := range allowed {
			if rest, ok := strings.CutPrefix(a, issuerPrefix); ok {
				name, _, _ := strings.Cut(rest, "#")
				names = append(names, name)
			}
		}
	}
	return names
}

// allows says whether subject may call iface. An issuer caller is admitted by issuer:<name>, or by
// issuer:<name>#<group> for a group its token lists; the token is checked again for its groups.
func (g *Gate) allows(r *http.Request, iface protocol.Interface, subject string) bool {
	allowed := g.cfg.Callers[iface]
	if !strings.HasPrefix(subject, issuerPrefix) {
		return slices.Contains(allowed, subject)
	}
	c := g.issuerCaller(r)
	if c == nil || c.subject() != subject {
		return false
	}
	return slices.ContainsFunc(allowed, func(a string) bool {
		name, group, grouped := strings.Cut(strings.TrimPrefix(a, issuerPrefix), "#")
		return strings.HasPrefix(a, issuerPrefix) && name == c.name && (!grouped || slices.Contains(c.groups, group))
	})
}

// callable lists the interfaces the caller may call, in configuration order.
func (g *Gate) callable(r *http.Request, subject string) []protocol.InterfaceConfig {
	var out []protocol.InterfaceConfig
	for _, ic := range g.cfg.Agent.Interfaces {
		if g.allows(r, protocol.Interface{Name: ic.Name, Version: ic.Version}, subject) {
			out = append(out, ic)
		}
	}
	return out
}

type interfaceSummary struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
}

type interfaceDetail struct {
	interfaceSummary
	InputSchema  json.RawMessage `json:"inputSchema"`
	OutputSchema json.RawMessage `json:"outputSchema"`
}

// discovery serves GET /v1/interfaces, /v1/interfaces/{name}/{version}, and /v1/openapi.json
// (0001 §3, Interface contract). Each lists only what the caller may call.
func (g *Gate) discovery(mux *http.ServeMux) {
	auth := func(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			subject, refused := g.authenticate(r)
			if refused != "" {
				protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, refused)
				return
			}
			next(w, r, subject)
		}
	}
	mux.HandleFunc("GET /v1/interfaces", auth(func(w http.ResponseWriter, r *http.Request, subject string) {
		callable := g.callable(r, subject)
		list := make([]interfaceSummary, 0, len(callable))
		for _, ic := range callable {
			list = append(list, interfaceSummary{ic.Name, ic.Version, ic.Description})
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]any{"interfaces": list})
	}))
	mux.HandleFunc("GET /v1/interfaces/{name}/{version}", auth(func(w http.ResponseWriter, r *http.Request, subject string) {
		iface := protocol.Interface{Name: r.PathValue("name"), Version: r.PathValue("version")}
		if !g.known(iface) {
			protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "unknown interface or version")
			return
		}
		for _, ic := range g.callable(r, subject) {
			if ic.Name == iface.Name && ic.Version == iface.Version {
				protocol.WriteJSON(w, http.StatusOK, interfaceDetail{
					interfaceSummary{ic.Name, ic.Version, ic.Description}, ic.InputSchema, ic.OutputSchema})
				return
			}
		}
		protocol.WriteProblem(w, http.StatusForbidden, protocol.Forbidden, "the caller is not allowed")
	}))
	mux.HandleFunc("GET /v1/openapi.json", auth(func(w http.ResponseWriter, r *http.Request, subject string) {
		protocol.WriteJSON(w, http.StatusOK, openAPI(g.cfg.Agent, g.callable(r, subject)))
	}))
}

// openAPI is the OpenAPI 3.1 document of the given interfaces. Each schema becomes a component with
// its own $id, so references inside it ("#/$defs/...") still resolve within the schema.
func openAPI(agent *protocol.AgentConfig, ifaces []protocol.InterfaceConfig) map[string]any {
	ref := func(name string) map[string]any { return map[string]any{"$ref": "#/components/schemas/" + name} }
	base := "urn:crewkube:" + agent.Agent.Namespace + ":" + agent.Agent.Name + ":"
	schemas := map[string]any{"Problem": map[string]any{
		"type": "object",
		"properties": map[string]any{
			"title": map[string]any{"type": "string"}, "status": map[string]any{"type": "integer"},
			"detail": map[string]any{"type": "string"}, "code": map[string]any{"type": "string"},
		},
		"required": []string{"title", "status", "code"},
	}}
	paths := map[string]any{}
	for _, ic := range ifaces {
		id := ic.Name + "_" + ic.Version
		schemas[id+"_input"] = withID(ic.InputSchema, base+ic.Name+":"+ic.Version+":input")
		schemas[id+"_output"] = withID(ic.OutputSchema, base+ic.Name+":"+ic.Version+":output")
		op := map[string]any{
			"operationId": id,
			"requestBody": map[string]any{"required": true, "content": map[string]any{
				"application/json": map[string]any{"schema": ref(id + "_input")}}},
			"responses": map[string]any{
				"200": map[string]any{"description": "The output.", "content": map[string]any{
					"application/json": map[string]any{"schema": ref(id + "_output")}}},
				"default": map[string]any{"description": "A problem (RFC 9457) with a stable code.", "content": map[string]any{
					"application/problem+json": map[string]any{"schema": ref("Problem")}}},
			},
		}
		if ic.Description != "" {
			op["summary"] = ic.Description
		}
		paths["/v1/interfaces/"+ic.Name+"/"+ic.Version] = map[string]any{"post": op}
	}
	return map[string]any{
		"openapi":           "3.1.0",
		"jsonSchemaDialect": "https://json-schema.org/draft/2020-12/schema",
		"info":              map[string]any{"title": agent.Agent.Name, "version": configVersion(agent)},
		"servers":           []any{map[string]any{"url": "http://" + agent.Agent.Name + "." + agent.Agent.Namespace + ".svc"}},
		"paths":             paths,
		"security":          []any{map[string]any{"serviceAccountToken": []string{}}},
		"components": map[string]any{
			"schemas": schemas,
			"securitySchemes": map[string]any{"serviceAccountToken": map[string]any{
				"type": schemeHTTP, "scheme": "bearer", "bearerFormat": "JWT",
				"description": "A ServiceAccount token with the audience crewkube.com/" + agent.Agent.Namespace + ".",
			}},
		},
	}
}

// withID gives a schema an $id unless it has one.
func withID(raw json.RawMessage, id string) any {
	var s map[string]any
	if json.Unmarshal(raw, &s) != nil {
		return raw
	}
	if _, ok := s["$id"]; !ok {
		s["$id"] = id
	}
	return s
}

// configVersion identifies the agent configuration, as the document's info.version.
func configVersion(agent *protocol.AgentConfig) string {
	b, _ := json.Marshal(agent)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:10]
}
