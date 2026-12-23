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

package gatewaycontract

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/crewkube/crewkube/test/fakemodel"
)

// TestFakeModel keeps the suite honest: the fake model behind an alias meets the contract.
func TestFakeModel(t *testing.T) {
	served := fakemodel.New(fakemodel.Reply{Text: "yes",
		Logprobs: []fakemodel.TokenLogprob{{Token: "yes", Logprob: -0.01}}})
	served.ServedModel = "big-model-2026-12"
	exhausted := fakemodel.New(fakemodel.Reply{Status: http.StatusTooManyRequests, RetryAfter: "2"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		var req struct{ Model string }
		_ = json.Unmarshal(body, &req)
		if req.Model == "exhausted" {
			exhausted.ServeHTTP(w, r)
			return
		}
		served.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	Run(t, Target{URL: srv.URL + "/v1", Model: "alias", ExhaustedModel: "exhausted"})
}

// TestGateway runs the suite against a real gateway: make gateway-contract URL=… MODEL=… (key in GATEWAY_KEY).
func TestGateway(t *testing.T) {
	url := os.Getenv("GATEWAY_URL")
	if url == "" {
		t.Skip("GATEWAY_URL not set")
	}
	Run(t, Target{URL: url, Model: os.Getenv("GATEWAY_MODEL"), Key: os.Getenv("GATEWAY_KEY"),
		ExhaustedModel: os.Getenv("GATEWAY_EXHAUSTED_MODEL")})
}
