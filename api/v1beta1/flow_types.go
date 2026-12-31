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
	"k8s.io/apimachinery/pkg/util/intstr"
)

// FlowEngine runs a Flow's runs.
// +kubebuilder:validation:Enum=crewkube;argo
type FlowEngine string

const (
	// EngineCrewKube is the built-in flow engine.
	EngineCrewKube FlowEngine = "crewkube"
	// EngineArgo hands the Flow to Argo Workflows.
	EngineArgo FlowEngine = "argo"
)

// FlowSpec is a fixed set of steps, their order, and who may start a run.
type FlowSpec struct {
	// Engine that runs the Flow. Default crewkube.
	// +optional
	// +kubebuilder:default=crewkube
	Engine FlowEngine `json:"engine,omitempty"`

	// AllowedCallers may start a run over HTTP, as for an interface. Creating a
	// FlowRun with kubectl needs RBAC instead.
	// +optional
	// +kubebuilder:validation:MaxItems=64
	// +kubebuilder:validation:XValidation:rule="self.all(c, !has(c.issuer))",message="a Flow admits no callers with tokens of an issuer"
	AllowedCallers []Caller `json:"allowedCallers,omitempty"`

	// InputSchema is the JSON Schema 2020-12 the flow input must match. Default: any object.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	InputSchema *apiextensionsv1.JSON `json:"inputSchema,omitempty"`

	// Steps of the Flow. Steps without a dependency between them run in parallel.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	// +listType=map
	// +listMapKey=name
	Steps []FlowStep `json:"steps"`

	// Output of a run: literal JSON, or values written exactly "${expr}" in CEL over flow.input and
	// steps. Default: the output of the last step listed.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	Output *apiextensionsv1.JSON `json:"output,omitempty"`

	// Retention is how long a finished run and its outputs are kept. Default 168h, at most 168h.
	// +optional
	Retention *metav1.Duration `json:"retention,omitempty"`
}

