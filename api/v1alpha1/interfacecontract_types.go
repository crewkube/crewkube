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
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// InterfaceContractSpec is one operation's description and its schemas per version, shared by every Agent
// interface that implements it.
type InterfaceContractSpec struct {
	// Description says what the operation does; discovery and OpenAPI show it for every implementation.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Description string `json:"description,omitempty"`

	// Versions of the contract. An incompatible edit of a version is applied by no implementation;
	// publish a new version instead.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=32
	// +listType=map
	// +listMapKey=version
	Versions []ContractVersion `json:"versions"`
}

// ContractVersion is the schemas of one version of a contract.
// +kubebuilder:validation:XValidation:rule="has(self.outputSchema) != has(self.decision)",message="a contract version has exactly one of outputSchema or decision"
type ContractVersion struct {
	// Version, such as v1: an interface implements the contract version named like its own version.
	// +kubebuilder:validation:Pattern=`^v[0-9]{1,4}$`
	Version string `json:"version"`

	// InputSchema is the JSON Schema 2020-12 of the request body.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	InputSchema apiextensionsv1.JSON `json:"inputSchema"`

	// OutputSchema is the JSON Schema 2020-12 of the response body. Not with decision.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	OutputSchema *apiextensionsv1.JSON `json:"outputSchema,omitempty"`

	// Decision makes every implementation answer with one of its options. Not with outputSchema.
	// +optional
	Decision *ContractDecision `json:"decision,omitempty"`
}

// ContractDecision is the part of a decision that belongs to the contract: the options and the reason.
type ContractDecision struct {
	// Options maps each option's name to its description. Adding or renaming an option needs a new version.
	// +kubebuilder:validation:MinProperties=2
	// +kubebuilder:validation:MaxProperties=50
	Options map[string]string `json:"options"`

	// Reason adds a short reason to the output.
	// +optional
	Reason bool `json:"reason,omitempty"`
}

// InterfaceContractStatus is the observed state of an InterfaceContract.
type InterfaceContractStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Implementations lists, per version, the Agents of the namespace whose interfaces implement it.
	// +optional
	// +listType=map
	// +listMapKey=version
	Implementations []ContractImplementation `json:"implementations,omitempty"`

	// Conditions: Ready once every version's schemas compile.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ContractImplementation is who implements one version of a contract.
type ContractImplementation struct {
	Version string `json:"version"`

	// Agents implementing the version.
	// +optional
	// +listType=set
	Agents []string `json:"agents,omitempty"`

	// Incompatible lists the Agents that refuse the version's current schemas (IncompatibleInterfaceChange)
	// and keep serving the ones they applied last.
	// +optional
	// +listType=set
	Incompatible []string `json:"incompatible,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Versions",type=string,JSONPath=`.spec.versions[*].version`
// +kubebuilder:printcolumn:name="Agents",type=string,JSONPath=`.status.implementations[*].agents`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// InterfaceContract is an operation that several Agent interfaces implement with the same schemas.
type InterfaceContract struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec InterfaceContractSpec `json:"spec"`

	// +optional
	Status InterfaceContractStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// InterfaceContractList contains a list of InterfaceContract.
type InterfaceContractList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []InterfaceContract `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &InterfaceContract{}, &InterfaceContractList{})
		return nil
	})
}
