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
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

const commandFlow = "flow"

var flowRuns = crewkubev1alpha1.GroupVersion.WithResource("flowruns")

// whoami is the requesting Kubernetes user, the only user a FlowRun created or approved by it may name
// (proposal 0005 §2.1, §2.3).
func whoami(ctx context.Context, o *options) (dynamic.NamespaceableResourceInterface, string, error) {
	cfg, clients, err := connect(o)
	if err != nil {
		return nil, "", err
	}
	review, err := clients.AuthenticationV1().SelfSubjectReviews().Create(ctx, &authenticationv1.SelfSubjectReview{},
		metav1.CreateOptions{})
	if err != nil {
		return nil, "", fmt.Errorf("who you are: %w", err)
	}
	client, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, "", err
	}
	return client.Resource(flowRuns), review.Status.UserInfo.Username, nil
}

// flowRun creates a FlowRun of the Flow as the requesting user and, with --wait, follows it. It answers
// the exit code: 0 succeeded (or created), 1 failed, 2 could not run.
func flowRun(ctx context.Context, o *options, stdout io.Writer) (int, error) {
	res, user, err := whoami(ctx, o)
	if err != nil {
		return exitError, err
	}
	input := o.flowInput
	if input == "" {
		input = "{}"
	}
	var obj map[string]any
	if json.Unmarshal([]byte(input), &obj) != nil {
		return exitError, fmt.Errorf("--input is not a JSON object: %s", input)
	}
	run := &crewkubev1alpha1.FlowRun{
		APIVersion: crewkubev1alpha1.GroupVersion.String(), Kind: "FlowRun",
		GenerateName: o.flow + "-", Namespace: o.namespace,
		Spec: crewkubev1alpha1.FlowRunSpec{Flow: o.flow, Input: &apiextensionsv1.JSON{Raw: []byte(input)},
			User: &crewkubev1alpha1.FlowRunUser{Username: user, Issuer: "kubernetes"}},
	}
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(run)
	if err != nil {
		return exitError, err
	}
	created, err := res.Namespace(o.namespace).Create(ctx, &unstructured.Unstructured{Object: u}, metav1.CreateOptions{})
	if err != nil {
		return exitError, fmt.Errorf("FlowRun of Flow %s: %w", o.flow, err)
	}
	name := created.GetName()
	_, _ = fmt.Fprintf(stdout, "flowrun/%s created\n", name)
	if !o.wait {
		return exitPassed, nil
	}
	for {
		got, err := getRun(ctx, res, o.namespace, name)
		if err != nil {
			return exitError, err
		}
		if got.Status.Phase.Finished() {
			printRun(got, stdout)
			if got.Status.Phase == crewkubev1alpha1.FlowRunSucceeded {
				return exitPassed, nil
			}
			return exitFailed, nil
		}
		select {
		case <-ctx.Done():
			printRun(got, stdout)
			return exitError, fmt.Errorf("flowrun/%s has not ended: %w", name, ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}
}

// flowApprove adds the requesting user's decision on a waiting step; the webhook checks the user is one
// of the step's approvers.
func flowApprove(ctx context.Context, o *options, stdout io.Writer) error {
	res, user, err := whoami(ctx, o)
	if err != nil {
		return err
	}
	run, err := getRun(ctx, res, o.namespace, o.run)
	if err != nil {
		return err
	}
	decision := crewkubev1alpha1.Approve
	if o.reject {
		decision = crewkubev1alpha1.Reject
	}
	run.Spec.Approvals = append(run.Spec.Approvals,
		crewkubev1alpha1.FlowApproval{Step: o.step, Decision: decision, Reason: o.reason, User: user})
	u, err := runtime.DefaultUnstructuredConverter.ToUnstructured(run)
	if err != nil {
		return err
	}
	_, err = res.Namespace(o.namespace).Update(ctx, &unstructured.Unstructured{Object: u}, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("flowrun/%s step %s: %w", o.run, o.step, err)
	}
	_, _ = fmt.Fprintf(stdout, "flowrun/%s step %s: %s by %s\n", o.run, o.step, decision, user)
	return nil
}

func getRun(ctx context.Context, res dynamic.NamespaceableResourceInterface, ns, name string) (
	*crewkubev1alpha1.FlowRun, error) {
	u, err := res.Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	var run crewkubev1alpha1.FlowRun
	return &run, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &run)
}

// printRun prints a run's phase and its steps; outputs stay in the engine's Secret.
func printRun(run *crewkubev1alpha1.FlowRun, stdout io.Writer) {
	_, _ = fmt.Fprintf(stdout, "flowrun/%s: %s %s\n", run.Name, run.Status.Phase, run.Status.Error)
	for _, s := range run.Status.Steps {
		line := "  " + s.Name + ": " + string(s.Phase)
		if s.Case != "" {
			line += " (case " + s.Case + ")"
		}
		if s.ApprovedBy != "" {
			line += " by " + s.ApprovedBy
		}
		if s.Reason != "" {
			line += " " + s.Reason + ": " + s.Message
		}
		_, _ = fmt.Fprintln(stdout, line)
	}
}