// FlowStep calls an agent interface or a Service, routes to one of several, or waits for approval.
// +kubebuilder:validation:XValidation:rule="[has(self.call), has(self.route), has(self.approval)].exists_one(x, x)",message="a step has exactly one of call, route, or approval"
// +kubebuilder:validation:XValidation:rule="!has(self.approval) || (!has(self.forEach) && !has(self.evaluate) && !has(self.input))",message="an approval step has no forEach, evaluate, or input"
type FlowStep struct {
	// Name of the step; CEL reads its output as steps.<name>.output.
	// +kubebuilder:validation:Pattern=`^[a-z][a-zA-Z0-9]{0,62}$`
	Name string `json:"name"`

	// DependsOn lists steps that end before this one starts. A skipped step counts as ended.
	// +optional
	// +kubebuilder:validation:MaxItems=20
	// +listType=set
	DependsOn []string `json:"dependsOn,omitempty"`

	// When is a CEL expression; false skips the step.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	When string `json:"when,omitempty"`

	// Call is one target.
	// +optional
	Call *StepTarget `json:"call,omitempty"`

	// Route calls one of several targets, chosen by a CEL expression.
	// +optional
	Route *StepRoute `json:"route,omitempty"`

	// Approval pauses the run until an approver approves or rejects the step.
	// +optional
	Approval *StepApproval `json:"approval,omitempty"`

	// ForEach is a CEL expression yielding a list; the step runs once per item, with item and index in
	// its input. steps.<name>.outputs holds the outputs in item order.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	ForEach string `json:"forEach,omitempty"`

	// MaxItems bounds the forEach list; a longer list fails the step (TooManyItems). Default 20, at most 50.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=50
	MaxItems *int32 `json:"maxItems,omitempty"`

	// MaxParallel is how many items run at once. Default 5.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=20
	MaxParallel *int32 `json:"maxParallel,omitempty"`

	// ContinueOnError keeps a forEach step going when an item fails: its output is null and its error is
	// in steps.<name>.errors.
	// +optional
	ContinueOnError bool `json:"continueOnError,omitempty"`

	// Evaluate judges each output and runs the step again with feedback until it is accepted.
	// +optional
	Evaluate *StepEvaluate `json:"evaluate,omitempty"`

	// Input of the call: literal JSON, or values written exactly "${expr}" in CEL over flow.input, steps,
	// item, index, and attempt. Default {}.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	Input *apiextensionsv1.JSON `json:"input,omitempty"`

	// Timeout of one call. Default 5m.
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`

	// Retries of a failed call, each with its own idempotency key. Default 0: a service that does not
	// deduplicate on the key must not be retried.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=5
	Retries *int32 `json:"retries,omitempty"`
}

// StepTarget is an interface of an Agent, or one HTTP operation of a Service, of the Flow's namespace.
// +kubebuilder:validation:XValidation:rule="has(self.agent) != has(self.service)",message="a target names exactly one of agent or service"
// +kubebuilder:validation:XValidation:rule="!has(self.service) || (has(self.port) && has(self.path))",message="a service target needs port and path"
type StepTarget struct {
	// Agent called; the Flow calls it with its own ServiceAccount (allowedCallers entry flow: <name>).
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Agent string `json:"agent,omitempty"`

	// Interface name. Default ask.
	// +optional
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9-]{0,62}$`
	Interface string `json:"interface,omitempty"`

	// Version of the interface. Default v1.
	// +optional
	// +kubebuilder:validation:Pattern=`^v[0-9]{1,4}$`
	Version string `json:"version,omitempty"`

	// Service called: the step input is the JSON body, the JSON response its output.
	// +optional
	// +kubebuilder:validation:MaxLength=63
	Service string `json:"service,omitempty"`

	// Port of the Service, by number or name.
	// +optional
	Port *intstr.IntOrString `json:"port,omitempty"`

	// Method of the operation. Default POST. With GET the arguments are the query string, one parameter per
	// property (strings, numbers, booleans, or arrays of those), and there is no body.
	// +optional
	// +kubebuilder:validation:Enum=GET;POST;PUT;PATCH
	Method string `json:"method,omitempty"`

	// Path of the operation, such as /v1/incidents.
	// +optional
	// +kubebuilder:validation:Pattern=`^/[A-Za-z0-9._~!$&'()*+,;=:@/%-]*$`
	// +kubebuilder:validation:MaxLength=1024
	Path string `json:"path,omitempty"`
}

// StepRoute calls exactly one target: the case named by the value of on, otherwise default.
type StepRoute struct {
	// On is a CEL expression whose string value names the case.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	On string `json:"on"`

	// Cases by value.
	// +kubebuilder:validation:MinProperties=1
	// +kubebuilder:validation:MaxProperties=20
	Cases map[string]StepTarget `json:"cases"`

	// Default is called when no case matches; without it, an unmatched value fails the step (NoRoute).
	// +optional
	Default *StepTarget `json:"default,omitempty"`
}

// ExhaustedAction says what happens when evaluate runs out of attempts.
// +kubebuilder:validation:Enum=Fail;UseLast
type ExhaustedAction string

const (
	// ExhaustedFail fails the step (NotAccepted).
	ExhaustedFail ExhaustedAction = "Fail"
	// ExhaustedUseLast passes the last output on, marked as not accepted.
	ExhaustedUseLast ExhaustedAction = "UseLast"
)

// StepEvaluate is the evaluator-optimizer pattern: a judge accepts each output or gives feedback.
type StepEvaluate struct {
	// Call is the evaluator; without it, accept is checked over the step's own output.
	// +optional
	Call *StepTarget `json:"call,omitempty"`

	// Input of the evaluator, with attempt.output the output judged.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	Input *apiextensionsv1.JSON `json:"input,omitempty"`

	// Accept is a CEL expression over evaluation (the evaluator's output, or the step's own without call).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=1024
	Accept string `json:"accept"`

	// Feedback is a CEL expression over evaluation, given to the next attempt as attempt.feedback.
	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Feedback string `json:"feedback,omitempty"`

	// MaxAttempts bounds the loop. Default 3, at most 5.
	// +optional
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=5
	MaxAttempts *int32 `json:"maxAttempts,omitempty"`

	// OnExhausted: Fail (default) or UseLast.
	// +optional
	// +kubebuilder:default=Fail
	OnExhausted ExhaustedAction `json:"onExhausted,omitempty"`
}

