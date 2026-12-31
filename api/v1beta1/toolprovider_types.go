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
	"k8s.io/apimachinery/pkg/util/intstr"
)

// ToolProtocol is how the gate talks to a tool server.
// +kubebuilder:validation:Enum=mcp;a2a
type ToolProtocol string

// Tool protocols.
const (
	// ProtocolMCP is MCP over Streamable HTTP, version 2026-07-28 with a fallback to 2025-11-25.
	ProtocolMCP ToolProtocol = "mcp"
	// ProtocolA2A is an A2A agent that CrewKube does not run.
	ProtocolA2A ToolProtocol = "a2a"
)

// ToolProviderSpec is one connection to a server that offers tools.
// +kubebuilder:validation:XValidation:rule="has(self.serviceRef) != has(self.url)",message="a ToolProvider names exactly one of serviceRef or url"
// +kubebuilder:validation:XValidation:rule="!has(self.path) || has(self.serviceRef)",message="path goes with serviceRef; a url carries its own path"
// +kubebuilder:validation:XValidation:rule="!has(self.agentToken) || !has(self.credentialRef)",message="agentToken changes how the agent's token is sent; with credentialRef no token is sent"
type ToolProviderSpec struct {
	// Protocol of the server: mcp or a2a.
	Protocol ToolProtocol `json:"protocol"`

	// ServiceRef names a Service of the namespace and its port, by number or name.
	// +optional
	ServiceRef *ToolProviderServiceRef `json:"serviceRef,omitempty"`

	// Path of the MCP or A2A endpoint with serviceRef. Default /mcp.
	// +optional
	// +kubebuilder:validation:Pattern=`^/[A-Za-z0-9._~!$&'()*+,;=:@/%-]*$`
	// +kubebuilder:validation:MaxLength=1024
	Path string `json:"path,omitempty"`

	// URL is the server's endpoint in another namespace, such as http://x.tools.svc/mcp, or an https
	// URL outside the cluster, which agents reach through the namespace's egress gateway.
	// +optional
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:Pattern=`^https?://`
	URL string `json:"url,omitempty"`

	// CredentialRef is a credential sent instead of the agent's token, for servers that cannot verify
	// Kubernetes tokens: by the gate, or by the egress gateway for a server outside the cluster. The Secret must list toolprovider/<name> in its crewkube.com/usable-by annotation.
	// +optional
	CredentialRef *ToolCredentialRef `json:"credentialRef,omitempty"`

	// AgentToken changes how the gate sends the agent's token without credentialRef: in another header, or
	// not at all, for servers that pass the Authorization header on, such as an MCP server that uses it for
	// the Kubernetes API. Default: in Authorization, as "Bearer <token>". Not for a server outside the
	// cluster, which the egress gateway calls with its own credential.
	// +optional
	AgentToken *ToolAgentToken `json:"agentToken,omitempty"`

	// Access limits which Agents of the namespace may use the server; an Agent matching any entry may.
	// Default: every Agent in the namespace.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	Access []ProviderAccess `json:"access,omitempty"`
}

// ToolProviderServiceRef names a Service of the namespace and one of its ports.
type ToolProviderServiceRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Name string `json:"name"`

	// Port is the Service port's number or name.
	Port intstr.IntOrString `json:"port"`
}

// ToolCredentialRef names a Secret key and the header the gate sends it in.
type ToolCredentialRef struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`

	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Key string `json:"key"`

	// Header carries the credential unchanged. Default: Authorization, as "Bearer <credential>".
	// +optional
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9-]{1,64}$`
	Header string `json:"header,omitempty"`
}

// ToolAgentToken says how the gate sends the agent's token: exactly one of header or omit.
// +kubebuilder:validation:XValidation:rule="has(self.header) != (has(self.omit) && self.omit)",message="set exactly one of header or omit: true"
type ToolAgentToken struct {
	// Header carries the token unchanged instead of Authorization; the server can still verify it there.
	// +optional
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9-]{1,64}$`
	Header string `json:"header,omitempty"`

	// Omit sends no token: the server cannot tell which agent calls it, so only the ToolProvider's
	// access and the namespace's NetworkPolicies limit who reaches it.
	// +optional
	Omit bool `json:"omit,omitempty"`
}

// ToolProviderStatus is the observed state of a ToolProvider.
type ToolProviderStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Address is the server's endpoint as the gates call it.
	// +optional
	Address string `json:"address,omitempty"`

	// UsedBy is the number of Agents in the namespace with a tool on this server that its access admits.
	// +optional
	UsedBy int32 `json:"usedBy,omitempty"`

	// Conditions: Ready, and Degraded while an Agent using the server reports it failing.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Protocol",type=string,JSONPath=`.spec.protocol`
// +kubebuilder:printcolumn:name="Address",type=string,JSONPath=`.status.address`
// +kubebuilder:printcolumn:name="Used By",type=integer,JSONPath=`.status.usedBy`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Degraded",type=string,JSONPath=`.status.conditions[?(@.type=="Degraded")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// ToolProvider is one connection to a tool server that Agents of its namespace pick tools from.
type ToolProvider struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec ToolProviderSpec `json:"spec"`

	// +optional
	Status ToolProviderStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ToolProviderList contains a list of ToolProvider.
type ToolProviderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []ToolProvider `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &ToolProvider{}, &ToolProviderList{})
		return nil
	})
}
