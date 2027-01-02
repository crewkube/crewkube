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
	"slices"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	eventsv1 "k8s.io/api/events/v1"
	networkingv1 "k8s.io/api/networking/v1"
	nodev1 "k8s.io/api/node/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
)

// Condition types and the field manager (0001 §8).
const (
	condResolvedRefs  = "ResolvedRefs"
	condWorkloadReady = "WorkloadReady"
	condReady         = "Ready"
	fieldManager      = "crewkube-operator"
)

// AgentReconciler turns an Agent into its workload: ConfigMap, ServiceAccount, Deployment, Service, NetworkPolicies.
type AgentReconciler struct {
	client.Client
	Scheme            *runtime.Scheme
	GateImage         string
	RunnerImage       string
	MetricsNamespaces []string
	// OTLPEndpoint is the collector's OTLP/HTTP base URL for every agent's traces; empty exports none.
	OTLPEndpoint string
	// CostCurrency names the one currency of every price and cost amount (0001 §6.4), for audit lines.
	CostCurrency string
	// UserIssuers, when the cluster trusts issuers of user tokens, writes their keys to agent namespaces.
	UserIssuers *UserIssuers
	// KEDANamespace holds KEDA and its HTTP add-on; QueueURL is the operator's run-count endpoint for
	// KEDA's metrics-api trigger (mode OnDemand).
	KEDANamespace, QueueURL string

	tokenReview tokenReviewSubjects
}

// +kubebuilder:rbac:groups=crewkube.com,resources=agents,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=agents/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=crewkube.com,resources=agents/finalizers,verbs=update
// +kubebuilder:rbac:groups=crewkube.com,resources=modelproviders,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=skills,verbs=get;list;watch
// +kubebuilder:rbac:groups="",resources=configmaps;serviceaccounts;services,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=apps,resources=replicasets,verbs=get;list;watch
// +kubebuilder:rbac:groups=apps,resources=controllerrevisions,verbs=get;list;watch;create;update;delete
// +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=get;list;watch;create
// +kubebuilder:rbac:groups=policy,resources=poddisruptionbudgets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=discovery.k8s.io,resources=endpointslices,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=keda.sh,resources=scaledobjects,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=http.keda.sh,resources=interceptorroutes,verbs=get;list;watch;create;update;patch;delete