// StepApproval pauses the run until an approver decides.
type StepApproval struct {
	// Approvers are Kubernetes users or groups; one of them approves or rejects through the FlowRun.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=20
	Approvers []Approver `json:"approvers"`

	// Timeout fails the step (ApprovalTimeout) when nobody decided in time. Default: the run's retention.
	// +optional
	Timeout *metav1.Duration `json:"timeout,omitempty"`
}

// Approver is one Kubernetes user or group.
// +kubebuilder:validation:XValidation:rule="has(self.user) != has(self.group)",message="an approver names exactly one of user or group"
type Approver struct {
	// +optional
	// +kubebuilder:validation:MaxLength=253
	User string `json:"user,omitempty"`

	// +optional
	// +kubebuilder:validation:MaxLength=253
	Group string `json:"group,omitempty"`
}

// FlowStatus is the observed state of a Flow.
type FlowStatus struct {
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// URL starts a run over HTTP: POST the flow input.
	// +optional
	URL string `json:"url,omitempty"`

	// ServiceAccount the Flow calls with.
	// +optional
	ServiceAccount string `json:"serviceAccount,omitempty"`

	// Conditions: Ready once every step is valid and every target exists and admits the Flow.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Engine",type=string,JSONPath=`.spec.engine`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Reason",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].reason`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Flow runs agents and services in a fixed order, in parallel, or with human approval.
// +kubebuilder:validation:XValidation:rule="self.metadata.name.size() <= 58",message="a Flow name has at most 58 characters, as its ServiceAccount flow-<name>"
type Flow struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec FlowSpec `json:"spec"`

	// +optional
	Status FlowStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// FlowList contains a list of Flow.
type FlowList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Flow `json:"items"`
}

// FlowRunSpec is one execution of a Flow. Only approvals may change after creation.
type FlowRunSpec struct {
	// Flow of the run's namespace.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=58
	Flow string `json:"flow"`

	// Input of the run, flow.input in expressions.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	Input *apiextensionsv1.JSON `json:"input,omitempty"`

	// User is the run's user context, passed to every step. With kubectl it can only be the requesting
	// Kubernetes user, with issuer kubernetes.
	// +optional
	User *FlowRunUser `json:"user,omitempty"`

	// Approvals given; entries are only added, each by the approver it names.
	// +optional
	// +kubebuilder:validation:MaxItems=20
	Approvals []FlowApproval `json:"approvals,omitempty"`
}

// FlowRunUser is the end user a run acts for.
type FlowRunUser struct {
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Username string `json:"username"`

	// +optional
	// +kubebuilder:validation:MaxLength=253
	Issuer string `json:"issuer,omitempty"`
}

// ApprovalDecision approves or rejects a step.
// +kubebuilder:validation:Enum=Approve;Reject
type ApprovalDecision string

const (
	// Approve lets the run go on.
	Approve ApprovalDecision = "Approve"
	// Reject fails the step (Rejected).
	Reject ApprovalDecision = "Reject"
)

// FlowApproval is one approver's decision on one waiting step.
type FlowApproval struct {
	// +kubebuilder:validation:Pattern=`^[a-z][a-zA-Z0-9]{0,62}$`
	Step string `json:"step"`

	Decision ApprovalDecision `json:"decision"`

	// +optional
	// +kubebuilder:validation:MaxLength=1024
	Reason string `json:"reason,omitempty"`

	// User is the approver: the admission webhook refuses any name but the requesting user's.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	User string `json:"user"`
}

// FlowRunPhase is where a run stands.
// +kubebuilder:validation:Enum=Pending;Running;AwaitingApproval;Succeeded;Failed
type FlowRunPhase string

const (
	FlowRunPending          FlowRunPhase = "Pending"
	FlowRunRunning          FlowRunPhase = "Running"
	FlowRunAwaitingApproval FlowRunPhase = "AwaitingApproval"
	FlowRunSucceeded        FlowRunPhase = "Succeeded"
	FlowRunFailed           FlowRunPhase = "Failed"
)

