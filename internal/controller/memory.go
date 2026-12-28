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
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

// Memory defaults (0001 §6.9).
const (
	defaultMemoryTTL        = 90 * 24 * time.Hour
	defaultMemoryMaxRecords = 1000
	memoryStoreFile         = "memorystore-password"
)

// resolveMemories reads the AgentMemories an Agent names and the namespace's ready memory store.
func resolveMemories(ctx context.Context, c client.Reader, a *crewkubev1alpha1.Agent, refs *references) error {
	if len(a.Spec.Memory)+len(a.Spec.Knowledge) == 0 {
		return nil
	}
	refs.memories = map[string]*crewkubev1alpha1.AgentMemory{}
	refs.knowledge = map[string]*crewkubev1alpha1.AgentKnowledge{}
	refs.embedders = map[string]*crewkubev1alpha1.ModelProvider{}
	embedder := func(e *crewkubev1alpha1.MemoryEmbedding) error {
		if e == nil {
			return nil
		}
		var p crewkubev1alpha1.ModelProvider
		if err := c.Get(ctx, client.ObjectKey{Namespace: a.Namespace, Name: e.Provider}, &p); err == nil {
			refs.embedders[e.Provider] = &p
		} else if client.IgnoreNotFound(err) != nil {
			return err
		}
		return nil
	}
	for _, ref := range a.Spec.Knowledge {
		var k crewkubev1alpha1.AgentKnowledge
		if err := c.Get(ctx, client.ObjectKey{Namespace: a.Namespace, Name: ref.Name}, &k); err != nil {
			if client.IgnoreNotFound(err) != nil {
				return err
			}
			continue
		}
		refs.knowledge[ref.Name] = &k
		if err := embedder(k.Spec.Embedding); err != nil {
			return err
		}
	}
	for _, ref := range a.Spec.Memory {
		var m crewkubev1alpha1.AgentMemory
		if err := c.Get(ctx, client.ObjectKey{Namespace: a.Namespace, Name: ref.Name}, &m); err != nil {
			if client.IgnoreNotFound(err) != nil {
				return err
			}
			continue
		}
		refs.memories[ref.Name] = &m
		if err := embedder(m.Spec.Embedding); err != nil {
			return err
		}
	}
	var err error
	refs.memoryStore, _, err = stateStore(ctx, c, a.Namespace, crewkubev1alpha1.PurposeMemory)
	return err
}

// grantedMode is the highest mode the memory's access grants the Agent, or "" for none.
func grantedMode(m *crewkubev1alpha1.AgentMemory, a *crewkubev1alpha1.Agent) crewkubev1alpha1.MemoryMode {
	var mode crewkubev1alpha1.MemoryMode
	for _, acc := range m.Spec.Access {
		if selects(&acc.AgentSelector, a.Labels) && mode != crewkubev1alpha1.MemoryReadWrite {
			mode = acc.Mode
		}
	}
	return mode
}