// Reconcile resolves, renders, and applies one Agent and reports its conditions.
func (r *AgentReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	// Before the Agent is read: a deleted Agent's reconcile removes its ServiceAccount from the binding.
	if err := r.tokenReview.sync(ctx, r.Client); err != nil {
		logf.FromContext(ctx).Error(err, "Cannot update the TokenReview binding", "binding", tokenReviewBinding)
	}
	var a crewkubev1beta1.Agent
	if err := r.Get(ctx, req.NamespacedName, &a); err != nil {
		if apierrors.IsNotFound(err) {
			observeCompliance(req.NamespacedName, false, false)
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}
	status := a.Status.DeepCopy()
	status.ObservedGeneration = a.Generation
	status.Endpoint = fmt.Sprintf("http://%s.%s.svc", a.Name, a.Namespace)
	set := func(t string, ok bool, reason, msg string) {
		s := metav1.ConditionFalse
		if ok {
			s = metav1.ConditionTrue
		}
		meta.SetStatusCondition(&status.Conditions, metav1.Condition{
			Type: t, Status: s, Reason: reason, Message: msg, ObservedGeneration: a.Generation,
		})
	}

	e, err := r.resolve(ctx, &a)
	if invalid, ok := errors.AsType[*invalidSpec](err); ok {
		// Not applied: a new agent waits, a running one keeps its last configuration (0001 §8, step 5).
		set(condResolvedRefs, false, invalid.reason, invalid.message)
		ready, serving, reason, msg := r.workloadReady(ctx, &a)
		set(condWorkloadReady, ready, reason, msg)
		if serving {
			set(condReady, true, "LastConfiguration", "serving the last valid configuration; the current spec is not applied: "+invalid.message)
		} else {
			set(condReady, false, invalid.reason, invalid.message)
		}
		return ctrl.Result{}, r.writeStatus(ctx, &a, status)
	}
	if err != nil {
		return ctrl.Result{}, err
	}
	set(condResolvedRefs, true, "Resolved", "the spec and its references are valid")
	if held, err := r.holdRollout(ctx, &a, e, status, set); err != nil {
		return ctrl.Result{}, err
	} else if held {
		return ctrl.Result{}, r.writeStatus(ctx, &a, status)
	}

	c, err := r.cluster(ctx)
	if err != nil {
		return ctrl.Result{}, err
	}
	if e.egress, err = egressPeers(ctx, r.Client, a.Namespace, r.KEDANamespace, destinations(e, c.otlpEndpoint)); err != nil {
		return ctrl.Result{}, err
	}
	if r.UserIssuers != nil {
		if err := r.UserIssuers.Apply(ctx, a.Namespace); err != nil {
			return ctrl.Result{}, err
		}
	}
	objs, err := render(e, c)
	if err != nil {
		return ctrl.Result{}, err
	}
	for _, o := range objs {
		if err := r.apply(ctx, &a, o); err != nil {
			if conflict, ok := errors.AsType[*ownershipConflict](err); ok {
				set(condReady, false, "OwnershipConflict", conflict.Error())
				return ctrl.Result{}, r.writeStatus(ctx, &a, status)
			}
			return ctrl.Result{}, err
		}
	}
	if err := r.removeOtherModes(ctx, &a, e); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.publishCatalog(ctx, &a, e); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.removeDisruptionBudget(ctx, &a, e); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.removeOldConfigMaps(ctx, &a, e.digest); err != nil {
		return ctrl.Result{}, err
	}
	if status.Revision, err = r.recordRevision(ctx, &a, e); err != nil {
		return ctrl.Result{}, err
	}
	status.ConfigDigest = e.digest
	if status.Images, err = r.observedImages(ctx, &a, e.digest); err != nil {
		return ctrl.Result{}, err
	}

	ready, serving, reason, msg := r.workloadReady(ctx, &a)
	set(condWorkloadReady, ready, reason, msg)
	switch {
	case e.policy.file.Suspended != "":
		set(condReady, false, reasonPolicyViolation, "suspended, every call is refused: "+e.policy.file.Suspended)
	case e.callerCount == 0:
		set(condReady, false, "NoAllowedCallers", "deployed, but no interface has an allowed caller")
	case !serving:
		set(condReady, false, reason, msg)
	default:
		set(condReady, true, "Ready", "the agent accepts calls")
	}

	// Degraded only informs: it never changes readiness or traffic (0001 §8).
	failing, recheck, err := r.failingDependencies(ctx, &a, e.digest, time.Now())
	if err != nil {
		return ctrl.Result{}, err
	}
	if len(failing) > 0 {
		set(condDegraded, true, "DependencyFailing", strings.Join(failing, "; "))
	} else {
		set(condDegraded, false, "Healthy", "no dependency failed in the last five minutes")
	}
	return ctrl.Result{RequeueAfter: recheck}, r.writeStatus(ctx, &a, status)
}

func (r *AgentReconciler) writeStatus(ctx context.Context, a *crewkubev1beta1.Agent, status *crewkubev1beta1.AgentStatus) error {
	var evaluations crewkubev1beta1.AgentEvaluationList
	if err := r.List(ctx, &evaluations, client.InNamespace(a.Namespace)); err != nil {
		return err
	}
	status.Evaluations = nil
	for _, ev := range evaluations.Items {
		if ev.Spec.Target.Agent == a.Name {
			status.Evaluations = append(status.Evaluations, crewkubev1beta1.AgentEvaluationResult{Name: ev.Name,
				Revision: ev.Status.Revision, Phase: ev.Status.Phase})
		}
	}
	a.Status = *status
	return r.Status().Update(ctx, a)
}

// resolve finds the agent's ModelProvider and builds the effective configuration.
// It first fills in the Agent's profile, in memory.
func (r *AgentReconciler) resolve(ctx context.Context, a *crewkubev1beta1.Agent) (*effective, error) {
	if err := applyProfile(ctx, r.Client, a); err != nil {
		return nil, err
	}
	var p crewkubev1beta1.ModelProvider
	err := r.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: a.Spec.Model.Provider}, &p)
	if apierrors.IsNotFound(err) {
		return nil, &invalidSpec{"ModelProviderNotFound", fmt.Sprintf("ModelProvider %s does not exist in namespace %s", a.Spec.Model.Provider, a.Namespace)}
	}
	if err != nil {
		return nil, err
	}
	// The provider is ready once its Secret is usable and, for one behind the model gateway, the gateway serves.
	if c := meta.FindStatusCondition(p.Status.Conditions, condReady); c == nil || c.ObservedGeneration != p.Generation ||
		c.Status != metav1.ConditionTrue {
		msg := fmt.Sprintf("ModelProvider %s is not ready yet", p.Name)
		if c != nil && c.Status == metav1.ConditionFalse {
			msg = fmt.Sprintf("ModelProvider %s is not ready: %s", p.Name, c.Message)
		}
		return nil, &invalidSpec{"ModelProviderNotReady", msg}
	}
	skills := map[string]*crewkubev1beta1.Skill{}
	for _, ref := range a.Spec.Skills {
		var sk crewkubev1beta1.Skill
		err := r.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: ref.Name}, &sk)
		if apierrors.IsNotFound(err) {
			continue // effectiveConfig reports it
		}
		if err != nil {
			return nil, err
		}
		skills[ref.Name] = &sk
	}
	refs := &references{skills: skills, issuers: r.UserIssuers.names()}
	if refs.policies, err = policiesFor(ctx, r.Client, a); err != nil {
		return nil, err
	}
	if callsByLabel(&a.Spec) {
		var list crewkubev1beta1.AgentList
		if err := r.List(ctx, &list, client.InNamespace(a.Namespace)); err != nil {
			return nil, err
		}
		refs.namespaceAgents = list.Items
	}
	if err := r.resolveTargets(ctx, a, refs); err != nil {
		return nil, err
	}
	if needsSessions(a) {
		if refs.sessionStore, err = sessionStore(ctx, r.Client, a.Namespace); err != nil {
			return nil, err
		}
	}
	if refs.runStore, refs.runsClaimed, err = stateStore(ctx, r.Client, a.Namespace, crewkubev1beta1.PurposeRuns); err != nil {
		return nil, err
	}
	refs.artifactStore, refs.artifactsClaimed, err = stateStore(ctx, r.Client, a.Namespace, crewkubev1beta1.PurposeArtifacts)
	if err != nil {
		return nil, err
	}
	if err := resolveMemories(ctx, r.Client, a, refs); err != nil {
		return nil, err
	}
	resolved, err := withContracts(ctx, r.Client, a)
	if err != nil {
		return nil, err
	}
	e, err := effectiveConfig(resolved, &p, refs, r.RunnerImage)
	if err != nil {
		return nil, err
	}
	e.gate.Currency = r.CostCurrency
	e.policy = e.evaluatePolicies(a, refs.policies, refs)
	if e.onDemand != nil {
		if err := r.resolveOnDemand(ctx, e); err != nil {
			return nil, err
		}
	}
	if err := r.resolveRuntimeClass(ctx, e); err != nil {
		return nil, err
	}
	prev, err := r.appliedConfig(ctx, a)
	if err != nil {
		return nil, err
	}
	if prev != nil {
		if why := breakingChange(prev, &e.agent); why != "" {
			return nil, &invalidSpec{reasonIncompatible, why}
		}
	}
	return e, nil
}

