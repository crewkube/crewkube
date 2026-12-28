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
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/flow"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/oci"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/telemetry"
)

const saDir = "/var/run/secrets/kubernetes.io/serviceaccount/"

func main() {
	listen := flag.String("listen", ":8080", "public address (Service port)")
	internal := flag.String("internal", "127.0.0.1:8082", "loopback address for the runner's outbound calls")
	metricsAddr := flag.String("metrics", ":9090", "metrics address")
	runnerURL := flag.String("runner", "http://127.0.0.1:8081", "the runner's base URL")
	agentPath := flag.String("agent-config", protocol.AgentConfigPath, "agent configuration shared with the runner")
	gatePath := flag.String("gate-config", gate.FilePath, "gate-only configuration")
	policyPath := flag.String("policy-config", gate.PolicyFilePath, "policy settings, re-read while the gate runs")
	apiURL := flag.String("api-server", "https://kubernetes.default.svc", "Kubernetes API server for issuer keys")
	drainDelay := flag.Duration("drain-delay", 5*time.Second,
		"time between failing readiness and closing the port on shutdown")
	gatewayPath := flag.String("gateway-config", "",
		"run as the namespace's model gateway with this configuration (0001 §5)")
	egressPath := flag.String("egress-config", "",
		"run as the namespace's egress gateway with this configuration (0001 §7.1)")
	fetchSkills := flag.String("fetch-skills", "",
		"fetch these OCI skills (a JSON list) into -skills-dir and exit: the agent Pod's init container")
	skillsDir := flag.String("skills-dir", "/skills", "where -fetch-skills writes the skills")
	inlineDir := flag.String("inline-skills", "", "a mounted ConfigMap with inline skills to copy into -skills-dir")
	call := flag.String("call", "", "make one AgentTrigger call to this interface route and follow the run (0003 §5)")
	callInput := flag.String("call-input", "{}", "the call's input, with \"${expr}\" CEL values (0003 §5)")
	callTrigger := flag.String("call-trigger", "", "the AgentTrigger's name")
	callKey := flag.String("call-key", "", "the AgentTrigger's UID, part of the idempotency key")
	callToken := flag.String("call-token", "/var/run/secrets/crewkube/token", "the caller token, re-read for each request")
	evaluate := flag.String("evaluate", "",
		"run the AgentEvaluation in this file and serve its mocked tools on -listen (0004)")
	flowStep := flag.String("flow-step", "",
		"run the Flow step in env CREWKUBE_FLOW_STEP (base64 JSON) and write its outcome to this file (0005 §2.4)")
	acceptOnly := flag.Bool("accept-only", false,
		"a Job mode agent's gate without a runner: accept asynchronous runs, refuse synchronous calls (0001 §9)")
	runOne := flag.String("run", "", "run only this asynchronous run, then exit: the gate of a Job mode run (0001 §9)")
	erase := flag.String("erase", "",
		"erase or export one user's data in the namespace's stores (JSON configuration) and exit (0001 §14.3 D8)")
	flag.Parse()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	slog.SetDefault(log) // the gate and the gateway log failed model calls through it
	fail := func(msg string, err error) {
		log.Error(msg, "error", err)
		os.Exit(1)
	}
	if *erase != "" {
		runErase(log, fail, *erase)
	}
	if *call != "" {
		runCall(log, gate.CallOptions{URL: *call, Input: json.RawMessage(*callInput), Trigger: *callTrigger, Key: *callKey,
			Scheduled: gate.ScheduledTime(os.Getenv("JOB_NAME"), time.Now()), TokenFile: *callToken,
			HTTP: &http.Client{Timeout: time.Minute}, Poll: 5 * time.Second})
	}
	if *flowStep != "" {
		runFlowStep(log, fail, *flowStep)
	}
	if *evaluate != "" {
		runEvaluation(log, fail, *evaluate, *listen, *callToken)
	}
	if *fetchSkills != "" {
		var items []oci.FetchItem
		if err := json.Unmarshal([]byte(*fetchSkills), &items); err != nil {
			fail("invalid -fetch-skills", err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		if *inlineDir != "" {
			if err := oci.CopyTree(*inlineDir, *skillsDir); err != nil {
				fail("cannot copy the inline skills", err)
			}
		}
		if err := oci.FetchInto(ctx, &http.Client{Timeout: time.Minute}, items, *skillsDir); err != nil {
			fail("cannot fetch the skills", err)
		}
		log.Info("skills fetched", "skills", len(items))
		return
	}
	if *gatewayPath != "" {
		runGateway(log, fail, *gatewayPath, *listen, *metricsAddr, *apiURL, *drainDelay)
		return
	}
	if *egressPath != "" {
		runEgress(log, fail, *egressPath, *listen, *metricsAddr, *apiURL, *drainDelay)
		return
	}
	agent, err := protocol.ReadAgentConfig(*agentPath)
	if err != nil {
		fail("invalid agent configuration", err)
	}
	f, err := gate.ReadFile(*gatePath)
	if err != nil {
		fail("invalid gate configuration", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	var verifier gate.Verifier
	verifier, err = gate.KubernetesVerifier(ctx, *apiURL, saDir+"ca.crt", saDir+"token", f.Audience)
	if err != nil {
		// Keys that become reachable later are picked up within 10 minutes. Losing them while the gate
		// verifies locally affects only tokens signed with a key it has not fetched yet.
		log.Warn("issuer keys unavailable, verifying caller tokens with TokenReview", "error", err)
		review, err := gate.NewTokenReviewVerifier(*apiURL, saDir+"ca.crt", saDir+"token", f.Audience)
		if err != nil {
			fail("caller token verification unavailable", err)
		}
		verifier = gate.NewSwitchingVerifier(ctx, review, 10*time.Minute, func(ctx context.Context) (gate.Verifier, error) {
			return gate.KubernetesVerifier(ctx, *apiURL, saDir+"ca.crt", saDir+"token", f.Audience)
		})
	}
	attrs := telemetry.AgentAttributes(agent.Agent.Namespace, agent.Agent.Name)
	flush, err := telemetry.Setup(ctx, "crewkube-gate", attrs...)
	if err != nil {
		fail("telemetry unavailable", err)
	}
	cfg := f.Config(agent, *runnerURL)
	// The Pod's name comes from the downward API; without it (outside a Pod) nothing is reported.
	if pod := os.Getenv("POD_NAME"); pod != "" {
		reporter, err := gate.NewEventReporter(*apiURL, saDir+"ca.crt", saDir+"token",
			agent.Agent.Namespace, agent.Agent.Name, pod, cfg.Revision)
		if err != nil {
			fail("dependency reports unavailable", err)
		}
		cfg.Dependencies = gate.NewDependencies(reporter)
		go cfg.Dependencies.Run(ctx)
		if f.RunStore != nil {
			cfg.Runs, err = gate.NewPostgresRunStore(ctx, f.RunStore, agent.Agent.Namespace, pod)
		} else {
			cfg.Runs, err = gate.NewKubernetesRunStore(*apiURL, saDir+"ca.crt", saDir+"token", agent.Agent.Namespace)
		}
		if err != nil {
			fail("run store unavailable", err)
		}
		cfg.Pod = pod
	}
	cfg.AcceptOnly = *acceptOnly
	cfg.UserIssuers = gate.NewUserIssuers(saDir + "user-issuers.json") // written by the operator when issuers are trusted
	cfg.PolicyPath = *policyPath
	if err := openStores(ctx, f, agent, &cfg); err != nil {
		fail("store unavailable", err)
	}
	g, err := gate.New(cfg, verifier)
	if err != nil {
		fail("invalid configuration", err)
	}
	go g.Discover(ctx)
	if *runOne != "" {
		go func() {
			g.RunOne(ctx, *runOne)
			stop() // the run ended: shut down like on SIGTERM, so the Job completes
		}()
	} else {
		go g.Work(ctx)
	}
	go g.WatchPolicy(ctx)

	public := &http.Server{Addr: *listen, Handler: g.Public(), ReadHeaderTimeout: 10 * time.Second}
	internalSrv := &http.Server{Addr: *internal, Handler: g.Internal(), ReadHeaderTimeout: 10 * time.Second}
	metricsSrv := &http.Server{Addr: *metricsAddr, Handler: g.Metrics(), ReadHeaderTimeout: 10 * time.Second}
	for _, s := range []*http.Server{public, internalSrv, metricsSrv} {
		go func() {
			if err := s.ListenAndServe(); err != http.ErrServerClosed {
				fail("server stopped: "+s.Addr, err)
			}
		}()
	}
	log.Info("gate started", "agent", agent.Agent.Namespace+"/"+agent.Agent.Name, "interfaces", len(agent.Interfaces))
	<-ctx.Done()

	// 0002 §8: fail readiness, let the endpoint removal spread, finish running calls up to their
	// deadline, and close the internal port last so the runner can complete its model calls.
	g.Drain()
	time.Sleep(*drainDelay)
	shutdown, cancel := context.WithTimeout(context.Background(), cfg.Timeout+5*time.Second)
	defer cancel()
	_ = public.Shutdown(shutdown)
	g.WaitAsync(shutdown)
	// Async runs that did not finish in time end Interrupted (0001 §6.7).
	g.Interrupt(context.Background())
	_ = internalSrv.Shutdown(shutdown)
	_ = metricsSrv.Shutdown(shutdown)
	_ = flush(shutdown)
	log.Info("gate stopped")
}

// runCall makes the call, writes its result as the termination message, and exits 1 unless the run succeeded,
// so the Job fails with it.
func runCall(log *slog.Logger, o gate.CallOptions) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	res, err := gate.Call(ctx, o)
	if b, merr := json.Marshal(res); merr == nil {
		_ = os.WriteFile("/dev/termination-log", b, 0o600)
	}
	if err != nil {
		log.Error("call failed", "trigger", o.Trigger, "run", res.RunID, "error", err)
		os.Exit(1)
	}
	log.Info("call finished", "trigger", o.Trigger, "scheduledTime", o.Scheduled, "run", res.RunID, "status", res.Status)
	if res.Status != crewkubev1alpha1.RunSucceeded {
		os.Exit(1)
	}
	os.Exit(0)
}

// exportAddr is where the -erase mode serves an export: loopback only, reached by kubectl port-forward.
const exportAddr = "127.0.0.1:8080"

// runErase erases or exports the user's data and writes the counts, never contents, as the termination
// message. An export is served once on exportAddr; the mode ends when it was fetched or after 5 minutes.
func runErase(log *slog.Logger, fail func(string, error), raw string) {
	f, err := gate.ParseEraseFile([]byte(raw))
	if err != nil {
		fail("invalid -erase", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	counts, export, err := gate.Erase(ctx, f)
	if err != nil {
		_ = os.WriteFile("/dev/termination-log", []byte(err.Error()), 0o600)
		fail("cannot erase or export", err)
	}
	if export != nil {
		body, err := json.Marshal(export)
		if err != nil {
			fail("cannot write the export", err)
		}
		fetched := make(chan struct{})
		var once sync.Once
		srv := &http.Server{Addr: exportAddr, ReadHeaderTimeout: 10 * time.Second,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/export" {
					http.NotFound(w, r)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				if _, err := w.Write(body); err == nil {
					once.Do(func() { close(fetched) })
				}
			})}
		go func() {
			if err := srv.ListenAndServe(); err != http.ErrServerClosed {
				fail("export server stopped", err)
			}
		}()
		select {
		case <-fetched:
		case <-time.After(5 * time.Minute):
			_ = os.WriteFile("/dev/termination-log", []byte("the export was not fetched in 5 minutes"), 0o600)
			fail("export not fetched", errors.New("timeout"))
		case <-ctx.Done():
			fail("export not fetched", ctx.Err())
		}
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown)
	}
	if b, err := json.Marshal(counts); err == nil {
		_ = os.WriteFile("/dev/termination-log", b, 0o600)
	}
	log.Info("user data done", "export", f.Export, "sessions", counts.Sessions, "runs", counts.Runs,
		"runsInProgress", counts.RunsInProgress, "memoryRecords", counts.MemoryRecords)
	os.Exit(0)
}

// runFlowStep runs one step of a Flow run on Argo Workflows; its configuration is base64 JSON. The
// earlier steps' outcomes come in env CREWKUBE_STEP_<name>; the outcome goes to out, Argo's output
// parameter. It exits 1 when the step failed, so Argo stops the steps after it.
func runFlowStep(log *slog.Logger, fail func(string, error), out string) {
	var cfg flow.StepConfig
	raw, err := base64.StdEncoding.DecodeString(os.Getenv("CREWKUBE_FLOW_STEP"))
	if err == nil {
		err = json.Unmarshal(raw, &cfg)
	}
	if err != nil {
		fail("invalid CREWKUBE_FLOW_STEP", err)
	}
	outcomes := map[string]flow.Outcome{}
	for _, n := range cfg.Needs {
		var o flow.Outcome
		if err := json.Unmarshal([]byte(os.Getenv("CREWKUBE_STEP_"+n)), &o); err != nil {
			fail("invalid outcome of step "+n, err)
		}
		outcomes[n] = o
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	o, err := flow.RunStep(ctx, &http.Client{Timeout: time.Minute}, &cfg, flow.Vars(cfg.Input, outcomes), time.Second)
	if err != nil {
		fail("step "+cfg.Step.Name+" stopped", err)
	}
	b, err := json.Marshal(o)
	if err != nil {
		fail("cannot write the outcome", err)
	}
	if len(b) > 256<<10 { // the run's output limit (0001 §3); the Workflow carries every outcome
		o = flow.Outcome{Phase: crewkubev1alpha1.StepFailed, Reason: "OutputTooLarge",
			Message: "the step's outputs exceed 256 KiB"}
		b, _ = json.Marshal(o)
	}
	if err := os.WriteFile(out, b, 0o600); err != nil {
		fail("cannot write the outcome", err)
	}
	log.Info("step finished", "step", cfg.Step.Name, "phase", o.Phase, "reason", o.Reason, "message", o.Message)
	if o.Phase == crewkubev1alpha1.StepFailed {
		_ = os.WriteFile("/dev/termination-log", []byte(o.Reason+": "+o.Message), 0o600)
		os.Exit(1)
	}
	os.Exit(0)
}

// runEvaluation serves the mocks, runs the cases, and writes the counts as the termination message; it exits 1
// when the run could not be made (phase Error), 0 otherwise, whether the cases passed or not.
func runEvaluation(log *slog.Logger, fail func(string, error), path, listen, tokenFile string) {
	f, err := gate.ReadEvaluationFile(path)
	if err != nil {
		fail("invalid evaluation file", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	mocks := gate.NewMocks(f.Mocks)
	srv := &http.Server{Addr: listen, Handler: mocks, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.ListenAndServe(); err != http.ErrServerClosed {
			fail("mock server stopped", err)
		}
	}()
	e := &gate.Evaluator{File: f, Mocks: mocks, TokenFile: tokenFile, HTTP: &http.Client{Timeout: 10 * time.Minute},
		Log: log, Ready: 5 * time.Minute}
	res := e.Run(ctx)
	if b, err := json.Marshal(res); err == nil {
		_ = os.WriteFile("/dev/termination-log", b, 0o600)
	}
	if res.Error != "" {
		log.Error("evaluation failed to run", "error", res.Error)
		os.Exit(1)
	}
	log.Info("evaluation finished", "cases", res.Total, "passed", res.Passed)
	os.Exit(0)
}

// runGateway serves the model gateway until SIGTERM, then drains like the gate.
func runGateway(log *slog.Logger, fail func(string, error), path, listen, metricsAddr, apiURL string,
	drainDelay time.Duration) {
	f, err := gate.ReadGatewayFile(path)
	if err != nil {
		fail("invalid gateway configuration", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	verifier, err := gate.KubernetesVerifier(ctx, apiURL, saDir+"ca.crt", saDir+"token", gate.GatewayAudience(f.Namespace))
	if err != nil {
		fail("gate token verification unavailable", err)
	}
	admitter, err := gate.NewKubernetesAdmitter(apiURL, saDir+"ca.crt", saDir+"token")
	if err != nil {
		fail("agent lookup unavailable", err)
	}
	log.Info("model gateway started", "namespace", f.Namespace, "providers", len(f.Providers))
	serveGateway(ctx, fail, gate.NewGateway(f, verifier, admitter), listen, metricsAddr, drainDelay)
	log.Info("model gateway stopped")
}

// runEgress serves the egress gateway until SIGTERM, then drains like the gate.
func runEgress(log *slog.Logger, fail func(string, error), path, listen, metricsAddr, apiURL string,
	drainDelay time.Duration) {
	f, err := gate.ReadEgressFile(path)
	if err != nil {
		fail("invalid egress gateway configuration", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	verifier, err := gate.KubernetesVerifier(ctx, apiURL, saDir+"ca.crt", saDir+"token", gate.EgressAudience(f.Namespace))
	if err != nil {
		fail("gate token verification unavailable", err)
	}
	admitter, err := gate.NewKubernetesAdmitter(apiURL, saDir+"ca.crt", saDir+"token")
	if err != nil {
		fail("agent lookup unavailable", err)
	}
	g, err := gate.NewEgressGateway(f, verifier, admitter)
	if err != nil {
		fail("invalid egress gateway configuration", err)
	}
	log.Info("egress gateway started", "namespace", f.Namespace, "toolProviders", len(f.ToolProviders))
	serveGateway(ctx, fail, g, listen, metricsAddr, drainDelay)
	log.Info("egress gateway stopped")
}

// serveGateway serves a gateway's port and metrics until ctx ends, then drains.
func serveGateway(ctx context.Context, fail func(string, error), g interface {
	Handler() http.Handler
	Metrics() http.Handler
	Drain()
}, listen, metricsAddr string, drainDelay time.Duration) {
	public := &http.Server{Addr: listen, Handler: g.Handler(), ReadHeaderTimeout: 10 * time.Second}
	metricsSrv := &http.Server{Addr: metricsAddr, Handler: g.Metrics(), ReadHeaderTimeout: 10 * time.Second}
	for _, s := range []*http.Server{public, metricsSrv} {
		go func() {
			if err := s.ListenAndServe(); err != http.ErrServerClosed {
				fail("server stopped: "+s.Addr, err)
			}
		}()
	}
	<-ctx.Done()
	g.Drain()
	time.Sleep(drainDelay)
	// Model answers and tool calls can stream for minutes; the Pod's grace period bounds the wait.
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	_ = public.Shutdown(shutdown)
	_ = metricsSrv.Shutdown(shutdown)
}

// openStores connects to the stores the gate file names for sessions, memory, and artifacts.
func openStores(ctx context.Context, f *gate.File, agent *protocol.AgentConfig, cfg *gate.Config) error {
	var err error
	if f.SessionStore != nil {
		cfg.Sessions, err = gate.NewSessionStore(ctx, f.SessionStore, agent.Agent.Namespace, agent.Agent.Name)
		if err != nil {
			return fmt.Errorf("session store: %w", err)
		}
	}
	if f.MemoryStore != nil {
		vectors := slices.ContainsFunc(f.Memories, func(m gate.Memory) bool { return m.Embedding != nil }) ||
			slices.ContainsFunc(f.Knowledge, func(k gate.Knowledge) bool { return k.Embedding != nil })
		if cfg.MemoryStore, err = gate.NewMemoryStore(ctx, f.MemoryStore, agent.Agent.Namespace, vectors); err != nil {
			return fmt.Errorf("memory store: %w", err)
		}
	}
	if f.ArtifactStore != nil {
		if cfg.Artifacts, err = gate.NewArtifactStore(f.ArtifactStore); err != nil {
			return fmt.Errorf("artifact store: %w", err)
		}
	}
	return nil
}
