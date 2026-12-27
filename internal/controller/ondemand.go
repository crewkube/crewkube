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
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
)

// OnDemand mode (0001 §9, D5): KEDA's HTTP add-on holds a call in its interceptor while the first Pod
// starts, and a metrics-api trigger on the operator's count of queued and running AgentRuns starts the
// agent for asynchronous runs, which no gate reports at zero replicas. The agent's Service keeps its
// address: it has no selector, and its EndpointSlice mirrors the interceptor's; the Pods sit behind
// <agent>-pods, the InterceptorRoute's target.
const (
	interceptorService     = "keda-add-ons-http-interceptor-proxy"
	interceptorPort        = 8080
	kedaScalerPort         = 9090
	defaultOnDemandMax     = 10
	defaultIdleTimeout     = 5 * time.Minute
	reasonOnDemandMissing  = "OnDemandUnavailable"
	labelEndpointManagedBy = "endpointslice.kubernetes.io/managed-by"
	kindService            = "Service"
)

var (
	scaledObjectGVK     = schema.GroupVersionKind{Group: "keda.sh", Version: "v1alpha1", Kind: "ScaledObject"}
	interceptorRouteGVK = schema.GroupVersionKind{Group: "http.keda.sh", Version: "v1beta1", Kind: "InterceptorRoute"}
)

// onDemand is what an OnDemand agent needs besides its Deployment.
type onDemand struct {
	maxReplicas int32
	idle        time.Duration
	// interceptor are the HTTP add-on interceptor's ready addresses, mirrored into the agent's EndpointSlice.
	interceptor []string
	// kedaNamespace and queueURL come from the operator's flags.
	kedaNamespace, queueURL string
}

func (e *effective) applyOnDemand(w *crewkubev1alpha1.Workload) {
	if w == nil || w.Mode != crewkubev1alpha1.ModeOnDemand {
		return
	}
	e.onDemand = &onDemand{maxReplicas: defaultOnDemandMax, idle: defaultIdleTimeout}
	if o := w.OnDemand; o != nil {
		if o.MaxReplicas != nil {
			e.onDemand.maxReplicas = *o.MaxReplicas
		}
		if o.IdleTimeout != nil {
			e.onDemand.idle = o.IdleTimeout.Duration
		}
	}
}

func isOnDemand(a *crewkubev1alpha1.Agent) bool {
	return a.Spec.Workload != nil && a.Spec.Workload.Mode == crewkubev1alpha1.ModeOnDemand
}

func podsServiceName(name string) string { return name + "-pods" }

// resolveOnDemand checks that KEDA and its HTTP add-on are installed and reads the interceptor's addresses.
// Without them the agent is not rolled out, and the condition names what is missing.
func (r *AgentReconciler) resolveOnDemand(ctx context.Context, e *effective) error {
	o := e.onDemand
	o.kedaNamespace, o.queueURL = r.KEDANamespace, r.QueueURL
	for _, gvk := range []schema.GroupVersionKind{scaledObjectGVK, interceptorRouteGVK} {
		list := &unstructured.UnstructuredList{}
		list.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		if err := r.List(ctx, list, client.InNamespace(e.namespace), client.Limit(1)); meta.IsNoMatchError(err) {
			return &invalidSpec{reasonOnDemandMissing, fmt.Sprintf(
				"mode OnDemand needs KEDA with its HTTP add-on: the %s kind (%s) is not installed", gvk.Kind, gvk.Group)}
		} else if err != nil {
			return err
		}
	}
	var eps discoveryv1.EndpointSliceList
	if err := r.List(ctx, &eps, client.InNamespace(o.kedaNamespace),
		client.MatchingLabels{discoveryv1.LabelServiceName: interceptorService}); err != nil {
		return err
	}
	for _, s := range eps.Items {
		for _, ep := range s.Endpoints {
			if ep.Conditions.Ready == nil || *ep.Conditions.Ready {
				o.interceptor = append(o.interceptor, ep.Addresses...)
			}
		}
	}
	if len(o.interceptor) == 0 {
		return &invalidSpec{reasonOnDemandMissing, fmt.Sprintf(
			"mode OnDemand needs the HTTP add-on's interceptor: Service %s in namespace %s has no ready endpoints",
			interceptorService, o.kedaNamespace)}
	}
	slices.Sort(o.interceptor)
	return nil
}

