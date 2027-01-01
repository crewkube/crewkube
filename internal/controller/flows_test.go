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
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/flow"
)

// flowTargets plays the agents' gates and one service for the flow engine: every host is a path prefix.
// An agent answers ask with {"text": "<agent>: <prompt>"}; the service /v1/incidents with {"published": true}.
type flowTargets struct {
	srv    *httptest.Server
	mu     sync.Mutex
	posts  map[string]int    // idempotency key -> POSTs
	users  map[string]string // host -> Crewkube-User of its last call
	bodies map[string]string // host -> last body
	runs   map[string]string // run ID -> output
}

func newFlowTargets() *flowTargets {
	t := &flowTargets{posts: map[string]int{}, users: map[string]string{}, bodies: map[string]string{}, runs: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{host}/v1/interfaces/{name}/{version}", func(w http.ResponseWriter, r *http.Request) {
		host := r.PathValue("host")
		body, _ := io.ReadAll(r.Body)
		var in struct {
			Prompt string `json:"prompt"`
		}
		_ = json.Unmarshal(body, &in)
		t.mu.Lock()
		defer t.mu.Unlock()
		key := r.Header.Get("Idempotency-Key")
		t.posts[key]++
		t.users[host], t.bodies[host] = r.Header.Get("Crewkube-User"), string(body)
		id := fmt.Sprintf("%x", len(key)) + strings.ReplaceAll(key, "/", "-")
		out, _ := json.Marshal(map[string]string{"text": host + ": " + in.Prompt})
		t.runs[id] = string(out)
		w.WriteHeader(http.StatusAccepted)
		_, _ = fmt.Fprintf(w, `{"runId":%q,"status":"Accepted"}`, id)
	})
	mux.HandleFunc("GET /{host}/v1/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		t.mu.Lock()
		out, ok := t.runs[r.PathValue("id")]
		t.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `{"runId":%q,"status":"Succeeded","output":%s,"revision":"%s-7"}`,
			r.PathValue("id"), out, r.PathValue("host"))
	})
	mux.HandleFunc("POST /{host}/v1/incidents", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		t.mu.Lock()
		t.bodies[r.PathValue("host")] = string(body)
		t.posts[r.Header.Get("Idempotency-Key")]++
		t.mu.Unlock()
		_, _ = w.Write([]byte(`{"published":true}`))
	})
	// The relays: a run's timeline answers who asked; an artifact is content, or a signed URL elsewhere.
	mux.HandleFunc("GET /{host}/v1/runs/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "event: timeline\nid: 1\ndata: {\"run\":%q,\"token\":%q,\"user\":%q,\"after\":%q}\n\n",
			r.PathValue("id"), r.Header.Get("Authorization"), r.Header.Get("Crewkube-User"), r.Header.Get("Last-Event-ID"))
	})
	mux.HandleFunc("GET /{host}/v1/runs/{id}/artifacts/{name}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("name") == "big.tar" {
			http.Redirect(w, r, "https://store.example/big.tar?signed", http.StatusFound)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "%s of %s", r.PathValue("name"), r.PathValue("id"))
	})
	t.srv = httptest.NewServer(mux)
	return t
}

func (t *flowTargets) url(_, name string, _ int32) string { return t.srv.URL + "/" + name }

func (t *flowTargets) maxPosts() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	most := 0
	for _, n := range t.posts {
		most = max(most, n)
	}
	return most
}

func (t *flowTargets) seen(host string) (user, body string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.users[host], t.bodies[host]
}

func fakeTokens(_ context.Context, ns, sa, audience string) (string, error) {
	return ns + "/" + sa + "/" + audience, nil
}

// fakeVerifier accepts tokens written <subject>|<audience>.
type fakeVerifier struct{}

func (fakeVerifier) Verify(_ context.Context, raw string) (*oidc.IDToken, error) {
	sub, aud, ok := strings.Cut(raw, "|")
	if !ok {
		return nil, errors.New("bad token")
	}
	return &oidc.IDToken{Subject: sub, Audience: []string{aud}}, nil
}

