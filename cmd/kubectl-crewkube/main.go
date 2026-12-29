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

// Command kubectl-crewkube is the kubectl plugin: kubectl crewkube call <agent> <interface>/<version>
// --caller <serviceaccount> -f <input> calls an agent as one of its allowed callers (0001 §7.2);
// kubectl crewkube catalog prints the namespace's interface catalog (0001 §3, Discovery);
// kubectl crewkube eval run <evaluation> [--wait] runs an AgentEvaluation again (proposal 0004);
// kubectl crewkube flow run|approve starts a FlowRun or decides one of its approval steps (proposal 0005);
// kubectl crewkube user erase|export erases or exports one user's data in a namespace (0001 §14.3 D8);
// kubectl crewkube knowledge import writes records to a knowledge from JSON Lines (0001 §14.4 P9);
// kubectl crewkube dashboard serves a read-only dashboard of a namespace on localhost (0001 §14.4 P4).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/portforward"
	"k8s.io/client-go/transport/spdy"
	"k8s.io/streaming/pkg/httpstream"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
)

const usage = `Call a CrewKube agent as one of its allowed callers, print the interface catalog, run an evaluation,
start and approve flow runs, erase and export a user's data, import knowledge records, or serve a
read-only dashboard.

Usage:
  kubectl crewkube call <agent> <interface>/<version> --caller <serviceaccount> [-f <file>|-] [flags]
  kubectl crewkube runs <agent> --caller <serviceaccount> [flags]
  kubectl crewkube catalog [--application <name>] [flags]
  kubectl crewkube eval run <evaluation> [--wait] [flags]
  kubectl crewkube flow run <flow> [--input <json>] [--wait] [flags]
  kubectl crewkube flow approve <run> <step> [--reject] [--reason <text>] [flags]
  kubectl crewkube user erase|export --username <name> [--issuer <issuer>] [--image <gate image>] [flags]
  kubectl crewkube knowledge import <agent> <knowledge> --caller <editor serviceaccount> [-f <file>|-] [flags]
  kubectl crewkube dashboard [--port <port>] [--caller <serviceaccount>] [flags]

call requests a short-lived token for the ServiceAccount (you need permission to create tokens
for it), port-forwards to one of the agent's Pods, sends the input, and prints the output.

runs lists that caller's newest async runs of the agent the same way, wherever the namespace keeps runs.

catalog prints one OpenAPI 3.1 document with the interfaces of every Agent in the namespace, or of
one Application's Agents, from the Agents' catalog ConfigMaps (you need permission to list ConfigMaps).

eval run starts a new run of an AgentEvaluation (you need permission to update it). With --wait it
waits for the result, prints the failed cases, and exits 0 when it passed, 1 when it failed, and 2
when it could not run.

flow run creates a FlowRun as you: its user context is your Kubernetes user. With --wait it prints the
steps when the run ends and exits 0 when it succeeded, 1 when it failed, and 2 when it could not run.
flow approve approves (or with --reject rejects) a waiting approval step; you must be one of its approvers.
Both need the role crewkube-flowrun in the namespace.

user erase deletes one user's sessions, finished runs, and memory records in the namespace and prints
the counts; user export prints them as JSON and changes nothing. --issuer is the user context's issuer,
empty for an unverified user. Stores are reached by a short-lived Job with the gate image (by default the
one the namespace's agents run); you need permission to create Jobs, list Pods and StateStores, and
port-forward (export), and to list and delete AgentRuns when the namespace keeps runs as objects.
Knowledge is shared, not personal, and never touched.

knowledge import writes the records of a JSON Lines file, one {"key", "text", "source"?, "tags"?} per
line, to the knowledge through one of the agents that use it, as one of the knowledge's editors (a token
for it, as for call). Records with a known key are updated. A malformed line writes nothing; the
output counts the records created and updated.

dashboard serves read-only pages of the namespace on 127.0.0.1 until stopped: agents and their graph
of callers and tools, skills, flows and their runs, and asynchronous run timelines, never inputs,
outputs, or tool arguments. It reads with your kubeconfig, so it shows what you may read. With
--caller it lists runs kept in a PostgreSQL StateStore through each agent's gate, as that caller.

Flags:
`

// gatePort is the gate's port in every agent Pod.
const gatePort = "8080"

