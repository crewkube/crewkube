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
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/open-policy-agent/cert-controller/pkg/rotator"
	"k8s.io/apimachinery/pkg/types"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	crewkubev1alpha1 "github.com/crewkube/crewkube/api/v1alpha1"
	"github.com/crewkube/crewkube/internal/controller"
	crewkubewebhook "github.com/crewkube/crewkube/internal/webhook"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(crewkubev1alpha1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// nolint:gocyclo
func main() {
	var metricsAddr string
	var metricsCertPath, metricsCertName, metricsCertKey string
	var webhookCertPath, webhookCertName, webhookCertKey string
	var webhookPort int
	var enableLeaderElection bool
	var probeAddr string
	var secureMetrics bool
	var enableHTTP2 bool
	var tlsOpts []func(*tls.Config)
	flag.StringVar(&metricsAddr, "metrics-bind-address", "0", "The address the metrics endpoint binds to. "+
		"Use :8443 for HTTPS or :8080 for HTTP, or leave as 0 to disable the metrics service.")
	flag.StringVar(&probeAddr, "health-probe-bind-address", ":8081", "The address the probe endpoint binds to.")
	flag.BoolVar(&enableLeaderElection, "leader-elect", false,
		"Enable leader election for controller manager. "+
			"Enabling this will ensure there is only one active controller manager.")
	flag.BoolVar(&secureMetrics, "metrics-secure", true,
		"If set, the metrics endpoint is served securely via HTTPS. Use --metrics-secure=false to use HTTP instead.")
	flag.StringVar(&webhookCertPath, "webhook-cert-path", "", "The directory that contains the webhook certificate.")
	flag.StringVar(&webhookCertName, "webhook-cert-name", "tls.crt", "The name of the webhook certificate file.")
	flag.StringVar(&webhookCertKey, "webhook-cert-key", "tls.key", "The name of the webhook key file.")
	flag.IntVar(&webhookPort, "webhook-port", 9443, "Port the webhook server listens on. "+
		"Defaults to 9443. Set -1 to disable the webhook server.")
	flag.StringVar(&metricsCertPath, "metrics-cert-path", "",
		"The directory that contains the metrics server certificate.")
	flag.StringVar(&metricsCertName, "metrics-cert-name", "tls.crt", "The name of the metrics server certificate file.")
	flag.StringVar(&metricsCertKey, "metrics-cert-key", "tls.key", "The name of the metrics server key file.")
	flag.BoolVar(&enableHTTP2, "enable-http2", false,
		"If set, HTTP/2 will be enabled for the metrics and webhook servers")
	opts := zap.Options{
		Development: true,
	}
	var gateImage, runnerImage, metricsNamespaces, otlpEndpoint, userIssuers, costCurrency string
	var kedaNamespace, runCountsAddr, runCountsURL string
	flag.StringVar(&userIssuers, "user-issuers", "",
		`The OIDC issuers trusted for verified user tokens, as JSON: [{"issuer", "audience", "usernameClaim"}].`)
	flag.StringVar(&costCurrency, "cost-currency", "USD",
		"The currency of every model price and cost amount; it only names them in audit lines.")
	flag.StringVar(&otlpEndpoint, "otlp-endpoint", "",
		"The OTLP/HTTP collector URL every agent's gate sends traces to, "+
			"e.g. http://collector.monitoring:4318; empty sends none.")
	flag.StringVar(&gateImage, "gate-image", "ghcr.io/crewkube/gate:dev",
		"The image of the CrewKube gate in every agent Pod.")
	flag.StringVar(&runnerImage, "runner-image", "ghcr.io/crewkube/runner:dev", "The image of the built-in runner nano.")
	flag.StringVar(&metricsNamespaces, "metrics-namespaces", "monitoring",
		"Comma-separated namespaces that may scrape the agents' metrics port 9090.")
	flag.StringVar(&kedaNamespace, "keda-namespace", "keda",
		"The namespace of KEDA and its HTTP add-on, for agents in mode OnDemand.")
	flag.StringVar(&runCountsAddr, "run-counts-bind-address", ":8090",
		"The address KEDA reads OnDemand agents' queued run counts from; empty serves none.")
	flag.StringVar(&runCountsURL, "run-counts-url", "",
		"The URL KEDA reaches the run counts at, e.g. http://crewkube-controller-manager-runs.crewkube-system:8090.")
	var egressNetworks, egressCAFile string
	flag.StringVar(&controller.ClusterDomain, "cluster-domain", "cluster.local",
		"The cluster's DNS domain: names under .svc.<domain> are in the cluster, others go through a gateway.")
	flag.StringVar(&egressNetworks, "egress-private-networks", "",
		"Comma-separated CIDRs outside the cluster that egress gateways may reach although they are private.")
	flag.StringVar(&egressCAFile, "egress-ca-file", "",
		"PEM file with extra CA certificates egress gateways trust for ToolProviders outside the cluster.")
	var flowEngine bool
	var flowEngineURL, flowEngineAccount, flowAddr string
	flag.BoolVar(&flowEngine, "flow-engine", false,
		"Run the flow engine instead of the operator: it runs FlowRuns and serves the Flow HTTP endpoint.")
	flag.StringVar(&flowEngineURL, "flow-engine-url", "",
		"The flow engine's address, e.g. http://crewkube-flows.crewkube-system.svc; empty: no engine is installed.")
	flag.StringVar(&flowEngineAccount, "flow-engine-service-account", "",
		"The flow engine's ServiceAccount as <namespace>/<name>.")
	flag.StringVar(&flowAddr, "flow-bind-address", ":8080",
		"The address the flow engine serves the Flow HTTP endpoint on.")
	opts.BindFlags(flag.CommandLine)
	flag.Parse()

	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&opts)))
	if flowEngine {
		runFlowEngine(probeAddr, flowAddr, gateImage, enableLeaderElection)
		return
	}

	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("Disabling HTTP/2")
		c.NextProtos = []string{"http/1.1"}
	}

	if !enableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	// Initial webhook TLS options
	webhookTLSOpts := tlsOpts
	webhookServerOptions := webhook.Options{
		TLSOpts: webhookTLSOpts,
		Port:    webhookPort,
		CertDir: webhookCertDir,
	}

	if len(webhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", webhookCertPath, "webhook-cert-name", webhookCertName, "webhook-cert-key", webhookCertKey)

		webhookServerOptions.CertDir = webhookCertPath
		webhookServerOptions.CertName = webhookCertName
		webhookServerOptions.KeyName = webhookCertKey
	}

	webhookServer := webhook.NewServer(webhookServerOptions)

	// Metrics endpoint is enabled in 'config/default/kustomization.yaml'. The Metrics options configure the server.
	// More info:
	// - https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/server
	// - https://book.kubebuilder.io/reference/metrics.html
	metricsServerOptions := metricsserver.Options{
		BindAddress:   metricsAddr,
		SecureServing: secureMetrics,
		TLSOpts:       tlsOpts,
	}

	if secureMetrics {
		// FilterProvider is used to protect the metrics endpoint with authn/authz.
		// These configurations ensure that only authorized users and service accounts
		// can access the metrics endpoint. The RBAC are configured in 'config/rbac/kustomization.yaml'. More info:
		// https://pkg.go.dev/sigs.k8s.io/controller-runtime@v0.25.0/pkg/metrics/filters#WithAuthenticationAndAuthorization
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	// If the certificate is not specified, controller-runtime will automatically
	// generate self-signed certificates for the metrics server. While convenient for development and testing,
	// this setup is not recommended for production.
	//
	// TODO(user): If you enable certManager, uncomment the following lines:
	// - [METRICS-WITH-CERTS] at config/default/kustomization.yaml to generate and use certificates
	// managed by cert-manager for the metrics server.
	// - [PROMETHEUS-WITH-CERTS] at config/prometheus/kustomization.yaml for TLS certification.
	if len(metricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", metricsCertPath, "metrics-cert-name", metricsCertName, "metrics-cert-key", metricsCertKey)

		metricsServerOptions.CertDir = metricsCertPath
		metricsServerOptions.CertName = metricsCertName
		metricsServerOptions.KeyName = metricsCertKey
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Cache:                  controller.CacheOptions(),
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: probeAddr,
		LeaderElection:         enableLeaderElection,
		LeaderElectionID:       "34eb993b.com",
		// LeaderElectionReleaseOnCancel defines if the leader should step down voluntarily
		// when the Manager ends. This requires the binary to immediately end when the
		// Manager is stopped, otherwise, this setting is unsafe. Setting this significantly
		// speeds up voluntary leader transitions as the new leader don't have to wait
		// LeaseDuration time first.
		//
		// In the default scaffold provided, the program ends immediately after
		// the manager stops, so would be fine to enable this option. However,
		// if you are doing or is intended to do any operation such as perform cleanups
		// after the manager stops then its usage might be unsafe.
		// LeaderElectionReleaseOnCancel: true,
	})
	if err != nil {
		setupLog.Error(err, "Failed to start manager")
		os.Exit(1)
	}

	var scrapers []string
	if metricsNamespaces != "" {
		scrapers = strings.Split(metricsNamespaces, ",")
	}
	var issuers *controller.UserIssuers
	if userIssuers != "" && userIssuers != "[]" {
		issuers = &controller.UserIssuers{Client: mgr.GetClient(), HTTP: &http.Client{Timeout: 10 * time.Second}}
		if err := json.Unmarshal([]byte(userIssuers), &issuers.Issuers); err != nil {
			setupLog.Error(err, "Invalid --user-issuers")
			os.Exit(1)
		}
		if err := mgr.Add(issuers); err != nil {
			setupLog.Error(err, "Failed to add the user issuers")
			os.Exit(1)
		}
	}
	if err := (&controller.AgentReconciler{
		Client:            mgr.GetClient(),
		Scheme:            mgr.GetScheme(),
		GateImage:         gateImage,
		RunnerImage:       runnerImage,
		MetricsNamespaces: scrapers,
		OTLPEndpoint:      otlpEndpoint,
		CostCurrency:      costCurrency,
		UserIssuers:       issuers,
		KEDANamespace:     kedaNamespace,
		QueueURL:          runCountsURL,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agent")
		os.Exit(1)
	}
	if err := (&controller.ApplicationReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "application")
		os.Exit(1)
	}
	stores := &controller.StateStoreReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader()}
	if err := stores.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "statestore")
		os.Exit(1)
	}
	if err := (&controller.AgentTriggerReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(),
		GateImage: gateImage}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agenttrigger")
		os.Exit(1)
	}
	engineNS, engineName, _ := strings.Cut(flowEngineAccount, "/")
	if err := (&controller.FlowReconciler{Client: mgr.GetClient(), EngineURL: flowEngineURL,
		Engine: types.NamespacedName{Namespace: engineNS, Name: engineName}}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "flow")
		os.Exit(1)
	}
	if err := (&controller.AgentEvaluationReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(),
		GateImage: gateImage}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agentevaluation")
		os.Exit(1)
	}
	if err := (&controller.AgentPolicyReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agentpolicy")
		os.Exit(1)
	}
	if err := (&controller.InterfaceContractReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "interfacecontract")
		os.Exit(1)
	}
	var egressCA []byte
	if egressCAFile != "" {
		if egressCA, err = os.ReadFile(egressCAFile); err != nil {
			setupLog.Error(err, "Cannot read the egress gateways' CA certificates")
			os.Exit(1)
		}
	}
	if err := (&controller.ToolProviderReconciler{
		Client: mgr.GetClient(), Scheme: mgr.GetScheme(), APIReader: mgr.GetAPIReader(),
		GateImage: gateImage, MetricsNamespaces: scrapers,
		EgressPrivateNetworks: strings.FieldsFunc(egressNetworks, func(r rune) bool { return r == ',' }),
		EgressCA:              string(egressCA),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "toolprovider")
		os.Exit(1)
	}
	if err := (&controller.ModelProviderReconciler{
		Client:            mgr.GetClient(),
		Scheme:            mgr.GetScheme(),
		APIReader:         mgr.GetAPIReader(),
		GateImage:         gateImage,
		MetricsNamespaces: scrapers,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "modelprovider")
		os.Exit(1)
	}
	runs := &controller.AgentRunReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader()}
	if err := runs.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agentrun")
		os.Exit(1)
	}
	skills := &controller.SkillReconciler{Client: mgr.GetClient(), Scheme: mgr.GetScheme(), APIReader: mgr.GetAPIReader()}
	if err := skills.SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "skill")
		os.Exit(1)
	}
	if err := (&controller.AgentProfileReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agentprofile")
		os.Exit(1)
	}
	if err := (&controller.AgentMemoryReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader()}).
		SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agentmemory")
		os.Exit(1)
	}
	if err := (&controller.AgentKnowledgeReconciler{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader()}).
		SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agentknowledge")
		os.Exit(1)
	}
	// +kubebuilder:scaffold:builder
	if err := mgr.Add(&controller.JobDispatcher{Client: mgr.GetClient(), APIReader: mgr.GetAPIReader(),
		Interval: 3 * time.Second}); err != nil {
		setupLog.Error(err, "Failed to set up the Job dispatcher")
		os.Exit(1)
	}
	if runCountsAddr != "" {
		if err := mgr.Add(&controller.RunCountServer{Addr: runCountsAddr, Reader: mgr.GetCache(),
			APIReader: mgr.GetAPIReader()}); err != nil {
			setupLog.Error(err, "Failed to set up the run counts")
			os.Exit(1)
		}
	}

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up ready check")
		os.Exit(1)
	}
	if err := setupWebhook(mgr, webhookPort, webhookCertPath, engineName, engineNS); err != nil {
		setupLog.Error(err, "Failed to set up the admission webhook")
		os.Exit(1)
	}

	setupLog.Info("Starting manager")
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "Failed to run manager")
		os.Exit(1)
	}
}

