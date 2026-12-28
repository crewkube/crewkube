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
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const commandDashboard = "dashboard"

//go:embed dashboard.html
var dashboardFiles embed.FS

var pages = template.Must(template.New("").Funcs(template.FuncMap{
	"when":  when,
	"took":  took,
	"ready": ready,
}).ParseFS(dashboardFiles, "dashboard.html"))

// dash serves the read-only dashboard (0001 §9, §14.4 P4, P5): server-rendered pages from the Kubernetes
// API with the viewer's own kubeconfig, so the viewer's RBAC decides what it shows. It never shows a
// payload: no input, output, tool arguments, or error details, only status, times, and names.
type dash struct {
	dyn       dynamic.Interface
	namespace string
	// gateRuns lists an agent's runs of a PostgreSQL run store through its gate as the --caller, and
	// gateRun reads one; both nil without --caller.
	gateRuns func(ctx context.Context, agent string) ([]runRow, error)
	gateRun  func(ctx context.Context, agent, id string) (*runPage, error)
}

func dashboard(ctx context.Context, o *options, stdout io.Writer) error {
	cfg, _, err := connect(o)
	if err != nil {
		return err
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return err
	}
	d := &dash{dyn: dyn, namespace: o.namespace}
	if o.caller != "" {
		d.gateRuns, d.gateRun = viaGate(o)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(o.port)))
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: d.handler(ln.Addr().String()), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	_, _ = fmt.Fprintf(stdout, "Dashboard of namespace %s on http://%s/ (Ctrl+C stops it)\n", o.namespace, ln.Addr())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// handler answers only requests for its own address: another site the browser visits cannot reach the
// pages through a DNS name that resolves to 127.0.0.1.
func (d *dash) handler(addr string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", d.overview)
	mux.HandleFunc("GET /agents/{name}", d.agent)
	mux.HandleFunc("GET /runs/{name}", d.run)
	mux.HandleFunc("GET /agents/{agent}/runs/{id}", d.storedRun)
	mux.HandleFunc("GET /flowruns/{name}", d.flowRun)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr {
			http.Error(w, "unknown host", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		w.Header().Set("X-Frame-Options", "DENY")
		mux.ServeHTTP(w, r)
	})
}

// list reads the namespace's objects of a resource. A list the viewer may not read is a note on the
// page, not an error.
func list[T any](ctx context.Context, d *dash, resource, selector string, notes *[]string) []T {
	res := d.dyn.Resource(crewkubev1alpha1.GroupVersion.WithResource(resource)).Namespace(d.namespace)
	l, err := res.List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		*notes = append(*notes, noteOf(resource, err))
		return nil
	}
	out := make([]T, 0, len(l.Items))
	for _, u := range l.Items {
		var t T
		if runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &t) == nil {
			out = append(out, t)
		}
	}
	return out
}

func get[T any](ctx context.Context, d *dash, resource, name string) (*T, error) {
	u, err := d.dyn.Resource(crewkubev1alpha1.GroupVersion.WithResource(resource)).Namespace(d.namespace).
		Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	var t T
	return &t, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &t)
}

func noteOf(resource string, err error) string {
	if apierrors.IsForbidden(err) {
		return "Your Kubernetes user may not list " + resource + " here."
	}
	if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
		return "No " + resource + " in this cluster."
	}
	return "Could not list " + resource + ": " + err.Error()
}

// edge is one line of the agent graph: who calls what.
type edge struct{ From, To, Via string }

type overviewPage struct {
	Namespace string
	Notes     []string
	Agents    []crewkubev1alpha1.Agent
	Edges     []edge
	Skills    []skillRow
	Flows     []flowRow
}

type skillRow struct {
	Name, Description, Source string
	UsedBy                    []string
}

type flowRow struct {
	Name  string
	Steps []string
	Runs  []crewkubev1alpha1.FlowRun
}

