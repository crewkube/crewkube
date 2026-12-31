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

package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
	"github.com/crewkube/crewkube/internal/schema"
)

// maxActiveFlowRuns bounds the unfinished runs a namespace's callers start over HTTP (0001 §3).
const maxActiveFlowRuns = 100

// FlowServer serves the Flow HTTP endpoint on every engine replica (proposal 0005 §2.2): POST starts a
// run and answers 202 with its name, GET reads it. Callers present the token they use for agents, with
// the namespace's audience crewkube.com/<namespace>, and are checked against the Flow's allowedCallers.
type FlowServer struct {
	Addr     string
	Client   client.Client
	Reader   client.Reader // uncached, for the output Secrets
	Verifier gate.Verifier // checks signatures; the audience is checked per namespace
	// Engine calls agents as the Flow, for the step relays.
	Engine *FlowEngine
}

// relayClient passes redirects on: an artifact store's signed URL is for the caller, not the engine.
var relayClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// NeedLeaderElection is false: any replica can create and read runs.
func (s *FlowServer) NeedLeaderElection() bool { return false }

// Start serves until ctx ends.
func (s *FlowServer) Start(ctx context.Context) error {
	srv := &http.Server{Addr: s.Addr, Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Handler routes the endpoint.
func (s *FlowServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/namespaces/{namespace}/flows/{flow}", s.start)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/flows/{flow}/runs/{run}", s.get)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/flows/{flow}/runs/{run}/steps/{step}/events", s.stepEvents)
	mux.HandleFunc("GET /v1/namespaces/{namespace}/flows/{flow}/runs/{run}/steps/{step}/artifacts/{name}", s.stepArtifact)
	mux.HandleFunc("GET /health/ready", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	return mux
}

// authenticate answers the caller's subject for the namespace, or writes the refusal.
func (s *FlowServer) authenticate(w http.ResponseWriter, r *http.Request, namespace string) (string, bool) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || raw == "" {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated, "a bearer token is required")
		return "", false
	}
	token, err := s.Verifier.Verify(r.Context(), raw)
	if err != nil || !slices.Contains(token.Audience, "crewkube.com/"+namespace) {
		protocol.WriteProblem(w, http.StatusUnauthorized, protocol.Unauthenticated,
			"the token is not valid for namespace "+namespace)
		return "", false
	}
	return token.Subject, true
}