// Finished says whether the run has ended.
func (p FlowRunPhase) Finished() bool { return p == FlowRunSucceeded || p == FlowRunFailed }

// StepPhase is where a step stands.
// +kubebuilder:validation:Enum=Pending;Running;AwaitingApproval;Succeeded;Failed;Skipped
type StepPhase string

const (
	StepPending          StepPhase = "Pending"
	StepRunning          StepPhase = "Running"
	StepAwaitingApproval StepPhase = "AwaitingApproval"
	StepSucceeded        StepPhase = "Succeeded"
	StepFailed           StepPhase = "Failed"
	StepSkipped          StepPhase = "Skipped"
)

// Ended says whether the step has ended; a skipped step has.
func (p StepPhase) Ended() bool { return p == StepSucceeded || p == StepFailed || p == StepSkipped }

// FlowRunStatus is the observed state of a FlowRun. Step outputs are in the Secret named in outputs,
// readable only by the flow engine.
type FlowRunStatus struct {
	// +optional
	Phase FlowRunPhase `json:"phase,omitempty"`

	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`

	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	// FlowGeneration is the generation of the Flow the run started with. The built-in engine keeps
	// running that version when the Flow changes during the run.
	// +optional
	FlowGeneration int64 `json:"flowGeneration,omitempty"`

	// Steps in the Flow's order.
	// +optional
	// +listType=map
	// +listMapKey=name
	Steps []FlowStepStatus `json:"steps,omitempty"`

	// Calls made so far, retries and attempts included.
	// +optional
	Calls int32 `json:"calls,omitempty"`

	// Outputs is the Secret holding step outputs and the run's output.
	// +optional
	Outputs string `json:"outputs,omitempty"`

	// Error of a failed run: the failed step and its reason.
	// +optional
	Error string `json:"error,omitempty"`
}

// FlowStepStatus is one step of a run.
type FlowStepStatus struct {
	Name string `json:"name"`

	Phase StepPhase `json:"phase"`

	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`

	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	// Case a route step took.
	// +optional
	Case string `json:"case,omitempty"`

	// Items of a forEach step.
	// +optional
	Items int32 `json:"items,omitempty"`

	// Attempts of an evaluate step (the last item's).
	// +optional
	Attempts int32 `json:"attempts,omitempty"`

	// Accepted is false when evaluate ran out of attempts and onExhausted is UseLast.
	// +optional
	Accepted *bool `json:"accepted,omitempty"`

	// Revisions are the configuration digests of the agent revisions that served the step's calls.
	// +optional
	// +listType=set
	Revisions []string `json:"revisions,omitempty"`

	// ApprovedBy is the approver who decided.
	// +optional
	ApprovedBy string `json:"approvedBy,omitempty"`

	// Runs are the agent runs the step's calls started, oldest first; on the argo engine they appear
	// once the step has ended. Their timelines and artifacts are read through the Flow's endpoint.
	// +optional
	// +listType=atomic
	Runs []FlowStepRun `json:"runs,omitempty"`

	// Reason a step failed: NoRoute, TooManyItems, NotAccepted, Rejected, ApprovalTimeout, Timeout,
	// CallFailed, InvalidExpression.
	// +optional
	Reason string `json:"reason,omitempty"`

	// +optional
	Message string `json:"message,omitempty"`
}

// FlowStepRun is an agent run one of a step's calls started.
type FlowStepRun struct {
	Agent string `json:"agent"`

	Interface string `json:"interface"`

	Version string `json:"version"`

	// ID is the run's ID at the agent.
	ID string `json:"id"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Flow",type=string,JSONPath=`.spec.flow`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Error",type=string,JSONPath=`.status.error`,priority=1
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// FlowRun is one execution of a Flow.
type FlowRun struct {
	metav1.TypeMeta `json:",inline"`

	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// +required
	Spec FlowRunSpec `json:"spec"`

	// +optional
	Status FlowRunStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// FlowRunList contains a list of FlowRun.
type FlowRunList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []FlowRun `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Flow{}, &FlowList{}, &FlowRun{}, &FlowRunList{})
		return nil
	})
}
