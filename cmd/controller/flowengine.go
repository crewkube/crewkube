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

package main

import (
	"net/http"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/crewkube/crewkube/internal/controller"
	"github.com/crewkube/crewkube/internal/gate"
)

const saDir = "/var/run/secrets/kubernetes.io/serviceaccount/"

// runFlowEngine runs the flow engine (0001 §3, Engines): one active replica runs FlowRuns, every replica
// serves the Flow HTTP endpoint.
func runFlowEngine(probeAddr, flowAddr, gateImage string, leaderElect bool) {
	log := ctrl.Log.WithName("flow-engine")
	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         leaderElect,
		LeaderElectionID:       "crewkube-flow-engine",
		// Hand over at once on a rolling update; safe, because the process exits when the manager stops.
		LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		log.Error(err, "Failed to start manager")
		os.Exit(1)
	}
	ctx := ctrl.SetupSignalHandler()
	// Caller tokens are checked against the cluster's issuer keys; each namespace's audience per request.
	verifier, err := gate.KubernetesVerifier(ctx, "https://kubernetes.default.svc", saDir+"ca.crt", saDir+"token", "")
	if err != nil {
		log.Error(err, "Failed to read the cluster's token issuer")
		os.Exit(1)
	}
	engine := &controller.FlowEngine{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(),
		HTTP: &http.Client{}, Tokens: controller.TokenSource(mgr.GetClient()),
		URL: controller.ServiceURL, StepImage: gateImage}
	if err := engine.SetupWithManager(mgr); err != nil {
		log.Error(err, "Failed to create controller", "controller", "flowengine")
		os.Exit(1)
	}
	if err := mgr.Add(&controller.FlowServer{Addr: flowAddr, Client: mgr.GetClient(), Reader: mgr.GetAPIReader(),
		Verifier: verifier, Engine: engine}); err != nil {
		log.Error(err, "Failed to add the Flow HTTP endpoint")
		os.Exit(1)
	}
	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		os.Exit(1)
	}
	if err := mgr.Start(ctx); err != nil {
		log.Error(err, "Failed to run manager")
		os.Exit(1)
	}
}
