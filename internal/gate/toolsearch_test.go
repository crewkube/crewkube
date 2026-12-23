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
	"slices"
	"strings"
	"testing"

	"github.com/crewkube/crewkube/internal/protocol"
)

// searchGate is a gate with three tools on one target, lookupOrder pinned, and tool search on.
func searchGate(t *testing.T, target string, limits *protocol.Limits) *Gate {
	t.Helper()
	lookup := lookupTool(t, target)
	refund := lookup
	refund.Name, refund.Description = "refundOrder", "Refund an order that was paid."
	track := lookup
	track.Name, track.Description = "trackParcel", "Track a parcel with the carrier."
	g := toolGate(t, limits, nil, lookup, refund, track)
	g.cfg.ToolSearch = &ToolSearch{Pinned: []string{"lookupOrder"}}
	return g
}

func listedNames(t *testing.T, g *Gate) []string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/internal/tools", nil)
	req.Header.Set("Authorization", "Bearer live")
	rec := httptest.NewRecorder()
	g.Internal().ServeHTTP(rec, req)
	var list protocol.ToolList
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	names := make([]string, 0, len(list.Tools))
	for _, d := range list.Tools {
		names = append(names, d.Name)
	}
	return names
}

func TestToolSearchList(t *testing.T) {
	g := searchGate(t, "http://peer", nil)
	if got := listedNames(t, g); !slices.Equal(got, []string{"lookupOrder", ToolsSearch, ToolsCall}) {
		t.Errorf("listed %v, want the pinned tool and the two search tools", got)
	}
	g.cfg.ToolSearch = nil
	if got := listedNames(t, g); len(got) != 3 || slices.Contains(got, ToolsSearch) {
		t.Errorf("without tool search every tool is listed: %v", got)
	}
}

func TestToolSearchFinds(t *testing.T) {
	g := searchGate(t, "http://peer", nil)
	status, body := invokeTool(t, g, ToolsSearch, `{"arguments":{"query":"refund an order"}}`)
	var answer struct {
		Result struct{ Tools []protocol.ToolDefinition }
	}
	if status != 200 || json.Unmarshal([]byte(body), &answer) != nil {
		t.Fatalf("%d %s", status, body)
	}
	names := make([]string, 0, len(answer.Result.Tools))
	for _, d := range answer.Result.Tools {
		names = append(names, d.Name)
	}
	// refundOrder matches three words, lookupOrder two ("order" and "an" in "an order"), trackParcel one ("a").
	if len(names) == 0 || names[0] != "refundOrder" || len(answer.Result.Tools[0].InputSchema) == 0 {
		t.Errorf("found %v, want refundOrder first with its schema: %s", names, body)
	}
	if _, body := invokeTool(t, g, ToolsSearch, `{"arguments":{"query":"xyzzy"}}`); !strings.Contains(body, `"tools":[]`) {
		t.Errorf("no match finds nothing: %s", body)
	}
}

func TestToolSearchCall(t *testing.T) {
	target := &peer{status: 200, body: `{"refunded":true}`}
	srv := httptest.NewServer(target)
	t.Cleanup(srv.Close)
	g := searchGate(t, srv.URL, nil)

	status, body := invokeTool(t, g, ToolsCall, `{"arguments":{"name":"refundOrder","arguments":{"orderId":"4711"}}}`)
	if status != 200 || !strings.Contains(body, `"refunded":true`) || len(target.seen()) != 1 {
		t.Fatalf("tools_call reaches the declared tool: %d %s", status, body)
	}
	// Undeclared names and invalid arguments are errors the model can act on, and reach no target.
	for _, args := range []string{`{"name":"deleteEverything","arguments":{}}`, `{"name":"refundOrder","arguments":{"orderId":1}}`} {
		if status, body := invokeTool(t, g, ToolsCall, `{"arguments":`+args+`}`); status != 200 || !strings.Contains(body, `"InvalidInput"`) {
			t.Errorf("%s: %d %s", args, status, body)
		}
	}
	if len(target.seen()) != 1 {
		t.Errorf("an undeclared or invalid call reached the target")
	}
}

func TestToolSearchCountsLikeADirectCall(t *testing.T) {
	target := &peer{status: 200, body: `{}`}
	srv := httptest.NewServer(target)
	t.Cleanup(srv.Close)
	g := searchGate(t, srv.URL, &protocol.Limits{ToolCalls: 1})
	call := `{"arguments":{"name":"trackParcel","arguments":{"orderId":"1"}}}`
	if status, _ := invokeTool(t, g, ToolsCall, call); status != 200 {
		t.Fatalf("first call: %d", status)
	}
	if status, body := invokeTool(t, g, ToolsCall, call); status != http.StatusUnprocessableEntity || !strings.Contains(body, protocol.BudgetExceeded) {
		t.Errorf("the second call exceeds limits.toolCalls: %d %s", status, body)
	}
}

func TestSearchToolsAreReservedWithoutToolSearch(t *testing.T) {
	g := toolGate(t, nil, nil, lookupTool(t, "http://peer"))
	if status, _ := invokeTool(t, g, ToolsSearch, `{"arguments":{"query":"x"}}`); status != http.StatusNotFound {
		t.Errorf("tools_search without tool search: %d, want 404", status)
	}
}