type options struct {
	command                string
	agent, iface, version  string
	caller, input          string
	application            string
	namespace, kubeContext string
	kubeconfig             string
	timeout                time.Duration
	wait                   bool
	evaluation             string
	flow, flowInput        string
	run, step, reason      string
	reject                 bool
	username, issuer       string
	image                  string
	knowledge              string
	port                   int
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	o, err := parse(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return 2
	}
	if o.command == commandDashboard {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := dashboard(ctx, o, stdout); err != nil {
			_, _ = fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)
	defer cancel()
	switch o.command {
	case commandFlow + " run":
		code, err := flowRun(ctx, o, stdout)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "error:", err)
		}
		return code
	case commandFlow + " approve":
		if err := flowApprove(ctx, o, stdout); err != nil {
			_, _ = fmt.Fprintln(stderr, "error:", err)
			return 1
		}
		return 0
	}
	if o.command == commandEval {
		code, err := evalRun(ctx, o, stdout)
		if err != nil {
			_, _ = fmt.Fprintln(stderr, "error:", err)
		}
		return code
	}
	do := call
	switch o.command {
	case commandCatalog:
		do = func(ctx context.Context, o *options, _ io.Reader, stdout io.Writer) error {
			return catalog(ctx, o, stdout)
		}
	case commandRuns:
		do = func(ctx context.Context, o *options, _ io.Reader, stdout io.Writer) error {
			return listRuns(ctx, o, stdout)
		}
	case commandKnowledge + " import":
		do = knowledgeImport
	case commandUser + " erase", commandUser + " export":
		do = func(ctx context.Context, o *options, _ io.Reader, stdout io.Writer) error {
			return userData(ctx, o, stdout)
		}
	}
	if err := do(ctx, o, stdin, stdout); err != nil {
		_, _ = fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

// parse reads the command line; flags may come before, between, or after the arguments, as in kubectl.
func parse(args []string, stderr io.Writer) (*options, error) {
	o := &options{}
	fs := flag.NewFlagSet("kubectl crewkube", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, usage); fs.PrintDefaults() }
	fs.StringVar(&o.caller, "caller", "", "the ServiceAccount to call as; it must be one of the agent's callers")
	fs.StringVar(&o.input, "f", "-", "the input as a JSON file, or - for standard input")
	fs.StringVar(&o.application, "application", "", "catalog: only the Agents of this Application")
	fs.StringVar(&o.namespace, "n", "", "the namespace (default: the current context's)")
	fs.StringVar(&o.namespace, "namespace", "", "the namespace (default: the current context's)")
	fs.StringVar(&o.kubeContext, "context", "", "the kubeconfig context")
	fs.StringVar(&o.kubeconfig, "kubeconfig", "", "the kubeconfig file")
	fs.DurationVar(&o.timeout, "timeout", 0, "how long to wait for the answer (default 2m, eval run 35m, user 11m)")
	fs.BoolVar(&o.wait, "wait", false, "eval run, flow run: wait for the result")
	fs.StringVar(&o.flowInput, "input", "", "flow run: the flow input as a JSON object (default {})")
	fs.BoolVar(&o.reject, "reject", false, "flow approve: reject instead of approve")
	fs.StringVar(&o.reason, "reason", "", "flow approve: the reason, recorded in the run")
	fs.StringVar(&o.username, "username", "", "user erase|export: the user context's username")
	fs.StringVar(&o.issuer, "issuer", "", "user erase|export: the user context's issuer (empty for an unverified user)")
	fs.IntVar(&o.port, "port", 0, "dashboard: the local port (default: a free one)")
	fs.StringVar(&o.image, "image", "", "user erase|export: the gate image (default: the namespace's agents')")
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			break
		}
		positional, args = append(positional, fs.Arg(0)), fs.Args()[1:]
	}
	if len(positional) == 3 && positional[0] == commandEval && positional[1] == "run" {
		if o.timeout == 0 {
			o.timeout = 35 * time.Minute // an evaluation's default timeout is 30m, plus the wait for its start
		}
		o.command, o.evaluation = commandEval, positional[2]
		return o, nil
	}
	if len(positional) == 2 && positional[0] == commandUser {
		return parseUser(o, positional[1])
	}
	if o.timeout == 0 {
		o.timeout = 2 * time.Minute
	}
	switch {
	case len(positional) == 3 && positional[0] == commandFlow && positional[1] == "run":
		o.command, o.flow = commandFlow+" run", positional[2]
		return o, nil
	case len(positional) == 4 && positional[0] == commandFlow && positional[1] == "approve":
		o.command, o.run, o.step = commandFlow+" approve", positional[2], positional[3]
		return o, nil
	}
	if len(positional) > 1 && positional[0] == commandKnowledge {
		return parseKnowledge(o, positional[1:])
	}
	if len(positional) == 1 && slices.Contains([]string{commandCatalog, commandDashboard}, positional[0]) {
		o.command = positional[0]
		return o, nil
	}
	if len(positional) == 2 && positional[0] == commandRuns {
		if o.caller == "" {
			return nil, errors.New("--caller is required: the ServiceAccount whose runs to list")
		}
		o.command, o.agent = commandRuns, positional[1]
		return o, nil
	}
	if len(positional) != 3 || positional[0] != "call" {
		fs.Usage()
		return nil, errors.New("expected: call <agent> <interface>/<version>, runs <agent>, catalog, " +
			"eval run <evaluation>, flow run <flow>, flow approve <run> <step>, user erase|export, " +
			"knowledge import <agent> <knowledge>, or dashboard")
	}
	o.command, o.agent = positional[0], positional[1]
	var ok bool
	if o.iface, o.version, ok = strings.Cut(positional[2], "/"); !ok || o.iface == "" || o.version == "" {
		return nil, fmt.Errorf("%q is not <interface>/<version>, for example ask/v1", positional[2])
	}
	if o.caller == "" {
		return nil, errors.New("--caller is required: an allowed caller's ServiceAccount")
	}
	return o, nil
}

