package gate

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakemodel"
)

func TestServerTools(t *testing.T) {
	const fn = `{"type":"function","function":{"name":"lookup","parameters":{}}}`
	for _, tc := range []struct {
		name, proto, body string
		want              []string
	}{
		{"no tools", protocol.OpenAIChat, `{"model":"m","messages":[]}`, nil},
		{"null tools", protocol.OpenAIChat, `{"tools":null}`, nil},
		{"openai functions", protocol.OpenAIChat, `{"tools":[` + fn + `,` + fn + `]}`, nil},
		{"openai web search option", protocol.OpenAIChat, `{"web_search_options":{}}`, []string{"web_search"}},
		{"openai built-in tool", protocol.OpenAIChat, `{"tools":[` + fn + `,{"type":"web_search_preview"}]}`, []string{"web_search_preview"}},
		{"openai custom tool", protocol.OpenAIChat, `{"tools":[{"type":"custom","custom":{"name":"x"}}]}`, []string{"custom"}},
		{"gemini built-in tools", protocol.OpenAIChat, `{"tools":[{"google_search":{}},{"url_context":{}},{"code_execution":{}}]}`,
			[]string{"google_search", "url_context", "code_execution"}},
		{"openai tool without a type", protocol.OpenAIChat, `{"tools":[{"function":{"name":"x"},"other":1}]}`, []string{"unknown"}},
		{"anthropic custom tools", protocol.AnthropicMessages,
			`{"tools":[{"name":"a","input_schema":{}},{"type":"custom","name":"b","input_schema":{}}]}`, nil},
		{"anthropic server tools", protocol.AnthropicMessages,
			`{"tools":[{"type":"web_search_20250305","name":"web_search"},{"type":"web_fetch_20250910"},{"type":"code_execution_20250825"},{"type":"web_search_20260101"}]}`,
			[]string{"web_search", "web_fetch", "code_execution"}},
		{"anthropic unknown type", protocol.AnthropicMessages, `{"tools":[{"type":"new_thing_20270101"}]}`, []string{"new_thing"}},
		{"anthropic function type is not plain", protocol.AnthropicMessages, `{"tools":[` + fn + `]}`, []string{"function"}},
		{"anthropic mcp connector", protocol.AnthropicMessages, `{"mcp_servers":[{"type":"url","url":"https://x"}]}`, []string{"mcp"}},
		{"openai field on anthropic is no tool", protocol.AnthropicMessages, `{"web_search_options":{}}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := serverTools(tc.proto, "", []byte(tc.body))
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("got %v %v, want %v", got, err, tc.want)
			}
		})
	}
}

// Responses API tools: functions, custom tools, and a coding agent's local shell are the runner's.
func TestServerToolsResponses(t *testing.T) {
	body := `{"tools":[{"type":"function","name":"a"},{"type":"custom","name":"apply_patch"},{"type":"local_shell"},` +
		`{"type":"namespace","name":"mcp__crewkube","tools":[{"type":"function","name":"lookupOrder"},{"type":"web_search"}]},` +
		`{"type":"web_search"},{"type":"mcp","server_url":"https://x"},{"type":"code_interpreter"}]}`
	got, err := serverTools(protocol.OpenAIChat, protocol.ResponsesRoute, []byte(body))
	if err != nil || !slices.Equal(got, []string{"web_search", "mcp", "code_interpreter"}) {
		t.Errorf("got %v %v", got, err)
	}
}

// What the gate cannot read the same way as the provider is refused (fail closed).
func TestServerToolsUnreadable(t *testing.T) {
	for _, body := range []string{
		``, `[]`, `{"tools":`, `{"tools":{}}`, `{"tools":[1]}`, `{"tools":[{"type":1}]}`, `{} {}`,
		`{"tools":[],"tools":[{"type":"web_search_20250305"}]}`,
		`{"tools":[{"type":"function","type":"web_search_preview"}]}`,
	} {
		if got, err := serverTools(protocol.OpenAIChat, "", []byte(body)); err == nil {
			t.Errorf("%s: got %v, want an error", body, got)
		}
	}
}

func TestRefusedServerTool(t *testing.T) {
	for _, tc := range []struct {
		found, allowed []string
		want           string
	}{
		{nil, nil, ""},
		{[]string{"web_search"}, nil, "web_search"},
		{[]string{"web_search"}, []string{"web_search"}, ""},
		{[]string{"web_search", "code_execution"}, []string{"web_search"}, "code_execution"},
		{[]string{"unknown"}, []string{"unknown"}, "unknown"}, // never allowed
	} {
		if got := refusedServerTool(tc.found, tc.allowed); got != tc.want {
			t.Errorf("%v of %v: got %q, want %q", tc.found, tc.allowed, got, tc.want)
		}
	}
}

// The model route refuses a provider-run tool unless the Agent lists it, and forwards the
// request unchanged otherwise (0002 §4.2).
func TestModelRouteRefusesServerTools(t *testing.T) {
	e := newEnv(t, options{}, fakemodel.Reply{Text: "ok"}, fakemodel.Reply{Text: "ok"}, fakemodel.Reply{Text: "ok"})
	internal := httptest.NewServer(e.gate.Internal())
	defer internal.Close()
	models := internal.URL + "/internal/models/local/chat/completions"
	e.gate.mu.Lock()
	e.gate.runs["live"] = &run{id: "run-1", budget: e.gate.newRunBudget(noBudget)}
	e.gate.mu.Unlock()

	search := `{"model":"small","messages":[],"tools":[{"type":"function","function":{"name":"f","parameters":{}}},{"google_search":{}}]}`
	for body, want := range map[string]string{
		search: "google_search",
		`{"model":"small","messages":[],"web_search_options":{}}`: "web_search",
		`{"model":"small","messages":[]`:                          "cannot read",
	} {
		resp, b := call(t, models, "live", body)
		if resp.StatusCode != 400 || code(t, b) != protocol.ServerToolNotAllowed || !strings.Contains(b, want) {
			t.Errorf("%s: got %d %s", body, resp.StatusCode, b)
		}
	}
	if n := len(e.model.Requests()); n != 0 {
		t.Errorf("the model got %d refused requests", n)
	}
	if resp, b := call(t, models, "live", `{"model":"small","messages":[],"tools":[{"type":"function","function":{"name":"f","parameters":{}}}]}`); resp.StatusCode != 200 {
		t.Errorf("function tool: got %d %s", resp.StatusCode, b)
	}

	e.gate.cfg.Agent.Model.ServerTools = []string{"google_search"}
	if resp, b := call(t, models, "live", search); resp.StatusCode != 200 {
		t.Errorf("listed tool: got %d %s", resp.StatusCode, b)
	}
	reqs := e.model.Requests()
	if len(reqs) != 2 || len(reqs[1].Body["tools"].([]any)) != 2 {
		t.Errorf("the model got %d requests, last %v", len(reqs), reqs)
	}
}