func TestExcludedOptions(t *testing.T) {
	for when, want := range map[string]string{
		"steps.classify.output.decision != 'operator'":                   "operator",
		`steps.classify.output.decision != "operator"`:                   "operator",
		"!(steps.classify.output.decision in ['operator', \"billing\"])": "billing operator",
		"! ( steps.classify.output.decision in [] )":                     "",
		"steps.other.output.decision != 'operator'":                      "", // another decision
		"steps.classify.output.decision == 'sre'":                        "", // not one of the two forms
		"steps.classify.output.decision != 'operator' && true":           "",
		"!(steps.classify.output.decision in ['a', flow.input.x])":       "", // not a list of strings
	} {
		got := slices.Sorted(maps.Keys(excludedOptions(when, "classify")))
		if strings.Join(got, " ") != want {
			t.Errorf("%s: got %v, want %q", when, got, want)
		}
	}
}

var _ = Describe("Flows", func() {
	readyOf := func(ns string) func() string {
		return func() string {
			var f crewkubev1beta1.Flow
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "incident"}, &f); err != nil {
				return err.Error()
			}
			c := meta.FindStatusCondition(f.Status.Conditions, condReady)
			if c == nil || c.ObservedGeneration != f.Generation {
				return ""
			}
			return string(c.Status) + "/" + c.Reason
		}
	}
	flowAgent := func(ns, name string, callers ...crewkubev1beta1.Caller) *crewkubev1beta1.Agent {
		a := agent(ns)
		a.Name, a.Spec.Callers = name, callers
		return a
	}
	fromFlow := crewkubev1beta1.Caller{Flow: "incident"}
	in := func(s string) *apiextensionsv1.JSON { return &apiextensionsv1.JSON{Raw: []byte(s)} }
	incident := func(ns string) *crewkubev1beta1.Flow {
		return &crewkubev1beta1.Flow{Namespace: ns, Name: "incident", Spec: crewkubev1beta1.FlowSpec{
			AllowedCallers: []crewkubev1beta1.Caller{{ServiceAccount: "incident-api", AssertsUser: true}, {ServiceAccount: "reader"}},
			Steps: []crewkubev1beta1.FlowStep{
				{Name: "logs", Call: &crewkubev1beta1.StepTarget{Agent: "logs"}, Input: in(`{"prompt":"${flow.input.id}"}`)},
				{Name: "metrics", Call: &crewkubev1beta1.StepTarget{Agent: "metrics"}, Input: in(`{"prompt":"${flow.input.id}"}`)},
				{Name: "classify", DependsOn: []string{"logs", "metrics"}, Call: &crewkubev1beta1.StepTarget{Agent: "classify"},
					Input: in(`{"prompt":"${steps.logs.output.text + ' / ' + steps.metrics.output.text}"}`)},
				{Name: "approve", DependsOn: []string{"classify"}, Approval: &crewkubev1beta1.StepApproval{
					Approvers: []crewkubev1beta1.Approver{{User: "alice"}}}},
				{Name: "publish", DependsOn: []string{"approve"}, Call: &crewkubev1beta1.StepTarget{Service: "status-page",
					Port: new(intstr.FromString("http")), Path: "/v1/incidents"}, Input: in(`{"report":"${steps.classify.output}"}`)},
			}}}
	}
	runOf := func(ns, name string) func() *crewkubev1beta1.FlowRun {
		return func() *crewkubev1beta1.FlowRun {
			var r crewkubev1beta1.FlowRun
			if k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &r) != nil {
				return nil
			}
			return &r
		}
	}
	phaseOf := func(ns, name string) func() crewkubev1beta1.FlowRunPhase {
		return func() crewkubev1beta1.FlowRunPhase {
			if r := runOf(ns, name)(); r != nil {
				return r.Status.Phase
			}
			return ""
		}
	}

	It("checks targets, lets the engine call as the Flow, and runs steps in parallel, after approval, and once", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, incident(ns))).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("False/TargetNotFound"))

		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, flowAgent(ns, "logs", crewkubev1beta1.Caller{ServiceAccount: "frontend"}))).To(Succeed())
		Expect(k8sClient.Create(ctx, flowAgent(ns, "metrics", fromFlow))).To(Succeed())
		Expect(k8sClient.Create(ctx, flowAgent(ns, "classify", crewkubev1beta1.Caller{Flow: "incident", AssertsUser: true}))).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.Service{Namespace: ns, Name: "status-page", Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Name: "http", Port: 8080}}}})).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("False/CallerNotAllowed"))
		logs := &crewkubev1beta1.Agent{Namespace: ns, Name: "logs"}
		updateAgent(logs, func(a *crewkubev1beta1.Agent) { a.Spec.Callers = []crewkubev1beta1.Caller{fromFlow} })
		Eventually(readyOf(ns)).Should(Equal("True/Ready"))

		var f crewkubev1beta1.Flow
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "incident"}, &f)).To(Succeed())
		Expect(f.Status.URL).To(Equal("http://crewkube-flows.crewkube-system.svc/v1/namespaces/" + ns + "/flows/incident"))
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "flow-incident"}, &corev1.ServiceAccount{})).To(Succeed())
		var role rbacv1.Role
		Eventually(func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: flowEngineName}, &role)
		}).Should(Succeed())
		Expect(role.Rules[0].ResourceNames).To(Equal([]string{"flow-incident"}), "tokens only for the Flow ServiceAccounts")
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: flowOutputsRole}, &rbacv1.RoleBinding{})).To(Succeed())

		run := &crewkubev1beta1.FlowRun{Namespace: ns, Name: "incident-1", Spec: crewkubev1beta1.FlowRunSpec{
			Flow: "incident", Input: in(`{"id":"INC-7"}`), User: &crewkubev1beta1.FlowRunUser{Username: "bob", Issuer: "kubernetes"}}}
		Expect(k8sClient.Create(ctx, run)).To(Succeed())
		Eventually(phaseOf(ns, "incident-1")).Should(Equal(crewkubev1beta1.FlowRunAwaitingApproval))
		got := runOf(ns, "incident-1")()
		Expect(got.Status.Calls).To(Equal(int32(3)))
		Expect(got.Status.Steps[2].Phase).To(Equal(crewkubev1beta1.StepSucceeded))
		Expect(got.Status.Steps[2].Revisions).To(Equal([]string{"classify-7"}), "each step records the revision that served it")
		Expect(got.Status.Steps[2].Runs).To(HaveLen(1), "and the agent runs it started")
		sr := got.Status.Steps[2].Runs[0]
		Expect([]string{sr.Agent, sr.Interface, sr.Version}).To(Equal([]string{"classify", "ask", "v1"}))
		Expect(sr.ID).NotTo(BeEmpty())
		Expect(got.Status.Steps[3].Runs).To(BeEmpty())
		Expect(got.Status.Steps[3].Phase).To(Equal(crewkubev1beta1.StepAwaitingApproval))
		Expect(got.Status.Steps[4].Phase).To(Equal(crewkubev1beta1.StepPending))
		user, body := flowTargetsServer.seen("classify")
		Expect(body).To(ContainSubstring(`logs: INC-7 / metrics: INC-7`), "classify gets both outputs")
		Expect(user).To(Equal("bob"), "the run's user goes to a target that trusts the Flow with users")
		user, _ = flowTargetsServer.seen("logs")
		Expect(user).To(BeEmpty(), "and nowhere else")

		By("keeping the run on the Flow it started with when the Flow changes")
		started := got.Status.FlowGeneration
		Expect(started).NotTo(BeZero())
		Eventually(func() error {
			var f crewkubev1beta1.Flow
			if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "incident"}, &f); err != nil {
				return err
			}
			f.Spec.Steps[4].Input = in(`{"report":"changed"}`)
			return k8sClient.Update(ctx, &f)
		}).Should(Succeed())

		Eventually(func() error {
			r := runOf(ns, "incident-1")()
			r.Spec.Approvals = []crewkubev1beta1.FlowApproval{{Step: "approve", Decision: crewkubev1beta1.Approve, User: "alice"}}
			return k8sClient.Update(ctx, r)
		}).Should(Succeed())
		Eventually(phaseOf(ns, "incident-1")).Should(Equal(crewkubev1beta1.FlowRunSucceeded))
		got = runOf(ns, "incident-1")()
		Expect(got.Status.Steps[3].ApprovedBy).To(Equal("alice"))
		_, body = flowTargetsServer.seen("status-page")
		Expect(body).To(Equal(`{"report":{"text":"classify: logs: INC-7 / metrics: INC-7"}}`))
		Expect(got.Status.FlowGeneration).To(Equal(started))
		Expect(flowTargetsServer.maxPosts()).To(Equal(1), "no call is made twice")
		var outputs corev1.Secret
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: got.Status.Outputs}, &outputs)).To(Succeed())
		Expect(string(outputs.Data[outputKey])).To(Equal(`{"published":true}`), "the run's output is the last step's")
		Expect(outputs.OwnerReferences[0].Name).To(Equal("incident-1"))

		By("serving the Flow over HTTP to its allowed callers")
		engine := &FlowEngine{Client: k8sClient, APIReader: k8sClient, Tokens: fakeTokens, URL: flowTargetsServer.url}
		srv := httptest.NewServer((&FlowServer{Client: k8sClient, Reader: k8sClient, Verifier: fakeVerifier{},
			Engine: engine}).Handler())
		defer srv.Close()
		call := func(method, path, token, user, key string) (int, map[string]any) {
			req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(`{"id":"INC-8"}`))
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			if user != "" {
				req.Header.Set("Crewkube-User", user)
			}
			if key != "" {
				req.Header.Set("Idempotency-Key", key)
			}
			resp, err := http.DefaultClient.Do(req)
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = resp.Body.Close() }()
			var out map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&out)
			return resp.StatusCode, out
		}
		code := func(method, path, token, user string) int {
			status, _ := call(method, path, token, user, "")
			return status
		}
		start := "/v1/namespaces/" + ns + "/flows/incident"
		api := "system:serviceaccount:" + ns + ":incident-api|crewkube.com/" + ns
		Expect(code("POST", start, "", "")).To(Equal(http.StatusUnauthorized))
		Expect(code("POST", start, "system:serviceaccount:"+ns+":incident-api|crewkube.com/other", "")).
			To(Equal(http.StatusUnauthorized), "the token's audience is the Flow's namespace")
		Expect(code("POST", start, "system:serviceaccount:"+ns+":stranger|crewkube.com/"+ns, "")).To(Equal(http.StatusForbidden))
		Expect(code("POST", start, "system:serviceaccount:"+ns+":reader|crewkube.com/"+ns, "carol")).
			To(Equal(http.StatusForbidden), "a user context only from a caller with assertsUser")
		status, first := call("POST", start, api, "carol", "order-1")
		Expect(status).To(Equal(http.StatusAccepted))
		status, again := call("POST", start, api, "carol", "order-1")
		Expect(status).To(Equal(http.StatusAccepted))
		Expect(again["runId"]).To(Equal(first["runId"]), "the same key returns the same run")
		id := first["runId"].(string)
		Expect(runOf(ns, id)().Spec.User.Username).To(Equal("carol"))
		Eventually(phaseOf(ns, id)).Should(Equal(crewkubev1beta1.FlowRunAwaitingApproval))
		status, view := call("GET", start+"/runs/"+id, api, "", "")
		Expect(status).To(Equal(http.StatusOK))
		Expect(view["status"]).To(Equal("AwaitingApproval"))
		steps := view["steps"].([]any)
		Expect(steps[2]).To(HaveKeyWithValue("output", map[string]any{"text": "classify: logs: INC-8 / metrics: INC-8"}),
			"a step's output is there while the run waits")
		Expect(steps[3]).NotTo(HaveKey("output"))

		By("relaying a step's agent run as the Flow")
		relay := func(path, lastEvent string) (*http.Response, string) {
			req, _ := http.NewRequest("GET", srv.URL+start+"/runs/"+id+path, nil)
			req.Header.Set("Authorization", "Bearer "+api)
			if lastEvent != "" {
				req.Header.Set("Last-Event-ID", lastEvent)
			}
			client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			resp, err := client.Do(req)
			Expect(err).NotTo(HaveOccurred())
			defer func() { _ = resp.Body.Close() }()
			b, _ := io.ReadAll(resp.Body)
			return resp, string(b)
		}
		classify := runOf(ns, id)().Status.Steps[2].Runs[0].ID
		resp, events := relay("/steps/classify/events", "3")
		Expect(resp.StatusCode).To(Equal(http.StatusOK))
		Expect(resp.Header.Get("Content-Type")).To(Equal("text/event-stream"))
		Expect(events).To(ContainSubstring(fmt.Sprintf(`"run":%q`, classify)))
		Expect(events).To(ContainSubstring(`"token":"Bearer `+ns+`/flow-incident/crewkube.com/`+ns+`"`),
			"the engine reads as the Flow, which started the run")
		Expect(events).To(ContainSubstring(`"user":"carol"`), "with the run's user, where the agent trusts the Flow with it")
		Expect(events).To(ContainSubstring(`"after":"3"`))
		_, events = relay("/steps/logs/events", "")
		Expect(events).To(ContainSubstring(`"user":""`))
		resp, body = relay("/steps/classify/artifacts/report.md?run="+classify, "")
		Expect(resp.StatusCode).To(Equal(http.StatusOK))
		Expect(body).To(Equal("report.md of " + classify))
		resp, _ = relay("/steps/classify/artifacts/big.tar", "")
		Expect(resp.StatusCode).To(Equal(http.StatusFound))
		Expect(resp.Header.Get("Location")).To(Equal("https://store.example/big.tar?signed"), "the caller follows a signed URL itself")
		resp, _ = relay("/steps/classify/events?run=other", "")
		Expect(resp.StatusCode).To(Equal(http.StatusNotFound), "only runs the step started")
		resp, _ = relay("/steps/approve/events", "")
		Expect(resp.StatusCode).To(Equal(http.StatusNotFound))
		Expect(code("GET", start+"/runs/"+id+"/steps/classify/events", "system:serviceaccount:"+ns+":reader|crewkube.com/"+ns, "")).
			To(Equal(http.StatusNotFound), "and only to the caller that started the run")
		Expect(code("GET", start+"/runs/"+id, "system:serviceaccount:"+ns+":reader|crewkube.com/"+ns, "")).
			To(Equal(http.StatusNotFound), "only the caller that started a run reads it")

		By("removing the engine's token Role with the last Flow")
		Expect(k8sClient.Delete(ctx, &crewkubev1beta1.Flow{Namespace: ns, Name: "incident"})).To(Succeed())
		Eventually(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: flowEngineName}, &rbacv1.Role{}))
		}).Should(BeTrue(), "a Role without resourceNames would allow every ServiceAccount")
	})

	It("needs no route case for an option the step's when excludes", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		classify := agent(ns)
		classify.Name, classify.Spec.Callers = "classify", nil
		classify.Spec.Interfaces = []crewkubev1beta1.Interface{{Name: "ask", Version: "v1", AllowedCallers: []crewkubev1beta1.Caller{fromFlow},
			InputSchema: apiextensionsv1.JSON{Raw: []byte(`{"type":"object","properties":{"prompt":{"type":"string"}}}`)},
			Decision:    &crewkubev1beta1.Decision{Options: map[string]string{"operator": "A person decides.", "sre": "A node.", "database": "A database."}}}}
		Expect(k8sClient.Create(ctx, classify)).To(Succeed())
		for _, name := range []string{"sre", "database"} {
			Expect(k8sClient.Create(ctx, flowAgent(ns, name, fromFlow))).To(Succeed())
		}
		f := &crewkubev1beta1.Flow{Namespace: ns, Name: "incident", Spec: crewkubev1beta1.FlowSpec{
			AllowedCallers: []crewkubev1beta1.Caller{{ServiceAccount: "incident-api"}},
			Steps: []crewkubev1beta1.FlowStep{
				{Name: "classify", Call: &crewkubev1beta1.StepTarget{Agent: "classify"}, Input: in(`{"prompt":"${flow.input.title}"}`)},
				{Name: "propose", DependsOn: []string{"classify"}, When: "steps.classify.output.decision != 'operator'",
					Route: &crewkubev1beta1.StepRoute{On: "steps.classify.output.decision", Cases: map[string]crewkubev1beta1.StepTarget{
						"sre": {Agent: "sre"}, "database": {Agent: "database"}}},
					Input: in(`{"prompt":"${flow.input.title}"}`)},
			}}}
		Expect(k8sClient.Create(ctx, f)).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("True/Ready"))

		// An option neither covered nor excluded is still refused.
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "incident"}, f)).To(Succeed())
		f.Spec.Steps[1].When = "steps.classify.output.decision != 'sre'"
		Expect(k8sClient.Update(ctx, f)).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("False/InvalidStep"))
	})

	It("fails a run at a rejection and at a step that cannot run", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		for _, name := range []string{"logs", "metrics", "classify"} {
			Expect(k8sClient.Create(ctx, flowAgent(ns, name, fromFlow))).To(Succeed())
		}
		Expect(k8sClient.Create(ctx, &corev1.Service{Namespace: ns, Name: "status-page", Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Name: "http", Port: 8080}}}})).To(Succeed())
		f := incident(ns)
		f.Spec.Steps[0].ForEach, f.Spec.Steps[0].MaxItems = "flow.input.ids", new(int32(2))
		f.Spec.Steps[0].Input = in(`{"prompt":"${item}"}`)
		f.Spec.Steps[2].Input = in(`{"prompt":"${steps.logs.outputs[0].text}"}`)
		Expect(k8sClient.Create(ctx, f)).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("True/Ready"))

		Expect(k8sClient.Create(ctx, &crewkubev1beta1.FlowRun{Namespace: ns, Name: "many", Spec: crewkubev1beta1.FlowRunSpec{
			Flow: "incident", Input: in(`{"id":"INC-9","ids":["a","b","c"]}`)}})).To(Succeed())
		Eventually(phaseOf(ns, "many")).Should(Equal(crewkubev1beta1.FlowRunFailed))
		Expect(runOf(ns, "many")().Status.Error).To(HavePrefix("step logs: TooManyItems"))

		Expect(k8sClient.Create(ctx, &crewkubev1beta1.FlowRun{Namespace: ns, Name: "rejected", Spec: crewkubev1beta1.FlowRunSpec{
			Flow: "incident", Input: in(`{"id":"INC-9","ids":["a"]}`)}})).To(Succeed())
		Eventually(phaseOf(ns, "rejected")).Should(Equal(crewkubev1beta1.FlowRunAwaitingApproval))
		Eventually(func() error {
			r := runOf(ns, "rejected")()
			r.Spec.Approvals = []crewkubev1beta1.FlowApproval{{Step: "approve", Decision: crewkubev1beta1.Reject,
				User: "alice", Reason: "not now"}}
			return k8sClient.Update(ctx, r)
		}).Should(Succeed())
		Eventually(phaseOf(ns, "rejected")).Should(Equal(crewkubev1beta1.FlowRunFailed))
		r := runOf(ns, "rejected")()
		Expect(r.Status.Error).To(Equal("step approve: Rejected: rejected by alice: not now"))
		Expect(r.Status.Steps[4].Phase).To(Equal(crewkubev1beta1.StepPending), "nothing runs after a failure")

		Expect(k8sClient.Create(ctx, &crewkubev1beta1.FlowRun{Namespace: ns, Name: "orphan", Spec: crewkubev1beta1.FlowRunSpec{
			Flow: "missing"}})).To(Succeed())
		Eventually(phaseOf(ns, "orphan")).Should(Equal(crewkubev1beta1.FlowRunFailed))
		Expect(runOf(ns, "orphan")().Status.Error).To(HavePrefix(reasonFlowMissing))
	})

	It("runs a Flow on Argo Workflows: renders the Workflow, mirrors its nodes, and resumes approvals", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		Expect(k8sClient.Create(ctx, flowAgent(ns, "logs", fromFlow))).To(Succeed())
		Expect(k8sClient.Create(ctx, flowAgent(ns, "metrics", fromFlow))).To(Succeed())
		Expect(k8sClient.Create(ctx, flowAgent(ns, "classify", crewkubev1beta1.Caller{Flow: "incident", AssertsUser: true}))).To(Succeed())
		Expect(k8sClient.Create(ctx, &corev1.Service{Namespace: ns, Name: "status-page", Spec: corev1.ServiceSpec{
			Ports: []corev1.ServicePort{{Name: "http", Port: 8080}}}})).To(Succeed())
		f := incident(ns)
		f.Spec.Engine = crewkubev1beta1.EngineArgo
		Expect(k8sClient.Create(ctx, f)).To(Succeed())
		Eventually(readyOf(ns)).Should(Equal("True/Ready"))
		var executor rbacv1.RoleBinding
		Eventually(func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: flowArgoRole}, &executor)
		}).Should(Succeed())
		Expect(executor.Subjects[0].Name).To(Equal("flow-incident"))
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: flowEngineArgoRole}, &rbacv1.RoleBinding{})).To(Succeed())

		Expect(k8sClient.Create(ctx, &crewkubev1beta1.FlowRun{Namespace: ns, Name: "on-argo", Spec: crewkubev1beta1.FlowRunSpec{
			Flow: "incident", Input: in(`{"id":"INC-7"}`), User: &crewkubev1beta1.FlowRunUser{Username: "bob", Issuer: "kubernetes"}}})).
			To(Succeed())
		wf := &unstructured.Unstructured{}
		wf.SetGroupVersionKind(argoWorkflow)
		Eventually(func() error { return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "on-argo"}, wf) }).Should(Succeed())
		Expect(wf.Object["spec"]).To(HaveKeyWithValue("serviceAccountName", "flow-incident"))
		Expect(wf.GetAnnotations()).To(HaveKey(annotationFlowSpec), "the run keeps the Flow it started with")
		templates, _, _ := unstructured.NestedSlice(wf.Object, "spec", "templates")
		Expect(templates).To(HaveLen(6))
		dag := templates[0].(map[string]any)["dag"].(map[string]any)["tasks"].([]any)
		Expect(dag[2]).To(HaveKeyWithValue("depends", "logs && metrics"))
		Expect(fmt.Sprint(dag[4])).To(ContainSubstring("{{tasks.approve.outputs.parameters.result}}"),
			"a step reads every earlier step, approvals included")
		Expect(templates[4]).To(HaveKey("suspend"))
		env := templates[3].(map[string]any)["container"].(map[string]any)["env"].([]any)
		raw, err := base64.StdEncoding.DecodeString(env[0].(map[string]any)["value"].(string))
		Expect(err).NotTo(HaveOccurred())
		var cfg flow.StepConfig
		Expect(json.Unmarshal(raw, &cfg)).To(Succeed())
		Expect(cfg.Needs).To(Equal([]string{"logs", "metrics"}))
		Expect(cfg.Targets[0].Endpoint.User.Username).To(Equal("bob"), "the user goes only where the Flow is trusted with it")
		Expect(cfg.Run).To(Equal(string(runOf(ns, "on-argo")().UID)))
		Expect(fmt.Sprint(wf.Object["spec"])).To(ContainSubstring("crewkube.com/" + ns + "/status-page"))

		By("playing Argo's controller")
		// A minute ago, not a fixed date: approval timeouts and run retention count from it.
		started := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339)
		node := func(name, kind, phase, result string) map[string]any {
			n := map[string]any{"displayName": name, "type": kind, "phase": phase, "startedAt": started}
			if result != "" {
				n["outputs"] = map[string]any{"parameters": []any{map[string]any{"name": "result", "value": result}}}
			}
			return n
		}
		setNodes := func(phase string, nodes map[string]any) {
			Eventually(func() error {
				w := &unstructured.Unstructured{}
				w.SetGroupVersionKind(argoWorkflow)
				if err := k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "on-argo"}, w); err != nil {
					return err
				}
				old, _, _ := unstructured.NestedMap(w.Object, "status", "nodes")
				if old == nil {
					old = map[string]any{}
				}
				maps.Copy(old, nodes)
				_ = unstructured.SetNestedMap(w.Object, old, "status", "nodes")
				_ = unstructured.SetNestedField(w.Object, phase, "status", "phase")
				return k8sClient.Update(ctx, w)
			}).Should(Succeed())
		}
		done := func(text string) string {
			return `{"phase":"Succeeded","output":{"text":"` + text + `"},"revisions":["r1"],` +
				`"runs":[{"agent":"` + text + `","interface":"ask","version":"v1","id":"run-` + text + `"}]}`
		}
		setNodes("Running", map[string]any{
			"n0": map[string]any{"displayName": "on-argo", "type": "DAG", "phase": "Running"},
			"n1": node("logs", "Pod", "Succeeded", done("logs")), "n2": node("metrics", "Pod", "Succeeded", done("metrics")),
			"n3": node("classify", "Pod", "Succeeded", done("classify")), "n4": node("approve", "Suspend", "Running", "")})
		Eventually(phaseOf(ns, "on-argo")).Should(Equal(crewkubev1beta1.FlowRunAwaitingApproval))
		Expect(runOf(ns, "on-argo")().Status.Steps[2].Revisions).To(Equal([]string{"r1"}))
		Expect(runOf(ns, "on-argo")().Status.Steps[2].Runs).To(Equal([]crewkubev1beta1.FlowStepRun{
			{Agent: "classify", Interface: "ask", Version: "v1", ID: "run-classify"}}), "the step container's runs")
		var kept corev1.Secret
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "on-argo-outputs"}, &kept)).To(Succeed())
		Expect(string(kept.Data[stepKey+"classify"])).To(Equal(`{"output":{"text":"classify"}}`),
			"each succeeded step's output, while the run waits")

		Eventually(func() error {
			r := runOf(ns, "on-argo")()
			r.Spec.Approvals = []crewkubev1beta1.FlowApproval{{Step: "approve", Decision: crewkubev1beta1.Approve, User: "alice"}}
			return k8sClient.Update(ctx, r)
		}).Should(Succeed())
		Eventually(func() string {
			_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "on-argo"}, wf)
			n, _, _ := unstructured.NestedMap(wf.Object, "status", "nodes", "n4")
			return fmt.Sprint(n["phase"], n["outputs"])
		}).Should(And(HavePrefix("Succeeded"), ContainSubstring(`"user":"alice"`)), "the engine resumes the suspend node")

		setNodes("Succeeded", map[string]any{"n5": node("publish", "Pod", "Succeeded", `{"phase":"Succeeded","output":{"published":true}}`)})
		Eventually(phaseOf(ns, "on-argo")).Should(Equal(crewkubev1beta1.FlowRunSucceeded))
		var outputs corev1.Secret
		Expect(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "on-argo-outputs"}, &outputs)).To(Succeed())
		Expect(string(outputs.Data[outputKey])).To(Equal(`{"published":true}`))
		Expect(runOf(ns, "on-argo")().Status.Steps[3].ApprovedBy).To(Equal("alice"))

		By("failing the run with the failed step's reason")
		Expect(k8sClient.Create(ctx, &crewkubev1beta1.FlowRun{Namespace: ns, Name: "argo-fails", Spec: crewkubev1beta1.FlowRunSpec{
			Flow: "incident", Input: in(`{"id":"INC-8"}`)}})).To(Succeed())
		Eventually(func() error { return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "argo-fails"}, wf) }).Should(Succeed())
		Eventually(func() error {
			_ = k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "argo-fails"}, wf)
			_ = unstructured.SetNestedMap(wf.Object, map[string]any{"n1": node("logs", "Pod", "Failed",
				`{"phase":"Failed","reason":"CallFailed","message":"Forbidden: not allowed"}`)}, "status", "nodes")
			_ = unstructured.SetNestedField(wf.Object, "Failed", "status", "phase")
			return k8sClient.Update(ctx, wf)
		}).Should(Succeed())
		Eventually(phaseOf(ns, "argo-fails")).Should(Equal(crewkubev1beta1.FlowRunFailed))
		Expect(runOf(ns, "argo-fails")().Status.Error).To(Equal("step logs: CallFailed: Forbidden: not allowed"))

		Expect(k8sClient.Delete(ctx, &crewkubev1beta1.Flow{Namespace: ns, Name: "incident"})).To(Succeed())
		Eventually(func() bool {
			return apierrors.IsNotFound(k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: flowEngineArgoRole}, &rbacv1.RoleBinding{}))
		}).Should(BeTrue(), "the engine may create Workflows only where Argo Flows are")
	})
})
