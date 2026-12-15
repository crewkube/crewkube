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

package contract

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/runner"
)

// Nano is the reference implementation of the runtime contract.
func TestNano(t *testing.T) {
	Run(t, func(t *testing.T, modelsURL string) string {
		n, err := runner.New(&protocol.AgentConfig{
			Contract: protocol.ContractVersion,
			Model:    protocol.ModelConfig{Provider: "default", Protocol: protocol.OpenAIChat, Name: "m", BaseURL: modelsURL},
			Interfaces: []protocol.InterfaceConfig{{Name: "ask", Version: "v1",
				InputSchema:  json.RawMessage(`{"type":"object"}`),
				OutputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(n.Handler())
		t.Cleanup(srv.Close)
		return srv.URL
	})
}
