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

// Command gate runs the CrewKube gate next to an agent's runner.
package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/crewkube/crewkube/internal/gate"
)

const saDir = "/var/run/secrets/kubernetes.io/serviceaccount/"

func main() {
	listen := flag.String("listen", ":8080", "public address (Service port)")
	internal := flag.String("internal", "127.0.0.1:8082", "loopback address for the runner's outbound calls")
	runnerURL := flag.String("runner", "http://127.0.0.1:8081", "the runner's base URL")
	audience := flag.String("audience", "", "required audience of caller tokens, crewkube.com/<namespace>")
	callers := flag.String("allowed-callers", "",
		"comma-separated subjects allowed to call, system:serviceaccount:<ns>:<name>")
	provider := flag.String("model-provider", "default", "name of the model provider in /internal/models/{provider}/")
	modelURL := flag.String("model-url", "", "base URL the provider's calls are forwarded to")
	apiURL := flag.String("api-server", "https://kubernetes.default.svc", "Kubernetes API server for issuer keys")
	timeout := flag.Duration("timeout", 60*time.Second, "deadline of one call")
	maxBody := flag.Int64("max-body", 1<<20, "largest request body in bytes")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	target, err := url.Parse(*modelURL)
	if *audience == "" || *modelURL == "" || err != nil {
		log.Error("--audience and a valid --model-url are required")
		os.Exit(2)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	verifier, err := gate.KubernetesVerifier(ctx, *apiURL, saDir+"ca.crt", saDir+"token", *audience)
	if err != nil {
		log.Error("caller token verification unavailable", "error", err)
		os.Exit(1)
	}
	g := gate.New(gate.Config{
		AllowedCallers: strings.Split(*callers, ","),
		RunnerURL:      *runnerURL,
		Models:         map[string]*url.URL{*provider: target},
		Timeout:        *timeout,
		MaxBody:        *maxBody,
	}, verifier)

	servers := []*http.Server{
		{Addr: *listen, Handler: g.Public(), ReadHeaderTimeout: 10 * time.Second},
		{Addr: *internal, Handler: g.Internal(), ReadHeaderTimeout: 10 * time.Second},
	}
	for _, s := range servers {
		go func() {
			if err := s.ListenAndServe(); err != http.ErrServerClosed {
				log.Error("server stopped", "addr", s.Addr, "error", err)
				os.Exit(1)
			}
		}()
	}
	log.Info("gate started", "listen", *listen, "internal", *internal)
	<-ctx.Done()

	// Let running calls finish, up to the call deadline.
	shutdown, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdown)
	}
}
