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

// SkillSpec is the skill itself, in the Agent Skills format: description and instructions are
// the frontmatter description and the body of SKILL.md, files its other files.
type SkillSpec struct {
	// Description says what the skill is for and when to use it; it is all the model sees until it loads the skill.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	Description string `json:"description"`

	// Instructions are the steps the agent follows once it loads the skill.
	// +kubebuilder:validation:MinLength=1
	Instructions string `json:"instructions"`

	// Files are the skill's other files by relative path, such as severity-scale.md or
	// references/api.md. Text only. Files under scripts/ are scripts.
	// +optional
	// +kubebuilder:validation:MaxProperties=64
	Files map[string]string `json:"files,omitempty"`

	// Requires lists what an Agent must declare to use the skill.
	// +optional
	Requires *SkillRequirements `json:"requires,omitempty"`
}

// SkillRequirements are what an Agent that uses the skill must declare.
type SkillRequirements struct {
	// Tools the skill relies on.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	Tools []string `json:"tools,omitempty"`
}

// SkillStatus is what the reconciler found.
type SkillStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Source is inline (OCI sources follow later).
	// +optional
	Source string `json:"source,omitempty"`

	// Digest identifies the skill's content.
	// +optional
	Digest string `json:"digest,omitempty"`

	// Files lists the skill's files, SKILL.md included.
	// +optional
	Files []string `json:"files,omitempty"`

	// Scripts is true when the skill has files under scripts/.
	// +optional
	Scripts bool `json:"scripts,omitempty"`

	// UsedBy is the number of Agents in the namespace that use the skill.
	// +optional
	UsedBy int32 `json:"usedBy,omitempty"`

	// Conditions: Ready.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Description",type=string,JSONPath=`.spec.description`
// +kubebuilder:printcolumn:name="Source",type=string,JSONPath=`.status.source`
// +kubebuilder:printcolumn:name="Used By",type=integer,JSONPath=`.status.usedBy`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Skill is know-how an agent loads when a task needs it.
type Skill struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec SkillSpec `json:"spec"`

	// +optional
	Status SkillStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// SkillList contains a list of Skill.
type SkillList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Skill `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Skill{}, &SkillList{})
		return nil
	})
}
