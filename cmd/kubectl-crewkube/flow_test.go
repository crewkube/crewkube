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

package main

import (
	"bytes"
	"io"
	"strings"
	"testing"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

func TestParseFlow(t *testing.T) {
	o, err := parse([]string{"flow", "run", "incident", "--input", `{"id":"INC-1"}`, "--wait", "-n", "ops"}, io.Discard)
	if err != nil || o.command != "flow run" || o.flow != "incident" || o.flowInput != `{"id":"INC-1"}` ||
		!o.wait || o.namespace != "ops" {
		t.Fatalf("flow run: %+v %v", o, err)
	}
	o, err = parse(strings.Fields("flow approve incident-x7 approve --reject --reason late"), io.Discard)
	if err != nil || o.command != "flow approve" || o.run != "incident-x7" || o.step != "approve" ||
		!o.reject || o.reason != "late" {
		t.Fatalf("flow approve: %+v %v", o, err)
	}
	for _, bad := range []string{"flow run", "flow approve incident-x7", "flow stop incident"} {
		if _, err := parse(strings.Fields(bad), io.Discard); err == nil {
			t.Errorf("%q: no error", bad)
		}
	}
}

func TestPrintRun(t *testing.T) {
	var b bytes.Buffer
	printRun(&crewkubev1alpha1.FlowRun{Name: "incident-x7", Status: crewkubev1alpha1.FlowRunStatus{
		Phase: crewkubev1alpha1.FlowRunFailed, Error: "step approve: Rejected: rejected by alice: late",
		Steps: []crewkubev1alpha1.FlowStepStatus{
			{Name: "answer", Phase: crewkubev1alpha1.StepSucceeded, Case: "billing"},
			{Name: "approve", Phase: crewkubev1alpha1.StepFailed, ApprovedBy: "alice", Reason: "Rejected", Message: "late"},
		}}}, &b)
	want := "flowrun/incident-x7: Failed step approve: Rejected: rejected by alice: late\n" +
		"  answer: Succeeded (case billing)\n  approve: Failed by alice Rejected: late\n"
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}
