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
package checkpointrunner

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"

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

func forward(nano http.Handler, w http.ResponseWriter, r *http.Request, path string, body []byte) {
	fr := r.Clone(r.Context())
	fr.URL.Path, fr.RequestURI = path, ""
	fr.Body, fr.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	nano.ServeHTTP(w, fr)
}
