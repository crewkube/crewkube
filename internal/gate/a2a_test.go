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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/test/fakea2a"
)

const anyJSON = `{"type":"object"}`

func a2aTool(t *testing.T, srvURL string) Tool {
	return Tool{Name: "lookupOrder", Description: "Look up an order.", InputSchema: json.RawMessage(anyJSON),
		URL: srvURL + "/a2a", TokenFile: tokenFile(t),
		A2A: &A2ATool{Provider: "orders", Skill: "lookup", CardURL: srvURL + "/.well-known/agent-card.json"}}
}

func TestA2ATool(t *testing.T) {
	server := fakea2a.New([]string{"lookup"}, false, "")
	srv := httptest.NewServer(server)
	defer srv.Close()
	deps := NewDependencies(make(reports, 10))
	g := toolGate(t, nil, deps, a2aTool(t, srv.URL))

	status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"orderId":"4711"}}`)
	if status != http.StatusOK || !strings.Contains(body, `"result":{"echo":{"orderId":"4711"}}`) {
		t.Errorf("a completed task answers its data part: %d %s", status, body)
	}
	if c := server.Calls(); len(c) != 1 || c[0].Authorization != "Bearer peer-token-value" ||
		c[0].CallChain != "shop/front,shop/support" || c[0].Version != "1.0" {
		t.Errorf("calls: %+v", c)
	}
	if d := g.runs["live"].seenTools()["orders"]; !strings.HasPrefix(d, "sha256:") {
		t.Errorf("the run records the skills' digest: %q", d)
	}
	if _, body := invokeTool(t, g, "lookupOrder", `{"arguments":{"text":true}}`); !strings.Contains(body, `"result":{"text":"order 4711 shipped"}`) {
		t.Errorf("a text answer becomes {text}: %s", body)
	}
	for args, want := range map[string]string{`{"fail":true}`: "no such order", `{"ask":true}`: "asks for more input"} {
		_, body := invokeTool(t, g, "lookupOrder", `{"arguments":`+args+`}`)
		var a protocol.ToolAnswer
		if json.Unmarshal([]byte(body), &a) != nil || a.Error == nil || a.Error.Code != protocol.ToolFailed ||
			!strings.Contains(a.Error.Detail, want) {
			t.Errorf("%s: %s", args, body)
		}
	}
	if got := failingDetail(deps, "toolprovider/orders"); got != "" {
		t.Errorf("a reachable agent with the skill is no degradation: %q", got)
	}
}

func TestA2AToolMissingSkill(t *testing.T) {
	srv := httptest.NewServer(fakea2a.New([]string{"other"}, false, ""))
	defer srv.Close()
	deps := NewDependencies(make(reports, 10))
	g := toolGate(t, nil, deps, a2aTool(t, srv.URL))
	if got := callCode(t, g, `{"arguments":{}}`); got != protocol.ToolFailed {
		t.Errorf("a skill missing from the card: %s", got)
	}
	if got := failingDetail(deps, "toolprovider/orders"); !strings.Contains(got, "no skill lookup") {
		t.Errorf("degraded: %q", got)
	}
}

func TestA2AToolCancelledAtTheDeadline(t *testing.T) {
	server := fakea2a.New([]string{"lookup"}, true, "")
	srv := httptest.NewServer(server)
	defer srv.Close()
	a2aPollInterval = 50 * time.Millisecond
	g := toolGate(t, nil, nil, a2aTool(t, srv.URL))
	g.runs["live"].deadline = time.Now().Add(2 * time.Second)
	status, body := invokeTool(t, g, "lookupOrder", `{"arguments":{}}`)
	if status != http.StatusGatewayTimeout || !strings.Contains(body, protocol.DeadlineExceeded) {
		t.Errorf("got %d %s", status, body)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c := server.Calls(); len(c) == 2 && c[1].Canceled {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("the task is cancelled: %+v", server.Calls())
}

func TestA2AToolUnreachable(t *testing.T) {
	deps := NewDependencies(make(reports, 10))
	g := toolGate(t, nil, deps, a2aTool(t, "http://127.0.0.1:1"))
	if got := callCode(t, g, `{"arguments":{}}`); got != protocol.ToolFailed {
		t.Errorf("an unreachable agent: %s", got)
	}
	if got := failingDetail(deps, "toolprovider/orders"); got == "" {
		t.Error("an unreachable agent is reported")
	}
}

func failingDetail(d *Dependencies, dependency string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failing[dependency]
}
