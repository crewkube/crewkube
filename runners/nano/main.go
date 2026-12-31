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

// Command nano runs nano, CrewKube's built-in runner (image runner-nano). Its code is internal/runner.
package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/runner"
	"github.com/crewkube/crewkube/internal/telemetry"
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
	n, err := runner.New(cfg)
	if err != nil {
		log.Error("invalid agent configuration", "error", err)
		os.Exit(1)
	}
	s := &http.Server{Addr: *listen, Handler: n.Handler(), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	// Spans go to the gate's OTLP route, which the operator names in OTEL_EXPORTER_OTLP_TRACES_ENDPOINT.
	attrs := telemetry.AgentAttributes(cfg.Agent.Namespace, cfg.Agent.Name)
	flush, err := telemetry.Setup(ctx, "crewkube-runner", attrs...)
	if err != nil {
		log.Error("telemetry unavailable", "error", err)
		os.Exit(1)
	}
	go func() {
		if err := s.ListenAndServe(); err != http.ErrServerClosed {
			log.Error("server stopped", "error", err)
			os.Exit(1)
		}
	}()
	log.Info("nano started", "agent", cfg.Agent.Namespace+"/"+cfg.Agent.Name, "listen", *listen)
	<-ctx.Done()

	// 0002 §8: fail readiness, then let running executions finish; each ends at its deadline.
	n.Drain()
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	_ = s.Shutdown(shutdown)
	_ = flush(shutdown)
	log.Info("nano stopped")
}