func (s *FlowServer) start(w http.ResponseWriter, r *http.Request) {
	ctx, ns, name := r.Context(), r.PathValue("namespace"), r.PathValue("flow")
	subject, ok := s.authenticate(w, r, ns)
	if !ok {
		return
	}
	var f crewkubev1beta1.Flow
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &f); err != nil {
		notFoundOr(w, err, "unknown flow")
		return
	}
	var agents []crewkubev1beta1.Agent
	if slices.ContainsFunc(f.Spec.AllowedCallers, func(c crewkubev1beta1.Caller) bool { return c.AgentSelector != nil }) {
		var list crewkubev1beta1.AgentList
		if err := s.Client.List(ctx, &list, client.InNamespace(ns)); err != nil {
			protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the agents could not be listed")
			return
		}
		agents = list.Items
	}
	subjects, asserting := callerSubjects(&crewkubev1beta1.Agent{Namespace: ns}, f.Spec.AllowedCallers, agents)
	if !slices.Contains(subjects, subject) {
		protocol.WriteProblem(w, http.StatusForbidden, protocol.Forbidden, "the caller is not in the flow's allowedCallers")
		return
	}
	var user *crewkubev1beta1.FlowRunUser
	if u := r.Header.Get("Crewkube-User"); u != "" {
		if !slices.Contains(asserting, subject) {
			protocol.WriteProblem(w, http.StatusForbidden, protocol.Forbidden, "the caller may not send a user context")
			return
		}
		user = &crewkubev1beta1.FlowRunUser{Username: u, Issuer: r.Header.Get("Crewkube-User-Issuer")}
	}
	if ready := findCondition(f.Status.Conditions, condReady); ready == nil || ready.Status != "True" {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Overloaded, "the flow is not ready")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		protocol.WriteProblem(w, http.StatusRequestEntityTooLarge, protocol.PayloadTooLarge, "the input exceeds 1 MiB")
		return
	}
	if len(body) == 0 {
		body = []byte("{}")
	}
	var input map[string]any
	if json.Unmarshal(body, &input) != nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "the input is not a JSON object")
		return
	}
	if f.Spec.InputSchema != nil {
		sch, err := schema.NewCompiler().Compile("input", json.RawMessage(f.Spec.InputSchema.Raw))
		if err != nil {
			protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the flow's inputSchema is invalid")
			return
		}
		if why := schema.Validate(sch, body); why != "" {
			protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, why)
			return
		}
	}

	run := &crewkubev1beta1.FlowRun{Namespace: ns, Annotations: map[string]string{annotationCaller: subject},
		Labels: map[string]string{labelFlow: name},
		Spec:   crewkubev1beta1.FlowRunSpec{Flow: name, Input: &apiextensionsv1.JSON{Raw: body}, User: user}}
	if key := r.Header.Get("Idempotency-Key"); key != "" {
		sum := sha256.Sum256([]byte(subject + "\n" + key))
		run.Name = name + "-" + hex.EncodeToString(sum[:])[:10]
		var existing crewkubev1beta1.FlowRun
		if err := s.Client.Get(ctx, client.ObjectKeyFromObject(run), &existing); err == nil {
			s.accepted(w, &existing, subject)
			return
		}
	} else {
		run.GenerateName = name + "-"
	}
	var runs crewkubev1beta1.FlowRunList
	if err := s.Client.List(ctx, &runs, client.InNamespace(ns)); err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the runs could not be listed")
		return
	}
	active := 0
	for _, fr := range runs.Items {
		if !fr.Status.Phase.Finished() {
			active++
		}
	}
	if active >= maxActiveFlowRuns {
		w.Header().Set("Retry-After", "30")
		protocol.WriteProblem(w, http.StatusTooManyRequests, protocol.RateLimited, "the namespace has too many active flow runs")
		return
	}
	if err := s.Client.Create(ctx, run); err != nil {
		if apierrors.IsAlreadyExists(err) { // the same key at the same time
			if s.Client.Get(ctx, client.ObjectKeyFromObject(run), run) == nil {
				s.accepted(w, run, subject)
				return
			}
		}
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the run could not be created")
		return
	}
	s.accepted(w, run, subject)
}

func (s *FlowServer) accepted(w http.ResponseWriter, run *crewkubev1beta1.FlowRun, subject string) {
	if run.Annotations[annotationCaller] != subject {
		protocol.WriteProblem(w, http.StatusConflict, protocol.InvalidInput, "the idempotency key names another caller's run")
		return
	}
	phase := run.Status.Phase
	if phase == "" {
		phase = crewkubev1beta1.FlowRunPending
	}
	w.Header().Set("Location", "/v1/namespaces/"+run.Namespace+"/flows/"+run.Spec.Flow+"/runs/"+run.Name)
	protocol.WriteJSON(w, http.StatusAccepted, map[string]any{"runId": run.Name, "status": phase})
}

// flowRunView is what GET answers: status, steps with the outputs of those that succeeded, and the
// run's output once it succeeded.
type flowRunView struct {
	RunID  string                       `json:"runId"`
	Status crewkubev1beta1.FlowRunPhase `json:"status"`
	Steps  []stepView                   `json:"steps,omitempty"`
	Output json.RawMessage              `json:"output,omitempty"`
	Error  string                       `json:"error,omitempty"`
}

type stepView struct {
	crewkubev1beta1.FlowStepStatus
	stepOutput
}

// ownRun reads the run of the request's path for the caller that started it; any other run is NotFound.
func (s *FlowServer) ownRun(w http.ResponseWriter, r *http.Request) (*crewkubev1beta1.FlowRun, bool) {
	ctx, ns := r.Context(), r.PathValue("namespace")
	subject, ok := s.authenticate(w, r, ns)
	if !ok {
		return nil, false
	}
	var run crewkubev1beta1.FlowRun
	err := s.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: r.PathValue("run")}, &run)
	if err == nil && (run.Spec.Flow != r.PathValue("flow") || run.Annotations[annotationCaller] != subject) {
		err = apierrors.NewNotFound(crewkubev1beta1.GroupVersion.WithResource("flowruns").GroupResource(), run.Name)
	}
	if err != nil {
		notFoundOr(w, err, "unknown run")
		return nil, false
	}
	return &run, true
}

