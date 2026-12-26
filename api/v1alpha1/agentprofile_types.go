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

// AgentProfileSpec holds defaults for four sections of the Agents that name the profile (0003 §7). An
// Agent's own value wins, field by field; lists are never merged. What an agent does and who may reach
// it stay in the Agent.
// +kubebuilder:validation:XValidation:rule="has(self.model) || has(self.runner) || has(self.limits) || has(self.workload)",message="a profile sets at least one of model, runner, limits, or workload"
type AgentProfileSpec struct {
	// +optional
	Model *ModelRef `json:"model,omitempty"`
	// +optional
	Runner *Runner `json:"runner,omitempty"`
	// +optional
	Limits *Limits `json:"limits,omitempty"`
	// +optional
	Workload *Workload `json:"workload,omitempty"`
}

type AgentProfileStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// UsedBy is the number of Agents in the namespace that name the profile.
	// +optional
	UsedBy int32 `json:"usedBy,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Model",type=string,JSONPath=`.spec.model.name`
// +kubebuilder:printcolumn:name="Used By",type=integer,JSONPath=`.status.usedBy`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// AgentProfile is a team's defaults for its Agents' model, runner, limits, and workload.
type AgentProfile struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec AgentProfileSpec `json:"spec"`

	// +optional
	Status AgentProfileStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AgentProfileList contains a list of AgentProfile.
type AgentProfileList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []AgentProfile `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &AgentProfile{}, &AgentProfileList{})
		return nil
	})
}
