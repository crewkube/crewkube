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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/gate"
)

func TestOnDemandObjects(t *testing.T) {
	a := testAgent()
	a.Spec.Workload = &crewkubev1alpha1.Workload{Mode: crewkubev1alpha1.ModeOnDemand,
		OnDemand: &crewkubev1alpha1.OnDemand{MaxReplicas: new(int32(3)), IdleTimeout: &metav1.Duration{Duration: time.Minute}}}
	e, err := effectiveConfig(a, testProvider(), nil, "r")
	if err != nil {
		t.Fatal(err)
	}
	e.onDemand.kedaNamespace, e.onDemand.queueURL = "keda", "http://runs:8090"
	e.onDemand.interceptor = []string{"10.0.0.7"}
	objs, err := render(e, testCluster)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]client.Object{}
	for _, o := range objs {
		byName[o.GetObjectKind().GroupVersionKind().Kind+"/"+o.GetName()] = o
	}
	svc := byName["Service/helper"].(*corev1.Service)
	if svc.Spec.Selector != nil || svc.Spec.Ports[0].TargetPort.IntVal != interceptorPort {
		t.Errorf("agent Service = %+v, want no selector and the interceptor's port", svc)
	}
	slice := byName["EndpointSlice/helper-interceptor"].(*discoveryv1.EndpointSlice)
	if slice.Labels[discoveryv1.LabelServiceName] != "helper" || slice.Endpoints[0].Addresses[0] != "10.0.0.7" {
		t.Errorf("EndpointSlice = %+v", slice)
	}
	if byName["Service/helper-pods"].(*corev1.Service).Spec.Selector[labelAgent] != "helper" {
		t.Error("the Pods' Service selects the agent's Pods")
	}
	if _, ok := byName["Deployment/helper"]; !ok {
		t.Fatal("no Deployment")
	}
	route := byName["InterceptorRoute/helper"].(*unstructured.Unstructured)
	target, _, _ := unstructured.NestedString(route.Object, "spec", "target", "service")
	if target != "helper-pods" {
		t.Errorf("route target = %q", target)
	}
	scaled := byName["ScaledObject/helper"].(*unstructured.Unstructured)
	maxR, _, _ := unstructured.NestedInt64(scaled.Object, "spec", "maxReplicaCount")
	cooldown, _, _ := unstructured.NestedInt64(scaled.Object, "spec", "cooldownPeriod")
	triggers, _, _ := unstructured.NestedSlice(scaled.Object, "spec", "triggers")
	if maxR != 3 || cooldown != 60 || len(triggers) != 2 {
		t.Errorf("ScaledObject max %d cooldown %d triggers %d, want 3 60 2", maxR, cooldown, len(triggers))
	}
	if url := triggers[1].(map[string]any)["metadata"].(map[string]any)["url"]; url != "http://runs:8090/v1/runs/shop/helper" {
		t.Errorf("metrics-api url = %v", url)
	}
	if obj, err := toUnstructured(scaled); err != nil || obj.GetName() != "helper" {
		t.Errorf("server-side apply form: %v", err)
	}
}

// testScheme has the core kinds and CrewKube's, for fake clients.
func testScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(s)
	_ = crewkubev1alpha1.AddToScheme(s)
	return s
}

func TestEgressToOnDemandPeer(t *testing.T) {
	s := testScheme()
	peer := testAgent()
	peer.Name = "lazy"
	peer.Spec.Workload = &crewkubev1alpha1.Workload{Mode: crewkubev1alpha1.ModeOnDemand}
	interceptor := &corev1.Service{}
	interceptor.Namespace, interceptor.Name = "keda", interceptorService
	interceptor.Spec.Selector = map[string]string{"app": "interceptor"}
	reader := fake.NewClientBuilder().WithScheme(s).WithObjects(peer, interceptor).Build()
	peers, err := egressPeers(t.Context(), reader, "shop", "keda",
		[]destination{{url: "http://lazy.shop.svc/v1", pods: map[string]string{labelAgent: "lazy"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(peers) != 2 || peers[1].NamespaceSelector == nil || peers[1].PodSelector.MatchLabels["app"] != "interceptor" {
		t.Errorf("peers = %+v, want the agent's Pods and the interceptor's in namespace keda", peers)
	}
}

func TestRunCounts(t *testing.T) {
	s := testScheme()
	run := func(name, agent, phase string) client.Object {
		r := &crewkubev1alpha1.AgentRun{}
		r.Name, r.Namespace = name, "shop"
		r.Labels = map[string]string{crewkubev1alpha1.RunLabelAgent: agent, gate.RunLabelPhase: phase}
		return r
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(run("a", "helper", "Accepted"), run("b", "helper", "Running"),
		run("c", "helper", "Succeeded"), run("d", "other", "Accepted")).Build()
	rec := httptest.NewRecorder()
	RunCounts(c, c).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/runs/shop/helper", nil))
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"runs":2}` {
		t.Errorf("got %d %s, want 200 {\"runs\":2}", rec.Code, rec.Body)
	}
}

var _ = Describe("OnDemand", func() {
	It("does not roll out without KEDA and says so", func() {
		ns := newNamespace()
		Expect(k8sClient.Create(ctx, provider(ns))).To(Succeed())
		a := agent(ns)
		a.Spec.Workload = &crewkubev1alpha1.Workload{Mode: crewkubev1alpha1.ModeOnDemand}
		Expect(k8sClient.Create(ctx, a)).To(Succeed())
		Eventually(condition(ns, condResolvedRefs)).Should(hasReason(metav1.ConditionFalse, reasonOnDemandMissing))
		Expect(deploymentOf(ns)()).To(BeNil())
	})

	It("refuses replicas with mode OnDemand", func() {
		a := agent(newNamespace())
		a.Spec.Workload = &crewkubev1alpha1.Workload{Mode: crewkubev1alpha1.ModeOnDemand, Replicas: new(int32(2))}
		Expect(k8sClient.Create(ctx, a)).To(MatchError(ContainSubstring("onDemand.maxReplicas")))
	})
})