// parseUser checks user erase|export.
func parseUser(o *options, action string) (*options, error) {
	if action != "erase" && action != "export" {
		return nil, errors.New("expected: user erase or user export")
	}
	if o.username == "" {
		return nil, errors.New("--username is required: whose data to " + action)
	}
	if o.timeout == 0 {
		o.timeout = 11 * time.Minute // the Job's deadline is 10 minutes
	}
	o.command = commandUser + " " + action
	return o, nil
}

const (
	commandCatalog = "catalog"
	commandRuns    = "runs"
)

// connect loads the kubeconfig and sets the namespace to the context's when none was given.
func connect(o *options) (*rest.Config, *kubernetes.Clientset, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	rules.ExplicitPath = o.kubeconfig
	overrides := &clientcmd.ConfigOverrides{CurrentContext: o.kubeContext}
	loader := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides)
	cfg, err := loader.ClientConfig()
	if err != nil {
		return nil, nil, err
	}
	if o.namespace == "" {
		if o.namespace, _, err = loader.Namespace(); err != nil {
			return nil, nil, err
		}
	}
	clients, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, nil, err
	}
	// A discovery error is left to the command's own request, which reports it better.
	if groups, err := clients.Discovery().ServerGroups(); err == nil {
		if err := servesOurVersion(groups); err != nil {
			return nil, nil, err
		}
	}
	return cfg, clients, nil
}

// servesOurVersion refuses a cluster whose CrewKube serves another API version than this plugin's,
// where every command would find nothing.
func servesOurVersion(groups *metav1.APIGroupList) error {
	ours := crewkubev1beta1.GroupVersion
	for _, g := range groups.Groups {
		if g.Name != ours.Group {
			continue
		}
		served := make([]string, 0, len(g.Versions))
		for _, v := range g.Versions {
			if v.Version == ours.Version {
				return nil
			}
			served = append(served, v.GroupVersion)
		}
		return fmt.Errorf("the cluster serves %s, this plugin %s: "+
			"use the plugin of the CrewKube release installed there, or upgrade CrewKube", strings.Join(served, ", "), ours)
	}
	return nil
}

// catalog prints the namespace's interface catalog as one OpenAPI document.
func catalog(ctx context.Context, o *options, stdout io.Writer) error {
	_, clients, err := connect(o)
	if err != nil {
		return err
	}
	cms, err := clients.CoreV1().ConfigMaps(o.namespace).List(ctx, metav1.ListOptions{
		LabelSelector: "app.kubernetes.io/component=" + gate.CatalogComponent + ",crewkube.com/agent"})
	if err != nil {
		return fmt.Errorf("the interface catalog of namespace %s: %w", o.namespace, err)
	}
	entries := make(map[string][]byte, len(cms.Items))
	for _, cm := range cms.Items {
		entries[cm.Labels["crewkube.com/agent"]] = []byte(cm.Data[gate.CatalogKey])
	}
	return printCatalog(o.namespace, entries, o.application, stdout)
}