// cluster finds the API server's addresses for the egress policy.
func (r *AgentReconciler) cluster(ctx context.Context) (cluster, error) {
	c, err := discoverCluster(ctx, r.Client, r.GateImage, r.MetricsNamespaces)
	c.otlpEndpoint = r.OTLPEndpoint
	c.userIssuers = r.UserIssuers != nil
	return c, err
}

func discoverCluster(ctx context.Context, r client.Reader, gateImage string, metricsNamespaces []string) (cluster, error) {
	c := cluster{gateImage: gateImage, metricsNamespaces: metricsNamespaces}
	var svc corev1.Service
	if err := r.Get(ctx, types.NamespacedName{Namespace: "default", Name: "kubernetes"}, &svc); err != nil {
		return c, err
	}
	for _, p := range svc.Spec.Ports {
		c.apiServer = append(c.apiServer, apiAddress{ip: svc.Spec.ClusterIP, port: p.Port})
	}
	var endpointSlices discoveryv1.EndpointSliceList
	if err := r.List(ctx, &endpointSlices, client.InNamespace("default"),
		client.MatchingLabels{discoveryv1.LabelServiceName: "kubernetes"}); err != nil {
		return c, err
	}
	for _, s := range endpointSlices.Items {
		for _, ep := range s.Endpoints {
			for _, ip := range ep.Addresses {
				for _, p := range s.Ports {
					if p.Port != nil {
						c.apiServer = append(c.apiServer, apiAddress{ip: ip, port: *p.Port})
					}
				}
			}
		}
	}
	return c, nil
}

type ownershipConflict struct{ kind, name, owner string }

func (e *ownershipConflict) Error() string {
	return fmt.Sprintf("%s %s exists and is not owned by this %s; remove or rename it", e.kind, e.name, e.owner)
}

// apply server-side applies one generated object, owned by the Agent.
func (r *AgentReconciler) apply(ctx context.Context, a *crewkubev1beta1.Agent, o client.Object) error {
	return applyOwned(ctx, r.Client, a, "Agent", o)
}

