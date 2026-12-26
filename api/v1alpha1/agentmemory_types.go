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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// MemoryPartition is whose records a run sees (0001 §6.9).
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

// AgentMemorySpec is long-term memory that agents share, kept per user or per caller (0001 §6.9).
// +kubebuilder:validation:XValidation:rule="!has(self.guardrails) || self.guardrails.all(g, !has(g.agent))",message="memory guardrails are built-in checks or CEL; guard agents are not supported here"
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

	// Search is how records are found: fulltext, PostgreSQL full-text search.
	// +optional
	// +kubebuilder:default=fulltext
	// +kubebuilder:validation:Enum=fulltext
	Search string `json:"search,omitempty"`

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
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Partition",type=string,JSONPath=`.spec.partition`
// +kubebuilder:printcolumn:name="Search",type=string,JSONPath=`.spec.search`
// +kubebuilder:printcolumn:name="TTL",type=string,JSONPath=`.spec.retention.ttl`
// +kubebuilder:printcolumn:name="Used By",type=integer,JSONPath=`.status.usedBy`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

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
