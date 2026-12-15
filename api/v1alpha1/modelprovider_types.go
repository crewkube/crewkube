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

// ModelProviderType is the kind of model service; it sets the API the runner speaks (0002 §5).
// +kubebuilder:validation:Enum=anthropic;openai;gemini;azure-openai;openai-compatible
type ModelProviderType string

// Provider types.
const (
	ProviderAnthropic        ModelProviderType = "anthropic"
	ProviderOpenAI           ModelProviderType = "openai"
	ProviderGemini           ModelProviderType = "gemini"
	ProviderAzureOpenAI      ModelProviderType = "azure-openai"
	ProviderOpenAICompatible ModelProviderType = "openai-compatible"
)

// ModelProviderSpec is one connection to a model service.
// +kubebuilder:validation:XValidation:rule="self.type != 'openai-compatible' || has(self.url)",message="an openai-compatible provider needs a url"
type ModelProviderSpec struct {
	// Type of the model service.
	Type ModelProviderType `json:"type"`

	// URL is the base URL of the provider's API, for example http://ollama.models:11434/v1.
	// +optional
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^https?://`
	URL string `json:"url,omitempty"`
}

// ModelProviderStatus is the observed state of a ModelProvider.
type ModelProviderStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions: Ready.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.spec.url`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// ModelProvider is one connection to a model service that Agents of its namespace use by name.
type ModelProvider struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec ModelProviderSpec `json:"spec"`

	// +optional
	Status ModelProviderStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ModelProviderList contains a list of ModelProvider.
type ModelProviderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []ModelProvider `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &ModelProvider{}, &ModelProviderList{})
		return nil
	})
}
