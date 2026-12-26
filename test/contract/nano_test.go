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
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/runner"
	"github.com/crewkube/crewkube/test/checkpointrunner"
)

// Nano is the reference implementation of the runtime contract.
func TestNano(t *testing.T) {
	Run(t, func(t *testing.T, cfg *protocol.AgentConfig) string {
		n, err := runner.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(n.Handler())
		t.Cleanup(srv.Close)
		return srv.URL
	})
}

// TestCheckpointRunner checks the test runner with checkpoints, which proves the checkpoint rules (0002 §3.6).
func TestCheckpointRunner(t *testing.T) {
	Run(t, func(t *testing.T, cfg *protocol.AgentConfig) string {
		n, err := runner.New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
		srv := httptest.NewServer(checkpointrunner.Handler(n.Handler(), cfg.GateURL, quiet))
		t.Cleanup(srv.Close)
		return srv.URL
	})
}