// addMemories gives the gate the Agent's memories with the lower of both modes. A memory that is missing
// or grants the Agent nothing (MemoryAccessDenied), or no ready store (MemoryStoreUnavailable), holds
// the Agent back.
func (e *effective) addMemories(a *crewkubev1alpha1.Agent, refs *references) error {
	if len(a.Spec.Memory)+len(a.Spec.Knowledge) == 0 {
		return nil
	}
	for _, ref := range a.Spec.Memory {
		m := refs.memories[ref.Name]
		if m == nil || grantedMode(m, a) == "" {
			return &invalidSpec{"MemoryAccessDenied", "AgentMemory " + ref.Name + " does not exist or grants the agent no access"}
		}
		if err := toolClash(a, ref.Name, "memory"); err != nil {
			return err
		}
		ttl, maxRecords := defaultMemoryTTL, defaultMemoryMaxRecords
		if r := m.Spec.Retention; r != nil {
			if r.TTL != nil {
				ttl = r.TTL.Duration
			}
			if r.MaxRecordsPerPartition != nil {
				maxRecords = int(*r.MaxRecordsPerPartition)
			}
		}
		partition := m.Spec.Partition
		if partition == "" {
			partition = crewkubev1alpha1.PartitionUser
		}
		embedding, err := embeddingOf(m.Spec.Embedding, "AgentMemory "+m.Name, a, refs)
		if err != nil {
			return err
		}
		capacity := 0
		if m.Spec.MaxRecords != nil {
			capacity = int(*m.Spec.MaxRecords)
		}
		e.gate.Memories = append(e.gate.Memories, gate.Memory{Name: m.Name, Description: m.Spec.Description,
			Partition: string(partition), TTLSeconds: int(ttl / time.Second), MaxRecords: maxRecords, Guardrails: m.Spec.Guardrails,
			Capacity: capacity, MinScore: minScore(m.Spec.MinScore),
			Write:     ref.Mode == crewkubev1alpha1.MemoryReadWrite && grantedMode(m, a) == crewkubev1alpha1.MemoryReadWrite,
			Embedding: embedding})
	}
	if err := e.addKnowledge(a, refs); err != nil {
		return err
	}
	store := refs.memoryStore
	if store == nil {
		return &invalidSpec{"MemoryStoreUnavailable", "the agent uses a memory or knowledge, and no ready StateStore in namespace " +
			a.Namespace + " serves memory"}
	}
	if !store.Status.VectorSearch && len(e.embeddings()) > 0 {
		return &invalidSpec{"StoreUnsuitable", "the agent uses vector search, and StateStore " + store.Name +
			" cannot hold vectors: on PostgreSQL the database owner installs the pgvector extension (vector) the role may use"}
	}
	file := memoryStoreFile
	for f, s := range map[string]*gate.StoreConfig{sessionStoreFile: e.gate.SessionStore, runStoreFile: e.gate.RunStore} {
		if s != nil && s.URL == store.Spec.URL && s.Username == store.Spec.Username {
			file = f // the same store and credential: one mounted password
		}
	}
	ref := store.Spec.CredentialRef
	e.toolSecrets[file] = corev1.SecretKeySelector{Name: ref.Name, Key: ref.Key}
	e.gate.MemoryStore = &gate.StoreConfig{URL: store.Spec.URL, Username: store.Spec.Username,
		PasswordFile: serviceAccountDir + file}
	return nil
}

// toolClash refuses a declared tool whose name starts with a memory's or knowledge's name and an
// underscore, the prefix of the tools the gate serves for it. Checked here, not in CEL: a rule over
// tools × memories exceeds the API server's cost budget.
func toolClash(a *crewkubev1alpha1.Agent, name, kind string) error {
	for _, t := range a.Spec.Tools {
		if strings.HasPrefix(t.Name, name+"_") {
			return &invalidSpec{reasonInvalidTool, "tool " + t.Name + " starts with " + name + "_, which " + kind + " " +
				name + "'s tools use"}
		}
	}
	return nil
}

// embeddings are the embedding models of the Agent's vector memories and knowledge.
func (e *effective) embeddings() []*gate.Embedding {
	var out []*gate.Embedding
	for _, m := range e.gate.Memories {
		if m.Embedding != nil {
			out = append(out, m.Embedding)
		}
	}
	for _, k := range e.gate.Knowledge {
		if k.Embedding != nil {
			out = append(out, k.Embedding)
		}
	}
	return out
}

// embeddingOf is how the gate reaches a vector memory's or knowledge's embedding model (of owner, such
// as "AgentMemory notes"): like the agent's own model, directly or through the namespace's model
// gateway. The provider must admit the Agent and speak the OpenAI embeddings API.
func embeddingOf(spec *crewkubev1alpha1.MemoryEmbedding, owner string, a *crewkubev1alpha1.Agent, refs *references) (*gate.Embedding, error) {
	if spec == nil {
		return nil, nil
	}
	p := refs.embedders[spec.Provider]
	if p == nil {
		return nil, &invalidSpec{"ModelProviderNotFound", fmt.Sprintf("ModelProvider %s of %s does not exist in namespace %s",
			spec.Provider, owner, a.Namespace)}
	}
	if p.Spec.Type != crewkubev1alpha1.ProviderOpenAI && p.Spec.Type != crewkubev1alpha1.ProviderOpenAICompatible {
		return nil, &invalidSpec{"EmbeddingUnsupported", fmt.Sprintf("ModelProvider %s of %s has type %s; "+
			"embeddings need openai or openai-compatible", p.Name, owner, p.Spec.Type)}
	}
	if ok, err := gate.ProviderAdmits(p, a.Labels); err != nil || !ok {
		return nil, &invalidSpec{"ModelProviderAccessDenied", fmt.Sprintf("ModelProvider %s of %s does not admit the agent",
			p.Name, owner)}
	}
	e := &gate.Embedding{URL: providerURL(p), Model: spec.Model, Dimensions: int(spec.Dimensions), Pricing: modelPricing(p, spec.Model)}
	if viaGateway(p) {
		e.URL, e.TokenFile = gatewayURL(a.Namespace, p.Name), serviceAccountDir+gatewayTokenFile
	}
	return e, nil
}

