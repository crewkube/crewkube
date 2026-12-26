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
// +kubebuilder:validation:XValidation:rule="self.type != 'azure-openai' || has(self.url)",message="an azure-openai provider needs its resource's url, such as https://<resource>.openai.azure.com/openai/v1"
type ModelProviderSpec struct {
	// Type of the model service.
	Type ModelProviderType `json:"type"`

	// URL is the base URL of the provider's API, for example http://ollama.models:11434/v1.
	// +optional
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^https?://`
	URL string `json:"url,omitempty"`

	// CredentialRef names the Secret key that holds the provider's API key. The Secret must allow
	// this provider in its crewkube.com/usable-by annotation. Only the namespace's model gateway reads it.
	// +optional
	CredentialRef *SecretKeyRef `json:"credentialRef,omitempty"`

	// Access limits which Agents of the namespace may use the provider; an Agent matching any entry may.
	// Default: every Agent in the namespace.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	Access []ProviderAccess `json:"access,omitempty"`

	// Capabilities the provider's models offer beyond its type's. tokenProbabilities declares that an
	// openai-compatible provider returns token probabilities (logprobs), which decision confidence needs;
	// openai and azure-openai have them by type.
	// +optional
	// +listType=set
	// +kubebuilder:validation:MaxItems=8
	Capabilities []ModelCapability `json:"capabilities,omitempty"`

	// Models holds settings for single model names of the provider, which runners send with every
	// request for that model. A model not listed gets the provider's own defaults.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=64
	Models []ModelSettings `json:"models,omitempty"`
}

// ModelSettings are the request settings for one model name.
type ModelSettings struct {
	// Name is the model name, as Agents give it in spec.model.name.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// Temperature for every request; leave it out for models that accept only their default.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=2
	Temperature *float64 `json:"temperature,omitempty"`

	// MaxOutputTokens caps each answer's output tokens. The run's token limit caps it further.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxOutputTokens *int32 `json:"maxOutputTokens,omitempty"`

	// Pricing is what the model costs, for cost budgets.
	// +optional
	Pricing *ModelPricing `json:"pricing,omitempty"`
}

// ModelPricing is a model's price per million tokens, in the cluster's currency, such as "3" or "0.15".
type ModelPricing struct {
	// Input is the price per million input (prompt) tokens.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,12}(\.[0-9]{1,6})?$`
	Input string `json:"input"`

	// Output is the price per million output (completion) tokens.
	// +kubebuilder:validation:Pattern=`^[0-9]{1,12}(\.[0-9]{1,6})?$`
	Output string `json:"output"`
}

// ModelCapability is a capability of a provider's models.
// +kubebuilder:validation:Enum=tokenProbabilities
type ModelCapability string

// ModelTokenProbabilities: the models return token probabilities.
const ModelTokenProbabilities ModelCapability = "tokenProbabilities"

// SecretKeyRef names one key of a Secret in the same namespace.
type SecretKeyRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Key string `json:"key"`
}

// ProviderAccess admits the Agents its selector matches.
type ProviderAccess struct {
	AgentSelector metav1.LabelSelector `json:"agentSelector"`
}

// ModelProviderStatus is the observed state of a ModelProvider.
type ModelProviderStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Gateway is true when Agents reach the provider through the namespace's model gateway.
	// +optional
	Gateway bool `json:"gateway,omitempty"`

	// UsedBy is the number of Agents in the namespace that use the provider.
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
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.spec.url`
// +kubebuilder:printcolumn:name="Gateway",type=boolean,JSONPath=`.status.gateway`
// +kubebuilder:printcolumn:name="Used By",type=integer,JSONPath=`.status.usedBy`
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