// get answers a run with the outputs of its steps that succeeded, also while it goes on.
func (s *FlowServer) get(w http.ResponseWriter, r *http.Request) {
	run, ok := s.ownRun(w, r)
	if !ok {
		return
	}
	view := flowRunView{RunID: run.Name, Status: run.Status.Phase, Error: run.Status.Error}
	if view.Status == "" {
		view.Status = crewkubev1beta1.FlowRunPending
	}
	var data map[string][]byte
	if view.Status == crewkubev1beta1.FlowRunSucceeded || anyPhase(run.Status.Steps, crewkubev1beta1.StepSucceeded) {
		var sec corev1.Secret
		if err := s.Reader.Get(r.Context(), client.ObjectKey{Namespace: run.Namespace, Name: memoName(run)}, &sec); err == nil {
			data = sec.Data
		}
	}
	for _, ss := range run.Status.Steps {
		v := stepView{FlowStepStatus: ss}
		if raw, ok := data[stepKey+ss.Name]; ok {
			_ = json.Unmarshal(raw, &v.stepOutput)
		}
		view.Steps = append(view.Steps, v)
	}
	if view.Status == crewkubev1beta1.FlowRunSucceeded {
		view.Output = data[outputKey]
	}
	protocol.WriteJSON(w, http.StatusOK, view)
}

// stepEvents relays the timeline of a step's agent run (GET /v1/runs/{id}/events at the agent).
func (s *FlowServer) stepEvents(w http.ResponseWriter, r *http.Request) {
	s.relay(w, r, func(id string) string { return "/v1/runs/" + id + "/events" })
}

// stepArtifact relays an artifact a step's agent run wrote (GET /v1/runs/{id}/artifacts/{name}).
func (s *FlowServer) stepArtifact(w http.ResponseWriter, r *http.Request) {
	s.relay(w, r, func(id string) string { return "/v1/runs/" + id + "/artifacts/" + url.PathEscape(r.PathValue("name")) })
}

// relay reads from the agent that runs one of a step's runs, as the Flow, which started it: the step's
// last run, or the one the run query parameter names. The agent's answer is passed on as it streams.
func (s *FlowServer) relay(w http.ResponseWriter, r *http.Request, path func(id string) string) {
	run, ok := s.ownRun(w, r)
	if !ok {
		return
	}
	var runs []crewkubev1beta1.FlowStepRun
	for _, ss := range run.Status.Steps {
		if ss.Name == r.PathValue("step") {
			runs = ss.Runs
		}
	}
	if id := r.URL.Query().Get("run"); id != "" {
		runs = slices.DeleteFunc(slices.Clone(runs), func(sr crewkubev1beta1.FlowStepRun) bool { return sr.ID != id })
	}
	if len(runs) == 0 {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, "the step started no such agent run")
		return
	}
	sr := runs[len(runs)-1]
	target := crewkubev1beta1.StepTarget{Agent: sr.Agent, Interface: sr.Interface, Version: sr.Version}
	f := &crewkubev1beta1.Flow{}
	f.Name, f.Namespace = run.Spec.Flow, run.Namespace
	ep, audience, err := s.Engine.target(r.Context(), f, run, target)
	if err == nil {
		ep.Token, err = s.Engine.Tokens(r.Context(), run.Namespace, flowServiceAccount(run.Spec.Flow), audience)
	}
	if err != nil {
		protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "cannot call the agent as the Flow")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, ep.URL+path(sr.ID), nil)
	if err != nil {
		protocol.WriteProblem(w, http.StatusBadRequest, protocol.InvalidInput, "not a valid artifact name")
		return
	}
	ep.SetHeaders(req.Header)
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		req.Header.Set("Last-Event-ID", v)
	}
	resp, err := relayClient.Do(req)
	if err != nil {
		protocol.WriteProblem(w, http.StatusBadGateway, protocol.Internal, "the agent "+sr.Agent+" did not answer")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	for _, h := range []string{"Content-Type", "Content-Length", "Content-Disposition", "Cache-Control", "Location", "ETag"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	rc := http.NewResponseController(w)
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			_ = rc.Flush() // events reach the caller as the agent sends them
		}
		if err != nil {
			return
		}
	}
}

func notFoundOr(w http.ResponseWriter, err error, detail string) {
	if apierrors.IsNotFound(err) {
		protocol.WriteProblem(w, http.StatusNotFound, protocol.NotFound, detail)
		return
	}
	protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the API server is unavailable")
}