// AgentMemoryReconciler reports how many Agents use each AgentMemory with access granted.
type AgentMemoryReconciler struct {
	client.Client
	// APIReader reads the store's Secret, which the operator does not cache.
	APIReader client.Reader
	Scheme    *runtime.Scheme
}

// +kubebuilder:rbac:groups=crewkube.com,resources=agentmemories,verbs=get;list;watch
// +kubebuilder:rbac:groups=crewkube.com,resources=agentmemories/status,verbs=get;update;patch

func (r *AgentMemoryReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var m crewkubev1alpha1.AgentMemory
	if err := r.Get(ctx, req.NamespacedName, &m); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(m.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	used := int32(0)
	for i := range agents.Items {
		a := &agents.Items[i]
		for _, ref := range a.Spec.Memory {
			if ref.Name == m.Name && grantedMode(&m, a) != "" {
				used++
			}
		}
	}
	records, again := countRecords(ctx, r.Client, cmpOr(r.APIReader, client.Reader(r.Client)), m.Namespace, "memory", m.Name,
		m.Status.Records, used)
	if m.Status.UsedBy == used && m.Status.ObservedGeneration == m.Generation && m.Status.Records == records {
		return ctrl.Result{RequeueAfter: again}, nil
	}
	m.Status.UsedBy, m.Status.ObservedGeneration, m.Status.Records = used, m.Generation, records
	return ctrl.Result{RequeueAfter: again}, r.Status().Update(ctx, &m)
}

// countRecords counts a memory's or knowledge's records in the namespace's ready store serving memory,
// for status.records, which locks the embedding (0001 §14.4 P8), and says when to count again: every
// storeCheckEvery, and every minute while a used one is still empty, as records may arrive any moment.
// Without a store that answers, it keeps the last count.
func countRecords(ctx context.Context, c, secrets client.Reader, namespace, kind, name string, last int64,
	used int32) (int64, time.Duration) {
	again := storeCheckEvery
	if last == 0 && used > 0 {
		again = time.Minute
	}
	store, _, err := stateStore(ctx, c, namespace, crewkubev1alpha1.PurposeMemory)
	if err != nil || store == nil {
		return last, again
	}
	ref := store.Spec.CredentialRef
	var secret corev1.Secret
	if err := secrets.Get(ctx, types.NamespacedName{Namespace: namespace, Name: ref.Name}, &secret); err != nil {
		return last, again
	}
	n, err := gate.CountRecords(ctx, store.Spec.URL, store.Spec.Username, string(secret.Data[ref.Key]), namespace, kind, name)
	if err != nil {
		logf.FromContext(ctx).Info("records not counted", "kind", kind, "name", name, "error", err.Error())
		return last, again
	}
	if n == 0 && used > 0 {
		again = time.Minute
	}
	return n, again
}

// cmpOr is the first of a and b that is not nil.
func cmpOr(a, b client.Reader) client.Reader {
	if a != nil {
		return a
	}
	return b
}

func (r *AgentMemoryReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&crewkubev1alpha1.AgentMemory{}).
		Watches(&crewkubev1alpha1.Agent{}, handler.EnqueueRequestsFromMapFunc(memoriesOfAgent)).
		Named("agentmemory").
		Complete(r)
}

// memoriesOfAgent maps an Agent to the memories it names.
func memoriesOfAgent(_ context.Context, o client.Object) []reconcile.Request {
	a, ok := o.(*crewkubev1alpha1.Agent)
	if !ok {
		return nil
	}
	var out []reconcile.Request
	for _, ref := range a.Spec.Memory {
		out = append(out, reconcile.Request{Namespace: a.Namespace, Name: ref.Name})
	}
	return out
}

// agentsUsingMemory maps an AgentMemory to the Agents of its namespace that name it.
func (r *AgentReconciler) agentsUsingMemory(ctx context.Context, o client.Object) []reconcile.Request {
	var agents crewkubev1alpha1.AgentList
	if err := r.List(ctx, &agents, client.InNamespace(o.GetNamespace())); err != nil {
		return nil
	}
	var out []reconcile.Request
	for _, a := range agents.Items {
		for _, ref := range a.Spec.Memory {
			if ref.Name == o.GetName() {
				out = append(out, reconcile.Request{Namespace: a.Namespace, Name: a.Name})
			}
		}
	}
	return out
}

// minScore is a memory's or knowledge's minScore, 0 without one.
func minScore(s *float64) float64 {
	if s == nil {
		return 0
	}
	return *s
}