// onDemandObjects are the agent's Service without selector, its EndpointSlice to the interceptor, the
// Pods' Service, the InterceptorRoute, and the ScaledObject.
func onDemandObjects(e *effective) []client.Object {
	o := e.onDemand
	svc := &corev1.Service{
		APIVersion: "v1", Kind: kindService,
		ObjectMeta: objectMeta(e, e.name),
		Spec: corev1.ServiceSpec{Ports: []corev1.ServicePort{
			{Name: portHTTP, Port: 80, TargetPort: intstr.FromInt32(interceptorPort)}}},
	}
	endpoints := make([]discoveryv1.Endpoint, 0, len(o.interceptor))
	for _, ip := range o.interceptor {
		endpoints = append(endpoints, discoveryv1.Endpoint{Addresses: []string{ip}, Conditions: discoveryv1.EndpointConditions{Ready: new(true)}})
	}
	slice := &discoveryv1.EndpointSlice{
		APIVersion: "discovery.k8s.io/v1", Kind: "EndpointSlice",
		ObjectMeta:  objectMeta(e, e.name+"-interceptor"),
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Name: new(portHTTP), Port: new(int32(interceptorPort)), Protocol: new(corev1.ProtocolTCP)}},
		Endpoints:   endpoints,
	}
	slice.Labels[discoveryv1.LabelServiceName] = e.name
	slice.Labels[labelEndpointManagedBy] = crewkubev1alpha1.GroupVersion.Group
	pods := &corev1.Service{
		APIVersion: "v1", Kind: kindService,
		ObjectMeta: objectMeta(e, podsServiceName(e.name)),
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{labelAgent: e.name},
			Ports: []corev1.ServicePort{
				{Name: portHTTP, Port: 80, TargetPort: intstr.FromString(portHTTP)},
				{Name: portMetrics, Port: 9090, TargetPort: intstr.FromString(portMetrics)},
			},
		},
	}
	host := e.name + "." + e.namespace
	route := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"target":        map[string]any{"service": podsServiceName(e.name), "port": int64(80)},
			"rules":         []any{map[string]any{"hosts": []any{e.name, host, host + ".svc", host + ".svc." + ClusterDomain}}},
			"scalingMetric": map[string]any{"concurrency": map[string]any{"targetValue": int64(e.gate.Concurrency)}},
			// The interceptor waits at most the agent's deadline for a Pod and for the answer; the gate keeps the deadline itself.
			"timeouts": map[string]any{"readiness": e.timeout.String(), "request": e.timeout.String(),
				"responseHeader": e.timeout.String()},
		},
	}}
	route.SetGroupVersionKind(interceptorRouteGVK)
	route.SetName(e.name)
	route.SetNamespace(e.namespace)
	route.SetLabels(labels(e))
	scaled := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{
			"scaleTargetRef":  map[string]any{"name": e.name},
			"minReplicaCount": int64(0),
			"maxReplicaCount": int64(o.maxReplicas),
			"cooldownPeriod":  int64(o.idle / time.Second),
			"triggers": []any{
				trigger("external-push", map[string]any{
					"scalerAddress":    fmt.Sprintf("keda-add-ons-http-external-scaler.%s:%d", o.kedaNamespace, kedaScalerPort),
					"interceptorRoute": e.name,
				}),
				// Queued and running asynchronous runs, one replica per concurrency slot.
				trigger("metrics-api", map[string]any{
					"url":           fmt.Sprintf("%s/v1/runs/%s/%s", o.queueURL, e.namespace, e.name),
					"valueLocation": runCountKey,
					"targetValue":   strconv.Itoa(e.gate.Concurrency),
					"format":        "json",
				}),
			},
		},
	}}
	scaled.SetGroupVersionKind(scaledObjectGVK)
	scaled.SetName(e.name)
	scaled.SetNamespace(e.namespace)
	scaled.SetLabels(labels(e))
	return []client.Object{svc, slice, pods, route, scaled}
}

func trigger(kind string, metadata map[string]any) map[string]any {
	return map[string]any{"type": kind, "metadata": metadata}
}

// interceptorOf is the interceptor Pods' selector when the named agent runs in mode OnDemand, else nil.
func interceptorOf(ctx context.Context, r client.Reader, namespace, agent, kedaNamespace string) (map[string]string, error) {
	var a crewkubev1alpha1.Agent
	if agent == "" {
		return nil, nil
	}
	if err := r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: agent}, &a); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	if _ = applyProfile(ctx, r, &a); !isOnDemand(&a) {
		return nil, nil
	}
	var svc corev1.Service
	if err := r.Get(ctx, client.ObjectKey{Namespace: kedaNamespace, Name: interceptorService}, &svc); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	return svc.Spec.Selector, nil
}

// removeOnDemand deletes what OnDemand mode added, once an agent runs as a Deployment again.
func (r *AgentReconciler) removeOnDemand(ctx context.Context, a *crewkubev1alpha1.Agent) error {
	pods, slice := &corev1.Service{}, &discoveryv1.EndpointSlice{}
	pods.Namespace, pods.Name = a.Namespace, podsServiceName(a.Name)
	slice.Namespace, slice.Name = a.Namespace, a.Name+"-interceptor"
	objs := make([]client.Object, 0, 4)
	objs = append(objs, pods, slice)
	for _, gvk := range []schema.GroupVersionKind{scaledObjectGVK, interceptorRouteGVK} {
		u := &unstructured.Unstructured{}
		u.SetGroupVersionKind(gvk)
		u.SetNamespace(a.Namespace)
		u.SetName(a.Name)
		objs = append(objs, u)
	}
	for _, o := range objs {
		existing := o.DeepCopyObject().(client.Object)
		err := r.Get(ctx, client.ObjectKeyFromObject(o), existing)
		if apierrors.IsNotFound(err) || meta.IsNoMatchError(err) {
			continue
		}
		if err != nil {
			return err
		}
		if metav1.IsControlledBy(existing, a) {
			if err := r.Delete(ctx, existing); client.IgnoreNotFound(err) != nil {
				return err
			}
		}
	}
	return nil
}

