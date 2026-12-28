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

// StateStoreType is the kind of database: redis (v0.3), postgresql (v0.4), or s3 object storage (v0.5).
// +kubebuilder:validation:Enum=redis;postgresql;s3
type StateStoreType string

const (
	// StateStoreRedis is Redis, or a server with the same commands.
	StateStoreRedis StateStoreType = "redis"
	// StateStorePostgreSQL is PostgreSQL 16 or later; the namespace's state lives in schema crewkube_<namespace>.
	StateStorePostgreSQL StateStoreType = "postgresql"
	// StateStoreS3 is S3-compatible object storage; the namespace's objects live under the key prefix <namespace>/.
	StateStoreS3 StateStoreType = "s3"
)

// StatePurpose is state a StateStore holds: sessions; runs and memory on PostgreSQL; artifacts on s3.
// +kubebuilder:validation:Enum=sessions;runs;memory;artifacts
type StatePurpose string

const (
	// PurposeSessions is the conversation history and state of session-enabled interfaces.
	PurposeSessions StatePurpose = "sessions"
	// PurposeRuns is the async runs of the namespace's agents, which are then no AgentRun objects.
	PurposeRuns StatePurpose = "runs"
	// PurposeMemory is the records of the namespace's AgentMemories.
	PurposeMemory StatePurpose = "memory"
	// PurposeArtifacts is the files runs write and pass by reference (0001 §6.5).
	PurposeArtifacts StatePurpose = "artifacts"
)

// StateStoreSpec is one database connection for the namespace's state (0003 §4).
// +kubebuilder:validation:XValidation:rule="self.type == 'redis' ? self.url.matches('^rediss?://') : self.type == 's3' ? self.url.matches('^https?://[^/]+/[^/?]+') : self.url.matches('^postgres(ql)?://')",message="url must be redis:// or rediss:// for redis, postgres:// or postgresql:// for postgresql, http(s)://<host>/<bucket> for s3"
// +kubebuilder:validation:XValidation:rule="self.type == 'redis' || has(self.username)",message="username is required for postgresql (the role) and s3 (the access key ID)"
// +kubebuilder:validation:XValidation:rule="(self.type == 's3') == ('artifacts' in self.serves) && (self.type != 's3' || self.serves.size() == 1)",message="artifacts need type s3, and an s3 store serves only artifacts"
// +kubebuilder:validation:XValidation:rule="!has(self.presignedURLs) || !self.presignedURLs || self.type == 's3'",message="presignedURLs is for type s3"
// +kubebuilder:validation:XValidation:rule="self.type == 'postgresql' || !('runs' in self.serves)",message="runs need type postgresql"
// +kubebuilder:validation:XValidation:rule="self.type == 'postgresql' || !('memory' in self.serves)",message="memory needs type postgresql"
type StateStoreSpec struct {
	// Type of the database.
	Type StateStoreType `json:"type"`

	// URL of the server, such as redis://redis.data.svc:6379 (rediss:// for TLS),
	// postgresql://postgres.data.svc:5432/crewkube with the database name and optional parameters such as
	// sslmode=require, or for s3 the endpoint and bucket, such as https://s3.eu-central-1.amazonaws.com/agents
	// (with ?region=<region> when the store needs one; default us-east-1). It holds no user or password.
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^(rediss?|postgres(ql)?|https?)://`
	URL string `json:"url"`

	// Username is the Redis ACL user (default: the user "default"), the PostgreSQL role (required), or
	// the s3 access key ID (required).
	// +optional
	// +kubebuilder:validation:MaxLength=253
	Username string `json:"username,omitempty"`

	// CredentialRef is the password (for s3 the secret access key). The Secret must list statestore/<name>
	// in its crewkube.com/usable-by annotation, and the credential may reach only keys under
	// crewkube:<namespace>: (Redis), the schema crewkube_<namespace> (PostgreSQL), or objects under
	// <namespace>/ in the bucket (s3).
	CredentialRef SecretKeyRef `json:"credentialRef"`

	// Serves lists the state this store holds. Each purpose is served by at most one StateStore in a namespace.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=4
	// +listType=set
	Serves []StatePurpose `json:"serves"`

	// PresignedURLs lets callers download artifacts straight from the store (s3 only): the gate checks
	// the caller and answers with a redirect to a URL valid for 15 minutes. Only for stores the callers can
	// reach. Default false: downloads go through the gate.
	// +optional
	PresignedURLs bool `json:"presignedURLs,omitempty"`
}

// StateStoreStatus is the observed state of a StateStore.
type StateStoreStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Serves lists the purposes this store holds: those of spec.serves that no older StateStore claims.
	// +optional
	// +listType=set
	Serves []StatePurpose `json:"serves,omitempty"`

	// VectorSearch says whether the store can hold vectors: PostgreSQL with the pgvector extension
	// (vector) installed in the database, in a schema the role may use.
	// +optional
	VectorSearch bool `json:"vectorSearch,omitempty"`

	// LastChecked is when the operator last connected and checked the store.
	// +optional
	LastChecked *metav1.Time `json:"lastChecked,omitempty"`

	// Conditions: Ready once the store is reachable, isolated to its namespace, and in conflict with no other.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Serves",type=string,JSONPath=`.status.serves`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// StateStore is one database connection that holds the state of its namespace's agents.
type StateStore struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec StateStoreSpec `json:"spec"`

	// +optional
	Status StateStoreStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// StateStoreList contains a list of StateStore.
type StateStoreList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []StateStore `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &StateStore{}, &StateStoreList{})
		return nil
	})
}
