package gate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"

	"github.com/crewkube/crewkube/internal/protocol"
)

// maxModelRequest bounds a model request the gate reads to check its tools; far above any context window.
const maxModelRequest = 32 << 20

// toolVersion is the date suffix of a versioned provider tool type, such as web_search_20250305.
var toolVersion = regexp.MustCompile(`_[0-9]{8}$`)

// errUnreadable: the gate cannot read the request's tools, so it refuses it (fail closed).
var errUnreadable = errors.New("the gate cannot read the model request's tools")

// serverTools names the tools in a model request that the runner does not run itself: every tool
// that is not a plain function, by its type without a version date, plus "mcp" for an MCP connector
// and "web_search" for OpenAI's web search option (0002 §4.2). Unknown tool types count too.
func serverTools(proto, path string, body []byte) ([]string, error) {
	top, err := object(body)
	if err != nil {
		return nil, err
	}
	var names []string
	add := func(name string) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	plain := "custom" // Anthropic: a tool without a type, or of type custom, is the runner's
	switch proto {
	case protocol.AnthropicMessages:
		if _, ok := top["mcp_servers"]; ok {
			add("mcp")
		}
	case protocol.OpenAIChat:
		plain = "function"
		if _, ok := top["web_search_options"]; ok {
			add("web_search")
		}
	}
	// Responses API tools the runner runs itself: functions, custom (free-form) tools, and the shell
	// a coding agent runs in its own sandbox.
	responsesPlain := []string{"function", "custom", "local_shell"}
	raw, ok := top["tools"]
	if !ok || string(raw) == "null" {
		return names, nil
	}
	var tools []json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return nil, errUnreadable
	}
	for _, t := range tools {
		tool, err := object(t)
		if err != nil {
			return nil, err
		}
		var kind string
		if v, ok := tool["type"]; ok && json.Unmarshal(v, &kind) != nil {
			return nil, errUnreadable
		}
		switch {
		case path == protocol.ResponsesRoute && kind == "namespace":
			// A namespace groups tools, such as an MCP server's at a coding agent; each counts on its own.
			inner, err := serverTools(proto, path, append([]byte(`{"tools":`), append(tool["tools"], '}')...))
			if err != nil {
				return nil, err
			}
			for _, name := range inner {
				add(name)
			}
		case path == protocol.ResponsesRoute && slices.Contains(responsesPlain, kind):
		case path != protocol.ResponsesRoute && (kind == plain || kind == "" && proto == protocol.AnthropicMessages):
		case kind != "":
			add(toolVersion.ReplaceAllString(kind, ""))
		case len(tool) == 1: // a built-in tool named by its only key, as Gemini's {"google_search": {}}
			for k := range tool {
				add(k)
			}
		default:
			add("unknown")
		}
	}
	return names, nil
}

// object reads a JSON object's members, refusing a duplicate key: the provider might read another
// copy than the gate did.
func object(data []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errUnreadable
	}
	out := map[string]json.RawMessage{}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, errUnreadable
		}
		key, _ := t.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, errUnreadable
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("%w: %q appears twice", errUnreadable, key)
		}
		out[key] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, errUnreadable
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errUnreadable // trailing data after the object
	}
	return out, nil
}

// refusedServerTool is the first tool of the request the Agent does not list in model.serverTools.
func refusedServerTool(found, allowed []string) string {
	for _, name := range found {
		if name == "unknown" || !slices.Contains(allowed, name) {
			return name
		}
	}
	return ""
}

// checkServerTools reads the model request and refuses it if it carries a provider-run tool the
// Agent does not list (0002 §4.2); otherwise it puts the body back for forwarding.
func (g *Gate) checkServerTools(w http.ResponseWriter, r *http.Request) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxModelRequest))
	if err != nil {
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			protocol.WriteProblem(w, http.StatusRequestEntityTooLarge, protocol.PayloadTooLarge, "the model request is too large")
			return false
		}
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.ServerToolNotAllowed, errUnreadable.Error())
		return false
	}
	found, err := serverTools(g.cfg.Agent.Model.Protocol, r.PathValue("path"), body)
	if err != nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.ServerToolNotAllowed, err.Error())
		return false
	}
	if name := refusedServerTool(found, g.cfg.Agent.Model.ServerTools); name != "" {
		slog.Warn("model request refused: provider-run tool", "tool", name)
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.ServerToolNotAllowed,
			fmt.Sprintf("the model request carries the provider-run tool %q, which the Agent does not list in model.serverTools", name))
		return false
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return true
}
