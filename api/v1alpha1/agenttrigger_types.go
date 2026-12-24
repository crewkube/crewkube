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

// TriggerOverlap says what happens when a scheduled time comes while the previous run is still going.
// +kubebuilder:validation:Enum=Skip;Allow
type TriggerOverlap string

const (
	// OverlapSkip skips the time.
	OverlapSkip TriggerOverlap = "Skip"
	// OverlapAllow starts another run.
	OverlapAllow TriggerOverlap = "Allow"
)

// AgentTriggerSpec calls one interface of one Agent on a schedule, with the trigger's own identity.
type AgentTriggerSpec struct {
	// Schedule in cron format, such as "0 6 * * *".
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	Schedule string `json:"schedule"`

	// TimeZone of the schedule, such as Europe/Berlin. Default UTC.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	TimeZone string `json:"timeZone,omitempty"`

	// Target is the interface called.
	Target TriggerTarget `json:"target"`

	// Input is the call's input: literal JSON, or values written exactly "${expr}" in CEL over trigger.name
	// and trigger.scheduledTime (RFC 3339). Default {}.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	Input *apiextensionsv1.JSON `json:"input,omitempty"`

	// Overlap: Skip (default) skips a time while the previous run is going; Allow starts another run.
	// +optional
	// +kubebuilder:default=Skip
	Overlap TriggerOverlap `json:"overlap,omitempty"`

	// Suspend stops new calls; a run that is going finishes.
	// +optional
	Suspend bool `json:"suspend,omitempty"`
}

// TriggerTarget is one interface of an Agent of the trigger's namespace.
type TriggerTarget struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=63
	Agent string `json:"agent"`

	// Interface name. Default ask.
	// +optional
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9-]{0,62}$`
	Interface string `json:"interface,omitempty"`

	// Version of the interface. Default v1.
	// +optional
	// +kubebuilder:validation:Pattern=`^v[0-9]{1,4}$`
	Version string `json:"version,omitempty"`
}

// AgentTriggerStatus is the observed state of an AgentTrigger.
type AgentTriggerStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// LastScheduleTime is the last time a call was started.
	// +optional
	LastScheduleTime *metav1.Time `json:"lastScheduleTime,omitempty"`

	// LastRun is the run of the last call that ended.
	// +optional
	LastRun *TriggerRun `json:"lastRun,omitempty"`

	// Conditions: Ready once the target exists and admits the trigger and the input is valid.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// TriggerRun is one call's run.
type TriggerRun struct {
	// ID of the run; read it with GET /v1/runs/{id} as the trigger's caller.
	// +optional
	ID string `json:"id,omitempty"`

	// Status: the run's phase, or Failed when the call did not start one.
	Status RunPhase `json:"status"`

	// ScheduledTime the call was for.
	// +optional
	ScheduledTime *metav1.Time `json:"scheduledTime,omitempty"`

	// Error of a failed run or call.
	// +optional
	Error string `json:"error,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Schedule",type=string,JSONPath=`.spec.schedule`
// +kubebuilder:printcolumn:name="Agent",type=string,JSONPath=`.spec.target.agent`
// +kubebuilder:printcolumn:name="Last",type=string,JSONPath=`.status.lastRun.status`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// AgentTrigger calls an Agent's interface on a schedule.
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 52",message="an AgentTrigger name has at most 52 characters, as a CronJob name"
type AgentTrigger struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec AgentTriggerSpec `json:"spec"`

	// +optional
	Status AgentTriggerStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AgentTriggerList contains a list of AgentTrigger.
type AgentTriggerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []AgentTrigger `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &AgentTrigger{}, &AgentTriggerList{})
		return nil
	})
}