// printCatalog merges the catalog entries, keyed by agent name, into one document.
func printCatalog(namespace string, entries map[string][]byte, application string, stdout io.Writer) error {
	doc, err := gate.MergeCatalog(namespace, entries, application)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

func call(ctx context.Context, o *options, stdin io.Reader, stdout io.Writer) error {
	input, err := readInput(o.input, stdin)
	if err != nil {
		return err
	}
	base, token, stop, err := reach(ctx, o)
	if err != nil {
		return err
	}
	defer stop()
	return invoke(ctx, base, token, o.iface, o.version, input, stdout)
}

// listRuns prints the caller's async runs of the agent, newest first, as the gate lists them: from
// AgentRun objects or the namespace's PostgreSQL run store alike.
func listRuns(ctx context.Context, o *options, stdout io.Writer) error {
	base, token, stop, err := reach(ctx, o)
	if err != nil {
		return err
	}
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/runs", nil)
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
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("the agent answered %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var list struct {
		Runs []struct {
			RunID, Status, Interface, Version string
			CreatedAt                         time.Time
			CompletionTime                    *time.Time
		}
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return err
	}
	w := tabwriter.NewWriter(stdout, 0, 0, 3, ' ', 0)
	_, _ = fmt.Fprintln(w, "RUN\tSTATUS\tINTERFACE\tCREATED\tDURATION")
	for _, r := range list.Runs {
		took := ""
		if r.CompletionTime != nil {
			took = r.CompletionTime.Sub(r.CreatedAt).Round(time.Second).String()
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s/%s\t%s\t%s\n", r.RunID, r.Status, r.Interface, r.Version,
			r.CreatedAt.Local().Format(time.DateTime), took)
	}
	return w.Flush()
}

// reach port-forwards to a ready Pod of the agent with a short-lived token of the caller.
func reach(ctx context.Context, o *options) (base, token string, stop func(), err error) {
	cfg, clients, err := connect(o)
	if err != nil {
		return "", "", nil, err
	}

	// The audience every caller token of the namespace carries (0001 §7.2); 600 s is the shortest allowed.
	request := &authenticationv1.TokenRequest{Spec: authenticationv1.TokenRequestSpec{
		Audiences: []string{"crewkube.com/" + o.namespace}, ExpirationSeconds: new(int64(600))}}
	tr, err := clients.CoreV1().ServiceAccounts(o.namespace).CreateToken(ctx, o.caller, request, metav1.CreateOptions{})
	if err != nil {
		return "", "", nil, fmt.Errorf("a token for ServiceAccount %s: %w", o.caller, err)
	}

	pods, err := clients.CoreV1().Pods(o.namespace).List(ctx,
		metav1.ListOptions{LabelSelector: "crewkube.com/agent=" + o.agent})
	if err != nil {
		return "", "", nil, err
	}
	pod := readyPod(pods.Items)
	if pod == "" {
		return "", "", nil, fmt.Errorf("agent %s has no ready Pod in namespace %s", o.agent, o.namespace)
	}
	port, stop, err := forward(ctx, cfg, clients, o.namespace, pod)
	if err != nil {
		return "", "", nil, fmt.Errorf("port-forward to Pod %s: %w", pod, err)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port), tr.Status.Token, stop, nil
}

func readInput(name string, stdin io.Reader) ([]byte, error) {
	if name == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(name)
}

// readyPod picks a running, ready Pod.
func readyPod(pods []corev1.Pod) string {
	for _, p := range pods {
		if p.Status.Phase != corev1.PodRunning || p.DeletionTimestamp != nil {
			continue
		}
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
				return p.Name
			}
		}
	}
	return ""
}

// forward opens a port-forward to the gate of the Pod on a free local port, over WebSockets with SPDY
// as the fallback, as kubectl port-forward does.
func forward(ctx context.Context, cfg *rest.Config, clients *kubernetes.Clientset, namespace, pod string) (
	uint16, func(), error) {
	target := clients.CoreV1().RESTClient().Post().
		Resource("pods").Namespace(namespace).Name(pod).SubResource("portforward").URL()
	transport, upgrader, err := spdy.RoundTripperFor(cfg)
	if err != nil {
		return 0, nil, err
	}
	dialer := spdy.NewDialerForStreaming(upgrader, &http.Client{Transport: transport}, http.MethodPost, target)
	if tunneling, err := portforward.NewSPDYOverWebsocketDialerForStreaming(target, cfg); err == nil {
		dialer = portforward.NewFallbackDialerForStreaming(tunneling, dialer, func(err error) bool {
			return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
		})
	}
	fctx, cancel := context.WithCancel(ctx)
	ready := make(chan struct{})
	fw, err := portforward.NewOnAddressesForStreamingWithContext(fctx, dialer,
		[]string{"127.0.0.1"}, []string{"0:" + gatePort}, ready, io.Discard, io.Discard)
	if err != nil {
		cancel()
		return 0, nil, err
	}
	failed := make(chan error, 1)
	go func() { failed <- fw.ForwardPorts() }()
	select {
	case <-ready:
	case err := <-failed:
		cancel()
		return 0, nil, err
	case <-ctx.Done():
		cancel()
		return 0, nil, ctx.Err()
	}
	ports, err := fw.GetPorts()
	if err != nil || len(ports) == 0 {
		cancel()
		return 0, nil, errors.New("no local port")
	}
	return ports[0].Local, cancel, nil
}

// invoke calls the interface and prints the output; an error status is returned with its problem details.
func invoke(ctx context.Context, base, token, iface, version string, input []byte, stdout io.Writer) error {
	u := base + "/v1/interfaces/" + url.PathEscape(iface) + "/" + url.PathEscape(version)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(input))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the agent answered %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	_, err = fmt.Fprintln(stdout, strings.TrimSpace(string(body)))
	return err
}
