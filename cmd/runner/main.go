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

// Command runner runs nano, CrewKube's built-in runner.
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

	"github.com/crewkube/crewkube/internal/runner"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8081", "loopback address of the runner protocol")
	modelsURL := flag.String("models-url", "http://127.0.0.1:8082/internal/models/default", "the gate's model passthrough")
	model := flag.String("model", "", "model name sent to the provider")
	instructions := flag.String("instructions", "You are a helpful assistant.", "system instructions")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	n := runner.New(runner.Config{ModelsURL: *modelsURL, Model: *model, Instructions: *instructions})
	s := &http.Server{Addr: *listen, Handler: n.Handler(), ReadHeaderTimeout: 10 * time.Second}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	go func() {
		if err := s.ListenAndServe(); err != http.ErrServerClosed {
			log.Error("server stopped", "error", err)
			os.Exit(1)
		}
	}()
	log.Info("nano started", "listen", *listen)
	<-ctx.Done()

	shutdown, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_ = s.Shutdown(shutdown)
}
