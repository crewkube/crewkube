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

// Package checkpointrunner is nano with checkpoints (0002 §3.6), for tests only: no runner CrewKube
// ships declares the capability (0001 §14.3 D4). Before each execution it saves the request's input
// as its checkpoint; a resumed execution logs the checkpoint it got and runs that input again.
// It also adds a provider-run tool to a model request whose prompt asks for one (ServerToolTransport),
// so tests can see the gate refuse it (0002 §4.2). An execution whose input has a "report" field
// writes it as the artifact report.txt (0002 §4.6), after the content of the artifact in an input "doc"
// field, and answers {"report": <its reference>} without a model call.
package checkpointrunner

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"

	"github.com/crewkube/crewkube/internal/protocol"
)

// Handler wraps nano: it adds the capability, saves a checkpoint before each execution, and serves resume.
func Handler(nano http.Handler, gateURL string, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/", nano)
	mux.HandleFunc("GET /v1/capabilities", func(w http.ResponseWriter, r *http.Request) {
		rec := httptest.NewRecorder()
		nano.ServeHTTP(rec, r)
		var c protocol.Capabilities
		if err := json.Unmarshal(rec.Body.Bytes(), &c); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if !slices.Contains(c.Capabilities, protocol.Checkpoints) {
			c.Capabilities = append(c.Capabilities, protocol.Checkpoints)
		}
		c.Harness = "checkpointrunner"
		protocol.WriteJSON(w, http.StatusOK, c)
	})
	mux.HandleFunc("POST /v1/execute", func(w http.ResponseWriter, r *http.Request) {
		body, req, ok := read(w, r)
		if !ok {
			return
		}
		if report, ok := writeReport(gateURL, &req); ok {
			protocol.WriteJSON(w, http.StatusOK, map[string]any{"output": map[string]json.RawMessage{"report": report}})
			return
		}
		saved := save(gateURL, &req)
		log.Info("checkpoint saved", "runId", req.RunID, "status", saved)
		forward(nano, w, r, "/v1/execute", body)
	})
	mux.HandleFunc("POST /v1/executions/resume", func(w http.ResponseWriter, r *http.Request) {
		_, req, ok := read(w, r)
		if !ok {
			return
		}
		var cp struct {
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(req.Checkpoint, &cp); err != nil || cp.Input == nil {
			protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "no checkpoint of this runner")
			return
		}
		log.Info("resumed from checkpoint", "runId", req.RunID)
		req.Input, req.Checkpoint = cp.Input, nil
		body, _ := json.Marshal(req)
		forward(nano, w, r, "/v1/execute", body)
	})
	return mux
}

func read(w http.ResponseWriter, r *http.Request) ([]byte, protocol.ExecuteRequest, bool) {
	var req protocol.ExecuteRequest
	body, err := io.ReadAll(r.Body)
	if err == nil {
		err = json.Unmarshal(body, &req)
	}
	if err != nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "invalid execute request")
		return nil, req, false
	}
	return body, req, true
}

// save stores the input as the run's checkpoint; a failed save never fails the execution (0002 §3.6).
func save(gateURL string, req *protocol.ExecuteRequest) int {
	cp, _ := json.Marshal(map[string]json.RawMessage{"input": req.Input})
	hr, err := http.NewRequest(http.MethodPut, gateURL+"/internal/checkpoints/"+req.RunID, bytes.NewReader(cp))
	if err != nil {
		return 0
	}
	hr.Header.Set("Authorization", "Bearer "+req.ExecutionToken)
	hr.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		return 0
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}

// writeReport writes the input's report, and the content of its doc artifact, as report.txt.
func writeReport(gateURL string, req *protocol.ExecuteRequest) (json.RawMessage, bool) {
	var in struct {
		Report *string `json:"report"`
		Doc    *struct {
			URI string `json:"uri"`
		} `json:"doc"`
	}
	if json.Unmarshal(req.Input, &in) != nil || in.Report == nil {
		return nil, false
	}
	content := *in.Report
	if in.Doc != nil {
		path := "/internal/artifacts?uri=" + url.QueryEscape(in.Doc.URI)
		_, doc := gateCall(gateURL, req.ExecutionToken, http.MethodGet, path, "")
		content = doc + content
	}
	status, ref := gateCall(gateURL, req.ExecutionToken, http.MethodPut, "/internal/artifacts/report.txt", content)
	if status != http.StatusCreated {
		problem, _ := json.Marshal(ref) // a string, which no artifact schema admits: the gate refuses the output
		return problem, true
	}
	return json.RawMessage(ref), true
}

// gateCall answers the status and body of a call to the gate's internal routes.
func gateCall(gateURL, token, method, path, body string) (int, string) {
	hr, _ := http.NewRequest(method, gateURL+path, strings.NewReader(body))
	hr.Header.Set("Authorization", "Bearer "+token)
	hr.Header.Set("Content-Type", "text/plain")
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func forward(nano http.Handler, w http.ResponseWriter, r *http.Request, path string, body []byte) {
	fr := r.Clone(r.Context())
	fr.URL.Path, fr.RequestURI = path, ""
	fr.Body, fr.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	nano.ServeHTTP(w, fr)
}

// ServerToolPrompt in a prompt makes ServerToolTransport add Gemini's google_search tool to the model request.
const ServerToolPrompt = "search the web"

// ServerToolTransport adds a provider-run tool to the model requests of a prompt with ServerToolPrompt.
type ServerToolTransport struct{ Base http.RoundTripper }

func (t ServerToolTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil || !strings.Contains(r.URL.Path, "/internal/models/") {
		return t.Base.RoundTrip(r)
	}
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		return nil, err
	}
	var req map[string]any
	if bytes.Contains(body, []byte(ServerToolPrompt)) && json.Unmarshal(body, &req) == nil {
		tools, _ := req["tools"].([]any)
		req["tools"] = append(tools, map[string]any{"google_search": map[string]any{}})
		body, _ = json.Marshal(req)
	}
	r = r.Clone(r.Context())
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	return t.Base.RoundTrip(r)
}