func (d *dash) overview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := overviewPage{Namespace: d.namespace}
	p.Agents = list[crewkubev1alpha1.Agent](ctx, d, "agents", "", &p.Notes)
	for _, a := range p.Agents {
		p.Edges = append(p.Edges, edgesOf(&a)...)
	}
	skills := list[crewkubev1alpha1.Skill](ctx, d, "skills", "", &p.Notes)
	for _, s := range skills {
		row := skillRow{Name: s.Name, Description: s.Status.Description, Source: s.Status.Source}
		for _, a := range p.Agents {
			if slices.ContainsFunc(a.Spec.Skills, func(ref crewkubev1alpha1.SkillRef) bool { return ref.Name == s.Name }) {
				row.UsedBy = append(row.UsedBy, a.Name)
			}
		}
		p.Skills = append(p.Skills, row)
	}
	flows := list[crewkubev1alpha1.Flow](ctx, d, "flows", "", &p.Notes)
	runs := list[crewkubev1alpha1.FlowRun](ctx, d, "flowruns", "", &p.Notes)
	newestFirst(runs, func(r crewkubev1alpha1.FlowRun) time.Time { return r.CreationTimestamp.Time })
	for _, f := range flows {
		row := flowRow{Name: f.Name}
		for _, s := range f.Spec.Steps {
			step := s.Name
			if len(s.DependsOn) > 0 {
				step += " ← " + strings.Join(s.DependsOn, ", ")
			}
			row.Steps = append(row.Steps, step)
		}
		for _, run := range runs {
			if run.Spec.Flow == f.Name && len(row.Runs) < maxRows {
				row.Runs = append(row.Runs, run)
			}
		}
		p.Flows = append(p.Flows, row)
	}
	render(w, "overview", p)
}

// edgesOf are an Agent's callers and tool targets, from its spec.
func edgesOf(a *crewkubev1alpha1.Agent) []edge {
	var out []edge
	for _, in := range a.Spec.Interfaces {
		for _, c := range in.AllowedCallers {
			out = append(out, edge{From: callerName(c), To: "agent " + a.Name, Via: in.Name + "/" + in.Version})
		}
	}
	for _, c := range a.Spec.Callers {
		out = append(out, edge{From: callerName(c), To: "agent " + a.Name, Via: "ask/v1"})
	}
	for _, t := range a.Spec.Tools {
		to := ""
		switch {
		case t.Target.Agent != nil:
			to = "agent " + t.Target.Agent.Name
		case t.Target.Service != nil:
			to = "service " + t.Target.Service.ServiceRef.Name
		case t.Target.ToolProvider != nil:
			to = "toolprovider " + t.Target.ToolProvider.Name
		}
		out = append(out, edge{From: "agent " + a.Name, To: to, Via: "tool " + t.Name})
	}
	for _, m := range a.Spec.Memory {
		out = append(out, edge{From: "agent " + a.Name, To: "memory " + m.Name, Via: string(m.Mode)})
	}
	for _, k := range a.Spec.Knowledge {
		out = append(out, edge{From: "agent " + a.Name, To: "knowledge " + k.Name, Via: "search"})
	}
	return out
}

func callerName(c crewkubev1alpha1.Caller) string {
	switch {
	case c.ServiceAccount != "":
		return "serviceaccount " + c.ServiceAccount
	case c.Agent != "":
		return "agent " + c.Agent
	case c.Trigger != "":
		return "trigger " + c.Trigger
	case c.Flow != "":
		return "flow " + c.Flow
	case c.Issuer != nil:
		return "issuer " + c.Issuer.Name
	case c.AgentSelector != nil:
		return "agents " + metav1.FormatLabelSelector(c.AgentSelector)
	}
	return "?"
}

// maxRows bounds every list of runs on a page.
const maxRows = 50

// runRow is a run as the dashboard lists it.
type runRow struct {
	Name, Phase, Interface, Link string
	Created                      time.Time
	Started, Completed           *time.Time
}

type agentPage struct {
	Namespace string
	Notes     []string
	Agent     *crewkubev1alpha1.Agent
	Edges     []edge
	Runs      []runRow
	ViaGate   bool
}

