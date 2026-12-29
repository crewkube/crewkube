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
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// SkillSpec is the skill itself, in the Agent Skills format: description and instructions are
// the frontmatter description and the body of SKILL.md, files its other files. Or the skill is an
// OCI artifact, and all of that comes from the artifact.
// +kubebuilder:validation:XValidation:rule="has(self.source) != has(self.instructions)",message="a skill has either instructions (inline) or a source"
// +kubebuilder:validation:XValidation:rule="has(self.source) ? !has(self.description) && !has(self.files) : has(self.description)",message="an inline skill needs a description; an OCI skill takes description and files from its SKILL.md"
type SkillSpec struct {
	// Description says what the skill is for and when to use it; it is all the model sees until it
	// loads the skill. Required for inline skills.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	Description string `json:"description,omitempty"`

	// Instructions are the steps the agent follows once it loads the skill. Required for inline skills.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=131072
	Instructions string `json:"instructions,omitempty"`

	// Files are the skill's other files by relative path, such as severity-scale.md or
	// references/api.md. Text only. Files under scripts/ are scripts.
	// +optional
	// +kubebuilder:validation:MaxProperties=64
	Files map[string]string `json:"files,omitempty"`

	// Source is where an OCI skill comes from, instead of the inline fields.
	// +optional
	Source *SkillSource `json:"source,omitempty"`

	// Requires lists what an Agent must declare to use the skill.
	// +optional
	Requires *SkillRequirements `json:"requires,omitempty"`
}

// SkillSource is the skill's artifact.
type SkillSource struct {
	// OCI is an Agent Skills folder packaged as an OCI artifact.
	OCI OCIArtifact `json:"oci"`
}

// OCIArtifact names an artifact by digest, so its content changes only when the referring object
// changes. The registry must be inside the cluster (a Service), because agent Pods have no internet
// egress; use a pull-through mirror for outside registries.
type OCIArtifact struct {
	// Reference is <registry>/<repository>@sha256:<digest>, such as
	// registry.skills.svc:5000/team/incident-triage@sha256:0f3a...
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9.-]+(:[0-9]+)?/[a-z0-9]+([._/-][a-z0-9]+)*@sha256:[a-f0-9]{64}$`
	// +kubebuilder:validation:MaxLength=512
	Reference string `json:"reference"`

	// PullSecretRef names a Secret of type kubernetes.io/dockerconfigjson in the namespace whose
	// crewkube.com/usable-by annotation lists the referring object, such as skill/<name>.
	// +optional
	PullSecretRef *corev1.LocalObjectReference `json:"pullSecretRef,omitempty"`

	// PlainHTTP talks to the registry without TLS, as many in-cluster registries serve.
	// +optional
	PlainHTTP bool `json:"plainHTTP,omitempty"`
}

// SkillRequirements are what an Agent that uses the skill must declare.
type SkillRequirements struct {
	// Tools the skill relies on.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	// +listType=set
	Tools []string `json:"tools,omitempty"`
}

// SkillStatus is what the reconciler found.
type SkillStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Source is inline or oci.
	// +optional
	Source string `json:"source,omitempty"`

	// Description of the skill: the spec's, or the one in an OCI skill's SKILL.md.
	// +optional
	Description string `json:"description,omitempty"`

	// Digest identifies the skill's content; for an OCI skill, the artifact's manifest digest.
	// +optional
	Digest string `json:"digest,omitempty"`

	// Files lists the skill's files, SKILL.md included.
	// +optional
	// +listType=set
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
// +kubebuilder:printcolumn:name="Description",type=string,JSONPath=`.status.description`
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
