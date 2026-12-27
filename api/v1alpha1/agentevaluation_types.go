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
	corev1 "k8s.io/api/core/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// EvaluationRerun says when an evaluation runs again on its own.
// +kubebuilder:validation:Enum=OnRevision;Manual
type EvaluationRerun string

const (
	// RerunOnRevision runs again whenever the target Agent's revision changes.
	RerunOnRevision EvaluationRerun = "OnRevision"
	// RerunManual runs only on creation, on a spec change, or on request.
	RerunManual EvaluationRerun = "Manual"
)

// EvaluationPhase is where an evaluation's last run is.
// +kubebuilder:validation:Enum=Running;Passed;Failed;Error
type EvaluationPhase string

const (
	EvaluationRunning EvaluationPhase = "Running"
	EvaluationPassed  EvaluationPhase = "Passed"
	EvaluationFailed  EvaluationPhase = "Failed"
	// EvaluationError: the run could not be made, as opposed to a run whose answers failed.
	EvaluationError EvaluationPhase = "Error"
)

// AgentEvaluationSpec runs a dataset of cases against one interface of one Agent and checks every answer
// (proposal 0004). The cases call a candidate copy of the Agent with mocked tools, never the live Agent.
// +kubebuilder:validation:XValidation:rule="has(self.cases) || has(self.casesFrom)",message="give cases or casesFrom"
type AgentEvaluationSpec struct {
	// Target is the interface evaluated.
	Target TriggerTarget `json:"target"`

	// Tools are the mocked tool answers. A tool call without a mock fails the case with ToolNotMocked.
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=64
	Tools []ToolMock `json:"tools,omitempty"`

	// Cases are the dataset, inline.
	// +optional
	// +kubebuilder:validation:MaxItems=500
	Cases []EvaluationCase `json:"cases,omitempty"`

	// CasesFrom reads more cases from a ConfigMap's key cases.yaml, a YAML list of cases.
	// +optional
	CasesFrom *CasesSource `json:"casesFrom,omitempty"`

	// Judge answers judge assertions: an interface returning {pass, reason} for {criterion, input, output}.
	// +optional
	Judge *TriggerTarget `json:"judge,omitempty"`

	// Repeat runs every case this many times; a case passes only if every repetition does. Default 1.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10
	Repeat *int32 `json:"repeat,omitempty"`

	// Parallelism is how many cases are called at a time. Default 2.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=16
	Parallelism *int32 `json:"parallelism,omitempty"`

	// Thresholds the run must meet to pass. With none, every case must pass.
	// +optional
	Thresholds *EvaluationThresholds `json:"thresholds,omitempty"`

	// Rerun: OnRevision (default) runs again whenever the Agent's revision changes; Manual only on creation,
	// on a spec change, or on request (annotation crewkube.com/run-requested).
	// +optional
	// +kubebuilder:default=OnRevision
	Rerun EvaluationRerun `json:"rerun,omitempty"`

	// Timeout of a whole run. Default 30m.
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`
}

// ToolMock is the answer every call of one tool gets.
type ToolMock struct {
	// Name of the Agent's tool.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	Name string `json:"name"`

	// Output is the tool's answer, as JSON.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Output apiextensionsv1.JSON `json:"output"`
}

// CasesSource is a ConfigMap of the evaluation's namespace or an OCI dataset, each holding cases.yaml.
// +kubebuilder:validation:XValidation:rule="has(self.configMapRef) != has(self.oci)",message="casesFrom names either a configMapRef or an oci dataset"
type CasesSource struct {
	// +optional
	ConfigMapRef *corev1.LocalObjectReference `json:"configMapRef,omitempty"`

	// OCI is a dataset artifact, one tar+gzip layer with cases.yaml at its root, pinned by digest. A
	// pull secret's crewkube.com/usable-by annotation lists agentevaluation/<name>.
	// +optional
	OCI *OCIArtifact `json:"oci,omitempty"`
}

// EvaluationCase is one input and what its answer must be.
type EvaluationCase struct {
	// +kubebuilder:validation:Pattern=`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`
	Name string `json:"name"`

	// Input of the call.
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Input apiextensionsv1.JSON `json:"input"`

	// User is sent as the call's user context, for interfaces with requireUserContext.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	User string `json:"user,omitempty"`

	// Expect holds the assertions; the answer is always checked against the output schema.
	// +optional
	Expect EvaluationExpect `json:"expect,omitzero"`
}

// EvaluationExpect is what a case's answer must satisfy; every assertion given must hold.
type EvaluationExpect struct {
	// Output must be contained in the answer: objects by key, arrays and scalars equal.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Output *apiextensionsv1.JSON `json:"output,omitempty"`

	// Decision is the option a decision interface must answer.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	Decision string `json:"decision,omitempty"`

	// CEL must be true over input, output, and run (toolCalls[]{name, input}, latency, tokens).
	// +optional
	// +kubebuilder:validation:MaxLength=2048
	CEL string `json:"cel,omitempty"`

	// Error is the problem code the call must fail with, such as GuardrailViolation.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	Error string `json:"error,omitempty"`

	// Judge is the criterion the judge must say the answer meets.
	// +optional
	// +kubebuilder:validation:MaxLength=2048
	Judge string `json:"judge,omitempty"`
}

// EvaluationThresholds are the bounds a run must meet; every one given must hold.
type EvaluationThresholds struct {
	// PassRate is the least share of passed cases, 0 to 1.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1
	PassRate *float64 `json:"passRate,omitempty"`

	// SchemaCompliance is the least share of answers valid against the output schema.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1
	SchemaCompliance *float64 `json:"schemaCompliance,omitempty"`

	// Accuracy is the least share of right decisions, for decision interfaces.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1
	Accuracy *float64 `json:"accuracy,omitempty"`

	// P95Latency is the most the 95th percentile of call latencies may be.
	// +optional
	P95Latency *metav1.Duration `json:"p95Latency,omitempty"`

	// MaxTokens is the most model tokens all cases together may use.
	// +optional
	// +kubebuilder:validation:Minimum=1
	MaxTokens *int64 `json:"maxTokens,omitempty"`

	// MaxCost is the most all cases together may cost, in the cluster's currency.
	// +optional
	// +kubebuilder:validation:Pattern=`^[0-9]{1,12}(\.[0-9]{1,6})?$`
	MaxCost string `json:"maxCost,omitempty"`
}

// AgentEvaluationStatus is the result of the last run.
type AgentEvaluationStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Phase of the last run.
	// +optional
	Phase EvaluationPhase `json:"phase,omitempty"`

	// Revision is the Agent revision the last run evaluated; unset for a configuration that waits for
	// its evaluations (the Agent's status.pendingDigest).
	// +optional
	Revision int64 `json:"revision,omitempty"`

	// ConfigDigest is the Agent configuration the last run evaluated.
	// +optional
	ConfigDigest string `json:"configDigest,omitempty"`

	// Job is the last run's Job; its log holds every case's input, output, and verdict.
	// +optional
	Job string `json:"job,omitempty"`

	// StartTime and CompletionTime of the last run.
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	// Cases counts the cases of the last run.
	// +optional
	Cases *EvaluationCounts `json:"cases,omitempty"`

	// Metrics of the last run.
	// +optional
	Metrics *EvaluationMetrics `json:"metrics,omitempty"`

	// Confusion counts, for decision interfaces, expected option -> answered option -> cases.
	// +optional
	Confusion map[string]map[string]int32 `json:"confusion,omitempty"`

	// Failed lists at most 20 failed cases, name and reason, never payloads.
	// +optional
	// +kubebuilder:validation:MaxItems=20
	Failed []EvaluationFailure `json:"failed,omitempty"`

	// Conditions: Passed once the last run met every threshold.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// EvaluationCounts counts cases.
type EvaluationCounts struct {
	Total  int32 `json:"total"`
	Passed int32 `json:"passed"`
	Failed int32 `json:"failed"`
}

// EvaluationMetrics are a run's measured values; a share is omitted when no case measures it.
type EvaluationMetrics struct {
	// +optional
	PassRate *float64 `json:"passRate,omitempty"`
	// +optional
	SchemaCompliance *float64 `json:"schemaCompliance,omitempty"`
	// +optional
	Accuracy *float64 `json:"accuracy,omitempty"`
	// +optional
	P95Latency *metav1.Duration `json:"p95Latency,omitempty"`
	// +optional
	Tokens int64 `json:"tokens,omitempty"`
	// Cost of all cases, in the cluster's currency; omitted when no model has a price.
	// +optional
	Cost string `json:"cost,omitempty"`
}

// EvaluationFailure is one failed case.
type EvaluationFailure struct {
	Case   string `json:"case"`
	Reason string `json:"reason"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=agenteval
// +kubebuilder:printcolumn:name="Agent",type=string,JSONPath=`.spec.target.agent`
// +kubebuilder:printcolumn:name="Revision",type=integer,JSONPath=`.status.revision`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Pass rate",type=number,JSONPath=`.status.metrics.passRate`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Passed")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// AgentEvaluation checks an Agent's interface against a dataset of cases, the way tests check code.
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 40",message="an AgentEvaluation name has at most 40 characters: its candidate Agent is named <name>-candidate"
type AgentEvaluation struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec AgentEvaluationSpec `json:"spec"`

	// +optional
	Status AgentEvaluationStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AgentEvaluationList contains a list of AgentEvaluation.
type AgentEvaluationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []AgentEvaluation `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &AgentEvaluation{}, &AgentEvaluationList{})
		return nil
	})
}
