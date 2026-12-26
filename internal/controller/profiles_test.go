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

package controller

import (
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
)

// TestMergeProfile: the Agent's own values win field by field, nested objects merge, lists replace, and
// sections a profile may not set stay the Agent's.
func TestMergeProfile(t *testing.T) {
	spec := crewkubev1alpha1.AgentSpec{
		Instructions: "Route tickets.",
		Limits:       &crewkubev1alpha1.Limits{Budget: &crewkubev1alpha1.Budget{MaxModelCalls: new(int32(5))}},
		Workload: &crewkubev1alpha1.Workload{Resources: &crewkubev1alpha1.WorkloadResources{
			Runner: &corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")}}}},
	}
	profile := crewkubev1alpha1.AgentProfileSpec{
		Model: &crewkubev1alpha1.ModelRef{Provider: "local", Name: "qwen3:4b"},
		Limits: &crewkubev1alpha1.Limits{Concurrency: new(int32(8)), Budget: &crewkubev1alpha1.Budget{
			MaxModelCalls: new(int32(20)), MaxDuration: &metav1.Duration{Duration: 30 * time.Second}}},
		Workload: &crewkubev1alpha1.Workload{Resources: &crewkubev1alpha1.WorkloadResources{
			Runner: &corev1.ResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("96Mi")}}}},
	}
	if err := mergeProfile(&spec, &profile); err != nil {
		t.Fatal(err)
	}
	b := spec.Limits.Budget
	switch {
	case spec.Model.Provider != "local" || spec.Model.Name != "qwen3:4b":
		t.Errorf("model from the profile: %+v", spec.Model)
	case *spec.Limits.Concurrency != 8 || *b.MaxModelCalls != 5 || b.MaxDuration.Duration != 30*time.Second:
		t.Errorf("limits, the Agent's maxModelCalls wins: %+v %+v", spec.Limits, b)
	case spec.Workload.Resources.Runner.Requests.Memory().String() != "96Mi" ||
		spec.Workload.Resources.Runner.Limits.Memory().String() != "256Mi":
		t.Errorf("resources merge per field: %+v", spec.Workload.Resources.Runner)
	case spec.Instructions != "Route tickets.":
		t.Errorf("instructions: %q", spec.Instructions)
	}
}