// applyOwned server-side applies one generated object, controlled by owner. It never adopts an object it does not own.
func applyOwned(ctx context.Context, c client.Client, owner client.Object, ownerKind string, o client.Object) error {
	gvk := o.GetObjectKind().GroupVersionKind()
	existing := &unstructured.Unstructured{}
	existing.SetGroupVersionKind(gvk)
	err := c.Get(ctx, client.ObjectKeyFromObject(o), existing)
	switch {
	case err == nil && !metav1.IsControlledBy(existing, owner):
		return &ownershipConflict{kind: gvk.Kind, name: o.GetName(), owner: ownerKind}
	case err != nil && !apierrors.IsNotFound(err):
		return err
	}
	if err := controllerutil.SetControllerReference(owner, o, c.Scheme()); err != nil {
		return err
	}
	return applyObject(ctx, c, o)
}

// applyObject server-side applies a generated object as the operator.
func applyObject(ctx context.Context, c client.Client, o client.Object) error {
	gvk, err := apiutil.GVKForObject(o, c.Scheme())
	if err != nil {
		return err
	}
	obj, err := toUnstructured(o)
	if err != nil {
		return err
	}
	obj.SetGroupVersionKind(gvk)
	return c.Apply(ctx, client.ApplyConfigurationFromUnstructured(obj), client.FieldOwner(fieldManager), client.ForceOwnership)
}

// toUnstructured converts an object for server-side apply, without status and creation time.
func toUnstructured(o client.Object) (*unstructured.Unstructured, error) {
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
	if err != nil {
		return nil, err
	}
	obj := &unstructured.Unstructured{Object: u}
	unstructured.RemoveNestedField(obj.Object, "status")
	unstructured.RemoveNestedField(obj.Object, "metadata", "creationTimestamp")
	return obj, nil
}

// removeOldConfigMaps deletes configuration ConfigMaps that neither the current configuration
// nor any ReplicaSet with Pods still uses (0001 §8: retained while a workload revision references it).
func (r *AgentReconciler) removeOldConfigMaps(ctx context.Context, a *crewkubev1beta1.Agent, current string) error {
	inUse := map[string]bool{current: true}
	var rsList appsv1.ReplicaSetList
	if err := r.List(ctx, &rsList, client.InNamespace(a.Namespace), client.MatchingLabels{labelAgent: a.Name}); err != nil {
		return err
	}
	for _, rs := range rsList.Items {
		if (rs.Spec.Replicas != nil && *rs.Spec.Replicas > 0) || rs.Status.Replicas > 0 {
			inUse[rs.Spec.Template.Annotations[annotationDigest]] = true
		}
	}
	var cms corev1.ConfigMapList
	if err := r.List(ctx, &cms, client.InNamespace(a.Namespace),
		client.MatchingLabels{labelAgent: a.Name, labelConfig: "true"}); err != nil {
		return err
	}
	for i := range cms.Items {
		cm := &cms.Items[i]
		digest := cm.Name[len(a.Name)+1:]
		if !inUse[digest] && metav1.IsControlledBy(cm, a) {
			if err := r.Delete(ctx, cm); client.IgnoreNotFound(err) != nil {
				return err
			}
		}
	}
	return nil
}

// removeDisruptionBudget deletes the agent's PodDisruptionBudget once it runs a single replica,
// where a budget would block node drains (0001 §8: only when replicas > 1).
func (r *AgentReconciler) removeDisruptionBudget(ctx context.Context, a *crewkubev1beta1.Agent, e *effective) error {
	if e.replicas > 1 {
		return nil
	}
	var pdb policyv1.PodDisruptionBudget
	err := r.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: a.Name}, &pdb)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !metav1.IsControlledBy(&pdb, a) {
		return nil
	}
	return client.IgnoreNotFound(r.Delete(ctx, &pdb))
}

// workloadReady reports whether the Deployment has rolled out and all replicas are available,
// and whether it serves calls: during a rollout the available replicas, old or new, keep serving.
func (r *AgentReconciler) workloadReady(ctx context.Context, a *crewkubev1beta1.Agent) (ready, serving bool, reason, msg string) {
	var d appsv1.Deployment
	if err := r.Get(ctx, types.NamespacedName{Namespace: a.Namespace, Name: a.Name}, &d); err != nil {
		return false, false, "NoWorkload", "the Deployment does not exist yet"
	}
	want := int32(1)
	if d.Spec.Replicas != nil {
		want = *d.Spec.Replicas
	}
	s := d.Status
	if want == 0 && isOnDemand(a) && s.Replicas == 0 {
		return true, true, "ScaledToZero", "no replica runs; the next call or queued run starts one"
	}
	if s.ObservedGeneration < d.Generation || s.UpdatedReplicas < want || s.AvailableReplicas < want || s.Replicas > want {
		return false, s.AvailableReplicas > 0, "RollingOut", fmt.Sprintf("%d of %d replicas updated and available", min(s.UpdatedReplicas, s.AvailableReplicas), want)
	}
	return true, true, "Available", fmt.Sprintf("%d replicas available", want)
}