// onDemandAgents maps the interceptor's EndpointSlices to every OnDemand Agent, whose EndpointSlices mirror them.
func (r *AgentReconciler) onDemandAgents(ctx context.Context, o client.Object) []reconcile.Request {
	if o.GetNamespace() != r.KEDANamespace || o.GetLabels()[discoveryv1.LabelServiceName] != interceptorService {
		return nil
	}
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents); err != nil {
		return nil
	}
	withProfiles(ctx, r.Client, agents.Items)
	var reqs []reconcile.Request
	for i := range agents.Items {
		if isOnDemand(&agents.Items[i]) {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&agents.Items[i])})
		}
	}
	return reqs
}

// RunCountServer serves RunCounts on every operator replica, leader or not, so KEDA reads it from any.
type RunCountServer struct {
	Addr   string
	Reader client.Reader
	// APIReader reads a PostgreSQL run store's Secret uncached.
	APIReader client.Reader
}

// NeedLeaderElection is false: the counts come from the cache, which every replica has.
func (s *RunCountServer) NeedLeaderElection() bool { return false }

// Start serves until ctx ends.
func (s *RunCountServer) Start(ctx context.Context) error {
	srv := &http.Server{Addr: s.Addr, Handler: RunCounts(s.Reader, s.APIReader), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// runCountKey is the field of the run count answer that KEDA reads.
const runCountKey = "runs"

// RunCounts serves KEDA's metrics-api trigger: GET /v1/runs/{namespace}/{agent} answers {"runs": n}, the
// agent's queued and running runs: AgentRuns, or rows of the namespace's PostgreSQL run store, read with
// the store's credential. It shows counts only, never a run's content.
// shortcut: no authentication (KEDA's metrics-api would need a token Secret per namespace); add authModes if counts become sensitive.
func RunCounts(c, apiReader client.Reader) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/runs/{namespace}/{agent}", func(w http.ResponseWriter, req *http.Request) {
		store, claimed, err := stateStore(req.Context(), c, req.PathValue("namespace"), crewkubev1alpha1.PurposeRuns)
		if err == nil && claimed {
			n := 0
			if store == nil {
				err = errors.New("the run store is not ready")
			} else {
				n, err = postgresRunCount(req.Context(), apiReader, store, req.PathValue("agent"))
			}
			if err != nil {
				protocol.WriteProblem(w, http.StatusServiceUnavailable, protocol.Internal, "the runs could not be counted")
				return
			}
			protocol.WriteJSON(w, http.StatusOK, map[string]int{runCountKey: n})
			return
		}
		var runs crewkubev1alpha1.AgentRunList
		if err := c.List(req.Context(), &runs, client.InNamespace(req.PathValue("namespace")),
			client.MatchingLabels{crewkubev1alpha1.RunLabelAgent: req.PathValue("agent")}); err != nil {
			protocol.WriteProblem(w, http.StatusInternalServerError, protocol.Internal, "the runs could not be listed")
			return
		}
		n := 0
		for _, run := range runs.Items {
			if !crewkubev1alpha1.RunPhase(run.Labels[gate.RunLabelPhase]).Finished() {
				n++
			}
		}
		protocol.WriteJSON(w, http.StatusOK, map[string]int{runCountKey: n})
	})
	return mux
}

// postgresRunCount counts the agent's queued and running runs in the store; no table yet means no run.
// shortcut: connects per request (KEDA asks every polling interval per agent); keep a pool per store when
// many OnDemand agents share one.
func postgresRunCount(ctx context.Context, apiReader client.Reader, s *crewkubev1alpha1.StateStore, agent string) (int, error) {
	conn, err := connectRunStore(ctx, apiReader, s)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	var n int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM runs WHERE agent = $1 AND phase IN ('Accepted', 'Running')`, agent).Scan(&n)
	if noTable(err) {
		return 0, nil
	}
	return n, err
}

// connectRunStore connects to the namespace's schema in a PostgreSQL store with the store's credential,
// read uncached.
func connectRunStore(ctx context.Context, apiReader client.Reader, s *crewkubev1alpha1.StateStore) (*pgx.Conn, error) {
	var secret corev1.Secret
	ref := s.Spec.CredentialRef
	if err := apiReader.Get(ctx, types.NamespacedName{Namespace: s.Namespace, Name: ref.Name}, &secret); err != nil {
		return nil, err
	}
	cfg, err := pgx.ParseConfig(s.Spec.URL)
	if err != nil {
		return nil, err
	}
	cfg.User, cfg.Password, cfg.ConnectTimeout = s.Spec.Username, string(secret.Data[ref.Key]), 5*time.Second
	cfg.RuntimeParams["search_path"] = gate.PostgresSchema(s.Namespace)
	return pgx.ConnectConfig(ctx, cfg)
}

// noTable reports an undefined table: no gate has created the runs table yet, so there is no run.
func noTable(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pgErr.Code == "42P01"
}
