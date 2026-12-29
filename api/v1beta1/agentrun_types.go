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
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// RunPhase is where an async run stands. An empty phase is Accepted.
// +kubebuilder:validation:Enum=Accepted;Running;AwaitingApproval;Succeeded;Failed;Cancelled;Interrupted
type RunPhase string

// Run phases.
const (
	RunAccepted RunPhase = "Accepted"
	RunRunning  RunPhase = "Running"
	// RunAwaitingApproval is a running run whose tool call waits for an approver.
	RunAwaitingApproval RunPhase = "AwaitingApproval"
	RunSucceeded        RunPhase = "Succeeded"
	RunFailed           RunPhase = "Failed"
	RunCancelled        RunPhase = "Cancelled"
	RunInterrupted      RunPhase = "Interrupted"
)

// Finished says whether the phase is final.
func (p RunPhase) Finished() bool {
	return p == RunSucceeded || p == RunFailed || p == RunCancelled || p == RunInterrupted
}

// Labels of AgentRuns, set by the gate that accepts the run.
const (
	// RunLabelAgent names the Agent that serves the run.
	RunLabelAgent = "crewkube.com/agent"
	// RunLabelIdempotency is a hash of the caller, interface, and Idempotency-Key.
	RunLabelIdempotency = "crewkube.com/idempotency"
)

// AgentRunSpec is the call as it was accepted. The gate that accepts an async call writes it; nobody changes
// it afterwards except to request cancellation.
type AgentRunSpec struct {
	// Agent serves the run.
	Agent string `json:"agent"`

	// Interface and Version that were called.
	Interface string `json:"interface"`
	Version   string `json:"version"`

	// Caller is the token subject of the caller; only it can read or cancel the run.
	Caller string `json:"caller"`

	// User and UserIssuer are the trusted user context the run acts for.
	// +optional
	User string `json:"user,omitempty"`
	// +optional
	UserIssuer string `json:"userIssuer,omitempty"`

	// CallChain is the incoming Crewkube-Call-Chain.
	// +optional
	CallChain string `json:"callChain,omitempty"`

	// Budget is the incoming Crewkube-Budget.
	// +optional
	Budget string `json:"budget,omitempty"`

	// Input is the request body.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Input apiextensionsv1.JSON `json:"input"`

	// CancelRequested asks the gate that runs it to stop.
	// +optional
	CancelRequested bool `json:"cancelRequested,omitempty"`
}

// RunError is why a run failed, with its stable error code.
type RunError struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
}

// ToolCallApproval is one tool call that waits for, or got, an approval.
type ToolCallApproval struct {
	Tool string `json:"tool"`
	// Arguments are the call's arguments, as the model sent them; an approval cannot change them.
	Arguments apiextensionsv1.JSON `json:"arguments"`
	// Expires is when the call is rejected unless answered.
	Expires metav1.Time `json:"expires"`
	// Decision is approved, rejected, or timedOut once answered.
	// +optional
	Decision string `json:"decision,omitempty"`
	// +optional
	By string `json:"by,omitempty"`
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Reason string `json:"reason,omitempty"`
	// +optional
	Time *metav1.Time `json:"time,omitempty"`
}

// TimelineEntry is one thing that happened in a run: a phase change or a tool call. It never holds payloads.
type TimelineEntry struct {
	Time metav1.Time `json:"time"`
	// Phase is set for a phase change.
	// +optional
	Phase RunPhase `json:"phase,omitempty"`
	// Tool, IdempotencyKey, Status, and DurationMs describe a tool call.
	// +optional
	Tool string `json:"tool,omitempty"`
	// +optional
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
	// +optional
	Status int32 `json:"status,omitempty"`
	// +optional
	DurationMs int64 `json:"durationMs,omitempty"`
	// Approval is the answer to a tool call that needed one: approved, rejected, or timedOut; By is the
	// approver's ServiceAccount.
	// +optional
	Approval string `json:"approval,omitempty"`
	// +optional
	By string `json:"by,omitempty"`
	// PeerRunID is the run ID a peer agent answered with.
	// +optional
	PeerRunID string `json:"peerRunId,omitempty"`
}

// AgentRunStatus is what became of the run.
type AgentRunStatus struct {
	// +optional
	Phase RunPhase `json:"phase,omitempty"`
	// Pod runs it.
	// +optional
	Pod string `json:"pod,omitempty"`
	// Revision is the configuration digest of the agent revision that runs it: the Agent's
	// status.configDigest at the time, which names its ControllerRevision <agent>-<digest>.
	// +optional
	Revision string `json:"revision,omitempty"`
	// ServedModel is the model that answered the run's last model call, as the provider or gateway
	// named it; it can differ from the Agent's model name when a gateway maps an alias.
	// +optional
	ServedModel string `json:"servedModel,omitempty"`
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`
	// Output of a succeeded run.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Output *apiextensionsv1.JSON `json:"output,omitempty"`
	// Error of a failed, cancelled, or interrupted run.
	// +optional
	Error *RunError `json:"error,omitempty"`
	// Timeline of the run, oldest first.
	// +optional
	Timeline []TimelineEntry `json:"timeline,omitempty"`

	// Approvals are the run's tool calls that needed an approval, by idempotency key: the call while it
	// waits, then its answer.
	// +optional
	Approvals map[string]ToolCallApproval `json:"approvals,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Agent",type=string,JSONPath=`.spec.agent`
// +kubebuilder:printcolumn:name="Interface",type=string,JSONPath=`.spec.interface`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// AgentRun is one asynchronous run of an Agent, written by the agent's gate. Its input and
// output are user data: read access to agentruns is granted like read access to Secrets.
type AgentRun struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AgentRunSpec   `json:"spec"`
	Status AgentRunStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// AgentRunList contains a list of AgentRun.
type AgentRunList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentRun `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &AgentRun{}, &AgentRunList{})
		return nil
	})
}
