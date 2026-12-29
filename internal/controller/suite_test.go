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
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	// +kubebuilder:scaffold:imports
)

// These tests use Ginkgo (BDD-style Go testing framework). Refer to
// http://onsi.github.io/ginkgo/ to learn more about Ginkgo.

var (
	ctx       context.Context
	cancel    context.CancelFunc
	testEnv   *envtest.Environment
	cfg       *rest.Config
	k8sClient client.Client
	// testRegistry serves registryBlobs (manifests and blobs by digest) to the Skill reconciler.
	testRegistry  *httptest.Server
	registryBlobs sync.Map
	// flowTargetsServer plays the agents and services the flow engine calls.
	flowTargetsServer *flowTargets
)

func TestControllers(t *testing.T) {
	RegisterFailHandler(Fail)

	RunSpecs(t, "Controller Suite")
}

var _ = BeforeSuite(func() {
	// The first reconciles of a suite can take more than the default second on a busy CI runner.
	SetDefaultEventuallyTimeout(10 * time.Second)
	logf.SetLogger(zap.New(zap.WriteTo(GinkgoWriter), zap.UseDevMode(true)))

	ctx, cancel = context.WithCancel(context.TODO())

	var err error
	err = crewkubev1beta1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())

	// +kubebuilder:scaffold:scheme

	By("bootstrapping test environment")
	testEnv = &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases"), filepath.Join("testdata", "crds")},
		ErrorIfCRDPathMissing: true,
	}

	// Retrieve the first found binary directory to allow running tests from IDEs
	if getFirstFoundEnvTestBinaryDir() != "" {
		testEnv.BinaryAssetsDirectory = getFirstFoundEnvTestBinaryDir()
	}

	// cfg is defined in this file globally.
	cfg, err = testEnv.Start()
	Expect(err).NotTo(HaveOccurred())
	Expect(cfg).NotTo(BeNil())

	k8sClient, err = client.New(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).NotTo(HaveOccurred())
	Expect(k8sClient).NotTo(BeNil())

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme.Scheme, Cache: CacheOptions(), Metrics: metricsserver.Options{BindAddress: "0"}})
	Expect(err).NotTo(HaveOccurred())
	Expect((&AgentReconciler{
		Client: mgr.GetClient(), Scheme: mgr.GetScheme(),
		GateImage: "gate:test", RunnerImage: "runner:test", MetricsNamespaces: []string{"monitoring"},
	}).SetupWithManager(mgr)).To(Succeed())
	Expect((&ModelProviderReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), APIReader: mgr.GetAPIReader(),
		GateImage: "gate:test", MetricsNamespaces: []string{"monitoring"},
		// The Helm value modelGateway: replicas stay the default, resources are set.
		GatewaySize: GatewaySize{Resources: resources("100m", "96Mi")}}).SetupWithManager(mgr)).To(Succeed())
	testRegistry = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := registryBlobs.Load(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:])
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b.([]byte))
	}))
	// Every registry host, such as registry.skills.svc:5000, reaches the in-memory registry.
	toRegistry := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, testRegistry.Listener.Addr().String())
	}}
	Expect((&SkillReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), APIReader: mgr.GetAPIReader(),
		HTTP: &http.Client{Transport: toRegistry}}).SetupWithManager(mgr)).To(Succeed())
	Expect((&AgentRunReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader()}).SetupWithManager(mgr)).To(Succeed())
	Expect((&ToolProviderReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), APIReader: mgr.GetAPIReader(),
		GateImage: "gate:test", EgressPrivateNetworks: []string{"10.20.0.0/16"}}).
		SetupWithManager(mgr)).To(Succeed())
	Expect((&InterfaceContractReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr)).To(Succeed())
	Expect((&AgentPolicyReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr)).To(Succeed())
	Expect((&AgentProfileReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr)).To(Succeed())
	Expect((&AgentMemoryReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr)).To(Succeed())
	Expect((&AgentKnowledgeReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr)).To(Succeed())
	Expect((&AgentTriggerReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), GateImage: "gate:test"}).
		SetupWithManager(mgr)).To(Succeed())
	Expect((&AgentEvaluationReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), GateImage: "gate:test"}).
		SetupWithManager(mgr)).To(Succeed())
	Expect((&ApplicationReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr)).To(Succeed())
	Expect((&StateStoreReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), Probe: fakeProbe}).
		SetupWithManager(mgr)).To(Succeed())
	flowTargetsServer = newFlowTargets()
	Expect((&FlowReconciler{Client: mgr.GetClient(), EngineURL: "http://crewkube-flows.crewkube-system.svc",
		Engine: types.NamespacedName{Namespace: "crewkube-system", Name: "crewkube-flow-engine"}}).SetupWithManager(mgr)).To(Succeed())
	Expect((&FlowEngine{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(), HTTP: flowTargetsServer.srv.Client(),
		Tokens: fakeTokens, URL: flowTargetsServer.url, Poll: 100 * time.Millisecond, StepImage: "gate:test"}).SetupWithManager(mgr)).To(Succeed())
	go func() {
		defer GinkgoRecover()
		Expect(mgr.Start(ctx)).To(Succeed())
	}()
})

var _ = AfterSuite(func() {
	By("tearing down the test environment")
	cancel()
	testRegistry.Close()
	flowTargetsServer.srv.Close()
	err := testEnv.Stop()
	Expect(err).NotTo(HaveOccurred())
})

// getFirstFoundEnvTestBinaryDir locates the first binary in the specified path.
// ENVTEST-based tests depend on specific binaries, usually located in paths set by
// controller-runtime. When running tests directly (e.g., via an IDE) without using
// Makefile targets, the 'BinaryAssetsDirectory' must be explicitly configured.
//
// This function streamlines the process by finding the required binaries, similar to
// setting the 'KUBEBUILDER_ASSETS' environment variable. To ensure the binaries are
// properly set up, run 'make setup-envtest' beforehand.
func getFirstFoundEnvTestBinaryDir() string {
	basePath := filepath.Join("..", "..", "bin", "k8s")
	entries, err := os.ReadDir(basePath)
	if err != nil {
		logf.Log.Error(err, "Failed to read directory", "path", basePath)
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return filepath.Join(basePath, entry.Name())
		}
	}
	return ""
}
