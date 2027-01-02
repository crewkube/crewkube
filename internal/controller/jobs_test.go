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
	"maps"
	"slices"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
)

func jobAgent() *crewkubev1beta1.Agent {
	a := testAgent()
	a.Spec.Workload = &crewkubev1beta1.Workload{Mode: crewkubev1beta1.ModeJob}
	a.Spec.Limits = &crewkubev1beta1.Limits{Concurrency: new(int32(2))}
	return a
}

func TestJobModeObjects(t *testing.T) {
	e, err := effectiveConfig(jobAgent(), testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	objs, err := render(e, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]client.Object{}
	for _, o := range objs {
		byName[o.GetObjectKind().GroupVersionKind().Kind+"/"+o.GetName()] = o
	}
	serving := byName["Deployment/helper"].(*appsv1.Deployment).Spec.Template
	if len(serving.Spec.Containers) != 1 || serving.Spec.Containers[0].Args[0] != "-accept-only" ||
		len(serving.Spec.InitContainers) != 0 || serving.Labels[labelServing] != "true" {
		t.Errorf("serving replicas: %+v", serving)
	}
	if sel := byName["Service/helper"].(*corev1.Service).Spec.Selector; sel[labelServing] != "true" || sel[labelAgent] != "helper" {
		t.Errorf("the Service selects %v, want the serving replicas only", sel)
	}
	tmpl := byName["PodTemplate/helper-run"].(*corev1.PodTemplate)
	pod := tmpl.Template.Spec
	if pod.RestartPolicy != corev1.RestartPolicyNever || len(pod.Containers) != 1 || pod.Containers[0].Name != "crewkube-gate" {
		t.Fatalf("run Pod: %+v", pod)
	}
	runner := pod.InitContainers[len(pod.InitContainers)-1]
	if runner.Name != "runner" || runner.RestartPolicy == nil || *runner.RestartPolicy != corev1.ContainerRestartPolicyAlways ||
		runner.Lifecycle != nil {
		t.Errorf("the runner is a sidecar, stopped after the gate without a preStop sleep: %+v", runner)
	}
	if runner.LivenessProbe.HTTPGet.Port.IntVal != 8080 {
		t.Errorf("the runner's probe names port %v; the runner declares none", runner.LivenessProbe.HTTPGet.Port)
	}
	if tmpl.Template.Labels[labelServing] != "" || tmpl.Template.Labels[labelAgent] != "helper" ||
		tmpl.Labels[labelRunTemplate] != "true" || tmpl.Annotations[annotationConcurrency] != "2" {
		t.Errorf("run template: %v %v %v", tmpl.Labels, tmpl.Annotations, tmpl.Template.Labels)
	}

	e, _ = effectiveConfig(testAgent(), testProvider(), nil, "r")
	objs, _ = render(e, testCluster)
	for _, o := range objs {
		if _, ok := o.(*corev1.PodTemplate); ok {
			t.Error("a Deployment mode agent has a run template")
		}
		if svc, ok := o.(*corev1.Service); ok && len(svc.Spec.Selector) != 1 {
			t.Errorf("a Deployment mode agent's Service selects %v", svc.Spec.Selector)
		}
	}
}

// TestJobDispatcher: queued runs get a Job each, oldest first, up to the concurrency; a run with a Job
// gets no second one, and a finished Job frees a slot.
func TestJobDispatcher(t *testing.T) {
	e, _ := effectiveConfig(jobAgent(), testProvider(), nil, "r")
	tmpl := runTemplate(e, testCluster)
	tmpl.UID = "template-uid"
	now := time.Now()
	run := func(name, phase string, age time.Duration) client.Object {
		r := &crewkubev1beta1.AgentRun{}
		r.Name, r.Namespace, r.CreationTimestamp = name, "shop", metav1.NewTime(now.Add(-age))
		r.Labels = map[string]string{crewkubev1beta1.RunLabelAgent: "helper", gate.RunLabelPhase: phase}
		return r
	}
	c := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(tmpl,
		run("aaa", "Accepted", 3*time.Minute), run("bbb", "Accepted", 2*time.Minute), run("ccc", "Accepted", time.Minute),
		run("ddd", "Running", 4*time.Minute)).Build()
	d := &JobDispatcher{Client: c, APIReader: c}
	jobs := func() map[string]*batchv1.Job {
		var list batchv1.JobList
		if err := c.List(t.Context(), &list); err != nil {
			t.Fatal(err)
		}
		m := map[string]*batchv1.Job{}
		for i := range list.Items {
			m[list.Items[i].Name] = &list.Items[i]
		}
		return m
	}
	for range 2 { // the second round changes nothing
		if err := d.dispatch(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	got := jobs()
	if len(got) != 2 || got["run-aaa"] == nil || got["run-bbb"] == nil {
		t.Fatalf("jobs: %v, want the two oldest queued runs", slices.Collect(maps.Keys(got)))
	}
	j := got["run-aaa"]
	gateArgs := j.Spec.Template.Spec.Containers[0].Args
	if len(gateArgs) != 2 || gateArgs[1] != "aaa" || j.Spec.Template.Labels[labelRun] != "aaa" ||
		*j.Spec.TTLSecondsAfterFinished != runJobTTL || *j.Spec.BackoffLimit != 0 || j.OwnerReferences[0].UID != "template-uid" {
		t.Errorf("Job: %+v", j)
	}

	j.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}
	if err := c.Status().Update(t.Context(), j); err != nil {
		t.Fatal(err)
	}
	if err := d.dispatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := jobs(); len(got) != 3 || got["run-ccc"] == nil {
		t.Errorf("after one finished: %v", slices.Collect(maps.Keys(got)))
	}
}

// TestJobDispatcherReadsPastTheCache: Jobs the cache does not show yet still count, so a lagging cache
// never starts more runs than the agent's concurrency.
func TestJobDispatcherReadsPastTheCache(t *testing.T) {
	e, _ := effectiveConfig(jobAgent(), testProvider(), nil, "r")
	tmpl := runTemplate(e, testCluster)
	queued := func(name string) client.Object {
		r := &crewkubev1beta1.AgentRun{}
		r.Name, r.Namespace = name, "shop"
		r.Labels = map[string]string{crewkubev1beta1.RunLabelAgent: "helper", gate.RunLabelPhase: "Accepted"}
		return r
	}
	running := func(run string) client.Object { return runJob(tmpl, run) }
	cached := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(tmpl, queued("aaa"), queued("bbb"), queued("ccc")).Build()
	api := fake.NewClientBuilder().WithScheme(testScheme()).WithObjects(tmpl, queued("aaa"), queued("bbb"), queued("ccc"),
		running("aaa"), running("bbb")).Build()
	if err := (&JobDispatcher{Client: cached, APIReader: api}).dispatch(t.Context()); err != nil {
		t.Fatal(err)
	}
	var list batchv1.JobList
	if err := cached.List(t.Context(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Errorf("created %d Jobs while two of a concurrency of two run", len(list.Items))
	}
}

var _ = Describe("Job mode", func() {
	It("refuses an interface with a session", func() {
		a := sessionAgent()
		a.Namespace = newNamespace()
		a.Spec.Workload = &crewkubev1beta1.Workload{Mode: crewkubev1beta1.ModeJob}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("a Job agent answers asynchronous runs only")))
	})

	It("keeps a run template while in Job mode and removes it after", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Spec.Workload = &crewkubev1beta1.Workload{Mode: crewkubev1beta1.ModeJob}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		template := func() error {
			return k8sClient.Get(ctx, types.NamespacedName{Namespace: ns, Name: "helper-run"}, &corev1.PodTemplate{})
		}
		Eventually(template).Should(Succeed())
		Eventually(func() int {
			if d := deploymentOf(ns)(); d != nil {
				return len(d.Spec.Template.Spec.Containers)
			}
			return 0
		}).Should(Equal(1))

		Expect(k8sClient.Get(ctx, client.ObjectKeyFromObject(a), a)).To(Succeed())
		a.Spec.Workload = nil
		Expect(k8sClient.Update(ctx, a)).To(Succeed())
		Eventually(func() bool { return apierrors.IsNotFound(template()) }).Should(BeTrue())
	})
})
