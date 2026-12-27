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

// Command checkpointrunner serves the test runner with checkpoints, for the e2e tests.
package main

import (
	"flag"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/runner"
	"github.com/crewkube/crewkube/test/checkpointrunner"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8081", "loopback address of the runner protocol")
	config := flag.String("config", protocol.AgentConfigPath, "agent configuration (0002 §2)")
	flag.Parse()
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := protocol.ReadAgentConfig(*config)
	if err != nil {
		log.Error("invalid agent configuration", "error", err)
		os.Exit(1)
	}
	http.DefaultTransport = checkpointrunner.ServerToolTransport{Base: http.DefaultTransport} // nano's client uses it
	n, err := runner.New(cfg)
	if err != nil {
		log.Error("invalid agent configuration", "error", err)
		os.Exit(1)
	}
	s := &http.Server{Addr: *listen, Handler: checkpointrunner.Handler(n.Handler(), cfg.GateURL, log),
		ReadHeaderTimeout: 10 * time.Second}
	log.Info("checkpoint runner started", "listen", *listen)
	if err := s.ListenAndServe(); err != nil {
		log.Error("server stopped", "error", err)
		os.Exit(1)
	}
}