func (d *dash) agent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a, err := get[crewkubev1alpha1.Agent](ctx, d, "agents", r.PathValue("name"))
	if err != nil {
		problem(w, err)
		return
	}
	p := agentPage{Namespace: d.namespace, Agent: a, Edges: edgesOf(a)}
	if d.gateRuns != nil {
		p.ViaGate = true
		rows, err := d.gateRuns(ctx, a.Name)
		if err != nil {
			p.Notes = append(p.Notes, "Runs through the gate: "+err.Error())
		}
		p.Runs = rows
	} else {
		runs := list[crewkubev1alpha1.AgentRun](ctx, d, "agentruns", crewkubev1alpha1.RunLabelAgent+"="+a.Name, &p.Notes)
		newestFirst(runs, func(r crewkubev1alpha1.AgentRun) time.Time { return r.CreationTimestamp.Time })
		for _, run := range runs[:min(len(runs), maxRows)] {
			p.Runs = append(p.Runs, runRow{Name: run.Name, Phase: string(run.Status.Phase),
				Link:      "/runs/" + url.PathEscape(run.Name),
				Interface: run.Spec.Interface + "/" + run.Spec.Version, Created: run.CreationTimestamp.Time,
				Started: timeOf(run.Status.StartTime), Completed: timeOf(run.Status.CompletionTime)})
		}
	}
	render(w, "agent", p)
}

// runPage is one run's timeline: status, tool calls, approvals, and durations, never a payload.
type runPage struct {
	Namespace, Name, Agent, Interface, Caller string
	Phase, Revision, ServedModel, ErrorCode   string
	Created                                   time.Time
	Started, Completed                        *time.Time
	Timeline                                  []crewkubev1alpha1.TimelineEntry
	Approvals                                 []approvalRow
	Notes                                     []string
}

// approvalRow is a tool call's approval without its arguments.
type approvalRow struct {
	Tool, Decision, By string
	Expires            time.Time
}

func (d *dash) run(w http.ResponseWriter, r *http.Request) {
	run, err := get[crewkubev1alpha1.AgentRun](r.Context(), d, "agentruns", r.PathValue("name"))
	if err != nil {
		problem(w, err)
		return
	}
	render(w, "run", pageOf(d.namespace, run))
}

// pageOf copies only what the page shows, so no template can reach the run's input or output.
func pageOf(namespace string, run *crewkubev1alpha1.AgentRun) *runPage {
	p := &runPage{Namespace: namespace, Name: run.Name, Agent: run.Spec.Agent,
		Interface: run.Spec.Interface + "/" + run.Spec.Version, Caller: run.Spec.Caller, Phase: string(run.Status.Phase),
		Revision: run.Status.Revision, ServedModel: run.Status.ServedModel, Created: run.CreationTimestamp.Time,
		Started: timeOf(run.Status.StartTime), Completed: timeOf(run.Status.CompletionTime),
		Timeline: run.Status.Timeline}
	if run.Status.Error != nil {
		p.ErrorCode = run.Status.Error.Code
	}
	for _, a := range run.Status.Approvals {
		p.Approvals = append(p.Approvals, approvalRow{Tool: a.Tool, Decision: a.Decision, By: a.By, Expires: a.Expires.Time})
	}
	slices.SortFunc(p.Approvals, func(a, b approvalRow) int { return a.Expires.Compare(b.Expires) })
	return p
}

