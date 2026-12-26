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

// AgentKnowledgeSpec is shared knowledge: curated records that its editors write and the Agents it grants
// access only read (0001 §6.10).
// +kubebuilder:validation:XValidation:rule="!has(self.guardrails) || self.guardrails.all(g, !has(g.agent))",message="knowledge guardrails are built-in checks or CEL; guard agents are not supported here"
// +kubebuilder:validation:XValidation:rule="(has(self.search) && self.search == 'vector') == has(self.embedding)",message="search: vector needs an embedding, and an embedding needs search: vector"
type AgentKnowledgeSpec struct {
	// Description tells the model what the knowledge holds; it becomes the description of its search tool.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	Description string `json:"description"`

	// Search is how records are found: fulltext, PostgreSQL full-text search, or vector, by meaning
	// with the embedding model (pgvector).
	// +optional
	// +kubebuilder:default=fulltext
	// +kubebuilder:validation:Enum=fulltext;vector
	Search string `json:"search,omitempty"`

	// Embedding is the model that turns records and queries into vectors, for search: vector. Editors'
	// writes are not charged to any run.
	// +optional
	Embedding *MemoryEmbedding `json:"embedding,omitempty"`

	// MaxRecords is the most records the knowledge keeps; a write of a new key over it is refused.
	// Default 10000.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100000
	MaxRecords *int32 `json:"maxRecords,omitempty"`

	// Retention, when set, expires records a while after their last write. Default: records are kept
	// until an editor deletes them.
	// +optional
	Retention *KnowledgeRetention `json:"retention,omitempty"`

	// Guardrails apply to every written record: a block refuses the write, a redact stores the redacted text.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	Guardrails []Guardrail `json:"guardrails,omitempty"`

	// Editors are the ServiceAccounts of the namespace that may write records, such as a sync job's.
	// Agents never can.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	Editors []KnowledgeEditor `json:"editors"`

	// Access lists the Agents of the namespace that may search the knowledge.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	Access []KnowledgeAccess `json:"access"`
}

// KnowledgeRetention expires records.
type KnowledgeRetention struct {
	// TTL is how long a record is kept from its last write.
	TTL metav1.Duration `json:"ttl"`
}

// KnowledgeEditor is one identity that may write records.
type KnowledgeEditor struct {
	// ServiceAccount of the knowledge's namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	ServiceAccount string `json:"serviceAccount"`
}

// KnowledgeAccess grants the Agents a selector picks the search tool.
type KnowledgeAccess struct {
	AgentSelector metav1.LabelSelector `json:"agentSelector"`
}

// AgentKnowledgeStatus is the observed state of an AgentKnowledge.
type AgentKnowledgeStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// UsedBy is the number of Agents in the namespace that use the knowledge with access granted.
	// +optional
	UsedBy int32 `json:"usedBy,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Search",type=string,JSONPath=`.spec.search`
// +kubebuilder:printcolumn:name="Max Records",type=integer,JSONPath=`.spec.maxRecords`
// +kubebuilder:printcolumn:name="Used By",type=integer,JSONPath=`.status.usedBy`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// AgentKnowledge is shared knowledge that editors write and agents search through a gate-served tool.
type AgentKnowledge struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec AgentKnowledgeSpec `json:"spec"`

	// +optional
	Status AgentKnowledgeStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AgentKnowledgeList contains a list of AgentKnowledge.
type AgentKnowledgeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []AgentKnowledge `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &AgentKnowledge{}, &AgentKnowledgeList{})
		return nil
	})
}