// The admission webhook's objects, created by the Helm chart (0001 §8).
const (
	webhookCertDir    = "/tmp/k8s-webhook-server/serving-certs"
	webhookCertSecret = "crewkube-webhook-cert"
	webhookService    = "crewkube-webhook-service"
	webhookConfig     = "crewkube-validating-webhook"
)

// setupWebhook serves the validating webhook once the operator's own certificate is in place: the
// operator keeps a self-signed CA and serving certificate in a Secret, rotates them, and writes the
// CA into the webhook configuration. With a certificate from --webhook-cert-path, it uses that instead.
func setupWebhook(mgr ctrl.Manager, port int, certPath, engineName, engineNS string) error {
	ns := os.Getenv("POD_NAMESPACE")
	if port < 0 || (ns == "" && certPath == "") {
		setupLog.Info("Admission webhook disabled: no port, or POD_NAMESPACE unset outside the cluster")
		return nil
	}
	ready := make(chan struct{})
	if certPath == "" {
		if err := rotator.AddRotator(mgr, &rotator.CertRotator{
			SecretKey:      types.NamespacedName{Namespace: ns, Name: webhookCertSecret},
			CertDir:        webhookCertDir,
			CAName:         "crewkube-webhook-ca",
			CAOrganization: "crewkube",
			DNSName:        webhookService + "." + ns + ".svc",
			IsReady:        ready,
			Webhooks:       []rotator.WebhookInfo{{Name: webhookConfig, Type: rotator.Validating}},
		}); err != nil {
			return err
		}
	} else {
		close(ready)
	}
	served := make(chan struct{})
	go func() {
		<-ready
		mgr.GetWebhookServer().Register(crewkubewebhook.ModelProviderPath,
			&webhook.Admission{Handler: &crewkubewebhook.ModelProviderValidator{Client: mgr.GetClient()}})
		mgr.GetWebhookServer().Register(crewkubewebhook.ToolProviderPath,
			&webhook.Admission{Handler: &crewkubewebhook.ToolProviderValidator{Client: mgr.GetClient()}})
		mgr.GetWebhookServer().Register(crewkubewebhook.StateStorePath,
			&webhook.Admission{Handler: &crewkubewebhook.StateStoreValidator{Client: mgr.GetClient()}})
		mgr.GetWebhookServer().Register(crewkubewebhook.SkillPath,
			&webhook.Admission{Handler: &crewkubewebhook.SkillValidator{Client: mgr.GetClient()}})
		engine := ""
		if engineName != "" {
			engine = "system:serviceaccount:" + engineNS + ":" + engineName
		}
		mgr.GetWebhookServer().Register(crewkubewebhook.FlowRunPath,
			&webhook.Admission{Handler: &crewkubewebhook.FlowRunValidator{Client: mgr.GetClient(), Engine: engine}})
		close(served)
	}()
	return mgr.AddReadyzCheck("webhook", func(req *http.Request) error {
		select {
		case <-served:
			return mgr.GetWebhookServer().StartedChecker()(req)
		default:
			return errors.New("the webhook certificate is not ready")
		}
	})
}
