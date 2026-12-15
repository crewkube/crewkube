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

package runner

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/crewkube/crewkube/test/fakemodel"
)

const execute = `{"runId":"r1","executionToken":"tok","interface":{"name":"ask","version":"v1"},"input":{"prompt":"Hi"}}`

func serve(t *testing.T, replies ...fakemodel.Reply) (*httptest.Server, *fakemodel.Server) {
	t.Helper()
	model := fakemodel.New(replies...)
	modelSrv := httptest.NewServer(model)
	t.Cleanup(modelSrv.Close)
	nano := httptest.NewServer(New(Config{ModelsURL: modelSrv.URL + "/v1", Model: "m", Instructions: "Be brief."}).Handler())
	t.Cleanup(nano.Close)
	return nano, model
}

func post(t *testing.T, url, body string) (int, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(b))
}

func TestExecuteSendsTheModelCallWithTheExecutionToken(t *testing.T) {
	nano, model := serve(t, fakemodel.Reply{Text: "Hello"})
	status, body := post(t, nano.URL+"/v1/execute", execute)
	if status != 200 || body != `{"output":{"text":"Hello"}}` {
		t.Fatalf("got %d %s", status, body)
	}
	req := model.Requests()[0]
	if req.Header.Get("Authorization") != "Bearer tok" {
		t.Errorf("execution token not sent: %q", req.Header.Get("Authorization"))
	}
	msgs, _ := json.Marshal(req.Body["messages"])
	if string(msgs) != `[{"content":"Be brief.","role":"system"},{"content":"Hi","role":"user"}]` {
		t.Errorf("messages: %s", msgs)
	}
}

func TestExecuteErrors(t *testing.T) {
	nano, _ := serve(t, fakemodel.Reply{Status: 500})
	if status, body := post(t, nano.URL+"/v1/execute", `nonsense`); status != 400 {
		t.Errorf("bad request: %d %s", status, body)
	}
	if status, body := post(t, nano.URL+"/v1/execute", execute); status != 503 || !strings.Contains(body, "ModelUnavailable") {
		t.Errorf("model failure: %d %s", status, body)
	}
}

func TestMandatoryRoutes(t *testing.T) {
	nano, _ := serve(t)
	for _, path := range []string{"/health/live", "/health/ready", "/v1/capabilities"} {
		resp, err := http.Get(nano.URL + path)
		if err != nil || resp.StatusCode != 200 {
			t.Errorf("%s: %v %v", path, resp, err)
		}
	}
}
