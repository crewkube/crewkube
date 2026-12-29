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

package v1beta1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// MemoryPartition is whose records a run sees.
// +kubebuilder:validation:Enum=user;caller
type MemoryPartition string

const (
	// PartitionUser keeps records per trusted user context (issuer and username).
	PartitionUser MemoryPartition = "user"
	// PartitionCaller keeps records per calling identity, in runs without a user context.
	PartitionCaller MemoryPartition = "caller"
)

// MemoryMode is what an agent may do with a memory.
// +kubebuilder:validation:Enum=read;readWrite
type MemoryMode string

const (
	MemoryRead      MemoryMode = "read"
	MemoryReadWrite MemoryMode = "readWrite"
)

// AgentMemorySpec is long-term memory that agents share, kept per user or per caller.
// +kubebuilder:validation:XValidation:rule="!has(self.guardrails) || self.guardrails.all(g, !has(g.agent))",message="memory guardrails are built-in checks or CEL; guard agents are not supported here"
// +kubebuilder:validation:XValidation:rule="(has(self.search) && self.search == 'vector') == has(self.embedding)",message="search: vector needs an embedding, and an embedding needs search: vector"
type AgentMemorySpec struct {
	// Description tells the model what the memory holds; it becomes the description of its tools.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	Description string `json:"description"`

	// Partition decides whose records a run sees: user (default) keys them by the trusted user context,
	// caller by the calling identity. The gate sets it; no tool takes a user.
	// +optional
	// +kubebuilder:default=user
	Partition MemoryPartition `json:"partition,omitempty"`

	// Search is how records are found: fulltext, full-text search without stemming, or vector, by
	// meaning with the embedding model.
	// +optional
	// +kubebuilder:default=fulltext
	// +kubebuilder:validation:Enum=fulltext;vector
	Search string `json:"search,omitempty"`

	// Embedding is the model that turns records and queries into vectors, for search: vector. It cannot
	// change once the memory holds records (status.records).
	// +optional
	Embedding *MemoryEmbedding `json:"embedding,omitempty"`

	// MinScore drops search results scoring below it: 0 to 1, the share of the query's words a record
	// contains for fulltext, the cosine similarity mapped to 0 to 1 for vector. Default: none dropped.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1
	MinScore *float64 `json:"minScore,omitempty"`

	// MaxRecords is the most records the memory keeps in all partitions together; a save over it is
	// refused (MemoryFull), never dropping a record. An AgentPolicy memory rule may cap it. Default: no limit.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10000000
	MaxRecords *int32 `json:"maxRecords,omitempty"`

	// Retention bounds how long and how many records are kept.
	// +optional
	Retention *MemoryRetention `json:"retention,omitempty"`

	// Guardrails apply to every saved record: a block refuses the save, a redact saves the redacted text.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	Guardrails []Guardrail `json:"guardrails,omitempty"`

	// Access lists the Agents of the namespace that may use the memory, and how. An Agent matching
	// several entries gets the highest mode; an Agent matching none cannot use it.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	Access []MemoryAccess `json:"access"`
}

// MemoryEmbedding names an embedding model of a ModelProvider in the namespace.
type MemoryEmbedding struct {
	// Provider names the ModelProvider; it must admit every Agent that uses the memory, and speak the
	// OpenAI embeddings API (type openai or openai-compatible).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Provider string `json:"provider"`

	// Model is the embedding model's name at the provider.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=256
	Model string `json:"model"`

	// Dimensions is the length of the model's vectors; it is sent with every request, and a change needs
	// a new memory, because stored vectors keep their length.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=4096
	Dimensions int32 `json:"dimensions"`
}

// MemoryRetention bounds a memory's records.
type MemoryRetention struct {
	// TTL is how long a record is kept from when it was written. Default 2160h (90 days).
	// +optional
	TTL *metav1.Duration `json:"ttl,omitempty"`

	// MaxRecordsPerPartition is the most records one user or caller keeps; a save over it drops the
	// oldest. Default 1000.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100000
	MaxRecordsPerPartition *int32 `json:"maxRecordsPerPartition,omitempty"`
}

// MemoryAccess grants the Agents a selector picks a mode.
type MemoryAccess struct {
	AgentSelector metav1.LabelSelector `json:"agentSelector"`

	// Mode is read (search only) or readWrite (also save and forget).
	Mode MemoryMode `json:"mode"`
}

// AgentMemoryStatus is the observed state of an AgentMemory.
type AgentMemoryStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// UsedBy is the number of Agents in the namespace that use the memory with access granted.
	// +optional
	UsedBy int32 `json:"usedBy,omitempty"`
	// Records is how many records the memory held when the operator last counted them, every 10 minutes
	// and on every change; while it is above 0, the embedding cannot change.
	// +optional
	Records int64 `json:"records,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Partition",type=string,JSONPath=`.spec.partition`
// +kubebuilder:printcolumn:name="Search",type=string,JSONPath=`.spec.search`
// +kubebuilder:printcolumn:name="TTL",type=string,JSONPath=`.spec.retention.ttl`
// +kubebuilder:printcolumn:name="Used By",type=integer,JSONPath=`.status.usedBy`
// +kubebuilder:printcolumn:name="Records",type=integer,JSONPath=`.status.records`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.status) || !has(oldSelf.status.records) || oldSelf.status.records == 0 || (has(self.spec.embedding) == has(oldSelf.spec.embedding) && (!has(self.spec.embedding) || self.spec.embedding == oldSelf.spec.embedding))",message="the embedding cannot change once the memory holds records: create a new memory"

// AgentMemory is long-term memory that agents write and search through gate-served tools.
type AgentMemory struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec AgentMemorySpec `json:"spec"`

	// +optional
	Status AgentMemoryStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AgentMemoryList contains a list of AgentMemory.
type AgentMemoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []AgentMemory `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &AgentMemory{}, &AgentMemoryList{})
		return nil
	})
}