func (d *dash) storedRun(w http.ResponseWriter, r *http.Request) {
	if d.gateRun == nil {
		http.NotFound(w, r)
		return
	}
	p, err := d.gateRun(r.Context(), r.PathValue("agent"), r.PathValue("id"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	p.Namespace = d.namespace
	render(w, "run", p)
}

type flowRunPage struct {
	Namespace string
	Notes     []string
	Run       *crewkubev1alpha1.FlowRun
}

func (d *dash) flowRun(w http.ResponseWriter, r *http.Request) {
	run, err := get[crewkubev1alpha1.FlowRun](r.Context(), d, "flowruns", r.PathValue("name"))
	if err != nil {
		problem(w, err)
		return
	}
	run.Spec.Input, run.Status.Outputs = nil, "" // never on a page
	render(w, "flowrun", flowRunPage{Namespace: d.namespace, Run: run})
}

func render(w http.ResponseWriter, page string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := pages.ExecuteTemplate(w, page, data); err != nil {
		_, _ = io.WriteString(w, template.HTMLEscapeString(err.Error()))
	}
}

func problem(w http.ResponseWriter, err error) {
	status := http.StatusBadGateway
	var s apierrors.APIStatus
	if errors.As(err, &s) {
		status = int(s.Status().Code)
	}
	http.Error(w, err.Error(), status)
}

func newestFirst[T any](items []T, created func(T) time.Time) {
	slices.SortStableFunc(items, func(a, b T) int { return created(b).Compare(created(a)) })
}

func timeOf(t *metav1.Time) *time.Time {
	if t == nil {
		return nil
	}
	return &t.Time
}

func when(t any) string {
	switch t := t.(type) {
	case time.Time:
		return t.Local().Format(time.DateTime)
	case *time.Time:
		if t != nil {
			return t.Local().Format(time.DateTime)
		}
	case metav1.Time:
		return t.Local().Format(time.DateTime)
	case *metav1.Time:
		if t != nil {
			return t.Local().Format(time.DateTime)
		}
	}
	return ""
}

func took(start, end *time.Time) string {
	if start == nil || end == nil {
		return ""
	}
	return end.Sub(*start).Round(time.Millisecond).String()
}

// ready is the Ready condition as one word and its reason.
func ready(conditions []metav1.Condition) string {
	c := meta.FindStatusCondition(conditions, "Ready")
	if c == nil {
		return "Unknown"
	}
	if c.Status == metav1.ConditionTrue {
		return "Ready"
	}
	return "Not ready: " + c.Reason
}

// viaGate reads the runs of a PostgreSQL run store through an agent's gate as the caller (0001 §14.6
// V10): the viewer needs to be allowed to request its tokens, and sees only that caller's runs.
func viaGate(o *options) (
	func(context.Context, string) ([]runRow, error), func(context.Context, string, string) (*runPage, error)) {
	fetch := func(ctx context.Context, agent, path string, into any) error {
		a := *o
		a.agent = agent
		base, token, stop, err := reach(ctx, &a)
		if err != nil {
			return err
		}
		defer stop()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("the agent answered %s", resp.Status)
		}
		return json.NewDecoder(resp.Body).Decode(into)
	}
	// gateView holds only what the pages show: the gate's answer also carries the output.
	type gateView struct {
		RunID, Status, Interface, Version string
		CreatedAt                         time.Time
		CompletionTime                    *time.Time
		Error                             *struct{ Code string }
		Timeline                          []crewkubev1alpha1.TimelineEntry
	}
	runs := func(ctx context.Context, agent string) ([]runRow, error) {
		var l struct{ Runs []gateView }
		if err := fetch(ctx, agent, "/v1/runs", &l); err != nil {
			return nil, err
		}
		out := make([]runRow, 0, len(l.Runs))
		for _, v := range l.Runs {
			out = append(out, runRow{Name: v.RunID, Phase: v.Status, Interface: v.Interface + "/" + v.Version,
				Link: "/agents/" + url.PathEscape(agent) + "/runs/" + url.PathEscape(v.RunID), Created: v.CreatedAt,
				Started: &v.CreatedAt, Completed: v.CompletionTime})
		}
		return out, nil
	}
	run := func(ctx context.Context, agent, id string) (*runPage, error) {
		var v gateView
		if err := fetch(ctx, agent, "/v1/runs/"+url.PathEscape(id), &v); err != nil {
			return nil, err
		}
		p := &runPage{Name: v.RunID, Agent: agent, Interface: v.Interface + "/" + v.Version, Caller: o.caller,
			Phase:   v.Status,
			Created: v.CreatedAt, Started: &v.CreatedAt, Completed: v.CompletionTime, Timeline: v.Timeline}
		if v.Error != nil {
			p.ErrorCode = v.Error.Code
		}
		return p, nil
	}
	return runs, run
}