// SetupWithManager watches Agents, the objects they own, and the ModelProviders they name.
func (r *AgentReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1beta1.Agent{}).
		Owns(&appsv1.Deployment{}).
		Owns(&corev1.Service{}).
		Owns(&corev1.ServiceAccount{}).
		Owns(&corev1.ConfigMap{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Owns(&policyv1.PodDisruptionBudget{}).
		Owns(&rbacv1.Role{}).
		Owns(&rbacv1.RoleBinding{}).
		Watches(&eventsv1.Event{}, handler.EnqueueRequestsFromMapFunc(agentOfEvent)).
		Watches(&crewkubev1beta1.ModelProvider{}, handler.EnqueueRequestsFromMapFunc(r.agentsUsing)).
		Watches(&crewkubev1beta1.Skill{}, handler.EnqueueRequestsFromMapFunc(r.agentsUsingSkill)).
		Watches(&crewkubev1beta1.Agent{}, handler.EnqueueRequestsFromMapFunc(r.agentsCalling)).
		Watches(&corev1.Service{}, handler.EnqueueRequestsFromMapFunc(r.agentsCalling)).
		Watches(&crewkubev1beta1.ToolProvider{}, handler.EnqueueRequestsFromMapFunc(r.agentsCalling)).
		Watches(&crewkubev1beta1.StateStore{}, handler.EnqueueRequestsFromMapFunc(r.agentsOfNamespace)).
		Watches(&crewkubev1beta1.AgentPolicy{}, handler.EnqueueRequestsFromMapFunc(r.agentsOfNamespace)).
		Watches(&crewkubev1beta1.AgentProfile{}, handler.EnqueueRequestsFromMapFunc(r.agentsNamingProfile)).
		Watches(&crewkubev1beta1.AgentMemory{}, handler.EnqueueRequestsFromMapFunc(r.agentsUsingMemory)).
		Watches(&crewkubev1beta1.AgentKnowledge{}, handler.EnqueueRequestsFromMapFunc(r.agentsUsingKnowledge)).
		Watches(&discoveryv1.EndpointSlice{}, handler.EnqueueRequestsFromMapFunc(r.onDemandAgents)).
		Watches(&nodev1.RuntimeClass{}, handler.EnqueueRequestsFromMapFunc(r.agentsWithRuntimeClass)).
		Watches(&crewkubev1beta1.InterfaceContract{}, handler.EnqueueRequestsFromMapFunc(r.agentsOfNamespace)).
		Watches(&crewkubev1beta1.AgentEvaluation{}, handler.EnqueueRequestsFromMapFunc(evaluatedAgent)).
		Named("agent").
		Complete(r)
}

// evaluatedAgent maps an AgentEvaluation to its target, whose status lists it.
func evaluatedAgent(_ context.Context, o client.Object) []reconcile.Request {
	ev, ok := o.(*crewkubev1beta1.AgentEvaluation)
	if !ok {
		return nil
	}
	return []reconcile.Request{{Namespace: ev.Namespace, Name: ev.Spec.Target.Agent}}
}

// agentsUsingSkill maps a Skill to the Agents of its namespace that name it.
func (r *AgentReconciler) agentsUsingSkill(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1beta1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(o.GetNamespace())); err != nil {
		logf.FromContext(ctx).Error(err, "listing agents for a Skill")
		return nil
	}
	var reqs []reconcile.Request
	for _, a := range agents.Items {
		if slices.ContainsFunc(a.Spec.Skills, func(ref crewkubev1beta1.SkillRef) bool { return ref.Name == o.GetName() }) {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&a)})
		}
	}
	return reqs
}

// agentsUsing maps a ModelProvider to the Agents of its namespace that name it, so files apply in any order.
func (r *AgentReconciler) agentsUsing(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1beta1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(o.GetNamespace())); err != nil {
		logf.FromContext(ctx).Error(err, "listing agents for a ModelProvider")
		return nil
	}
	withProfiles(ctx, r.Client, agents.Items)
	var reqs []reconcile.Request
	for _, a := range agents.Items {
		if a.Spec.Model.Provider == o.GetName() || len(a.Spec.Memory)+len(a.Spec.Knowledge) > 0 { // they may embed with it
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&a)})
		}
	}
	return reqs
}
