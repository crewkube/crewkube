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
	"encoding/json"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/crewkube/crewkube/internal/gate"
	"github.com/crewkube/crewkube/internal/protocol"
)

// Labels and annotations on generated objects.
const (
	labelAgent       = "crewkube.com/agent"
	labelConfig      = "crewkube.com/config"
	annotationDigest = "crewkube.com/config-digest"
	labelName        = "app.kubernetes.io/name"
	labelManagedBy   = "app.kubernetes.io/managed-by"
	labelComponent   = "app.kubernetes.io/component"
	kindConfigMap    = "ConfigMap"
	managedBy        = "crewkube"
	volumeSkills     = "skills"
	volumeWorkspace  = "workspace"
	configFile       = "config.json"

	portHTTP           = "http"
	portMetrics        = "metrics"
	kindServiceAccount = "ServiceAccount"
	kindNetworkPolicy  = "NetworkPolicy"
	networkingAPI      = "networking.k8s.io/v1"
	rbacAPI            = "rbac.authorization.k8s.io/v1"
	kindRole           = "Role"
	kindDeployment     = "Deployment"
	appsAPI            = "apps/v1"
	volumeConfig       = "config"
	// agentAppName is the app.kubernetes.io/name of every agent Pod.
	agentAppName = "crewkube-agent"
)

// cluster is what rendering needs to know about the cluster and the operator.
type cluster struct {
	gateImage string
	// apiServer are the API server's addresses (ClusterIP and endpoints) with their ports;
	// the gate reads the issuer keys from it (0001 §7.2).
	apiServer []apiAddress
	// metricsNamespaces may scrape port 9090 (0001 §7.1).
	metricsNamespaces []string
	// otlpEndpoint is the collector the gate sends traces to; the runner sends its spans through the gate.
	otlpEndpoint string
	// userIssuers is set when the cluster trusts issuers of user tokens: gates mount their keys (0001 §7.3).
	userIssuers bool
	// modelGateway sizes the generated model gateways (Helm value modelGateway).
	modelGateway GatewaySize
}

// GatewaySize is the replicas and resources of the model gateways; zero values keep the defaults.
type GatewaySize struct {
	Replicas  int32                       `json:"replicas,omitempty"`
	Resources corev1.ResourceRequirements `json:"resources,omitzero"`
}

type apiAddress struct {
	ip   string
	port int32
}

func configMapName(e *effective) string { return e.name + "-" + e.digest }

func labels(e *effective) map[string]string {
	return map[string]string{
		labelAgent:                   e.name,
		labelName:                    agentAppName,
		"app.kubernetes.io/instance": e.name,
		labelManagedBy:               managedBy,
	}
}

func objectMeta(e *effective, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: e.namespace, Labels: labels(e)}
}

// render returns every object the operator generates for one Agent (0001 §8), owner references aside.
func render(e *effective, c cluster) ([]client.Object, error) {
	agentJSON, gateJSON, err := e.files()
	if err != nil {
		return nil, err
	}
	cm := &corev1.ConfigMap{
		APIVersion: "v1", Kind: kindConfigMap,
		ObjectMeta: objectMeta(e, configMapName(e)),
		Immutable:  new(true),
		Data:       map[string]string{"agent.json": string(agentJSON), "gate.json": string(gateJSON)},
	}
	maps.Copy(cm.Data, e.skillData)
	cm.Labels[labelConfig] = "true"

	sa := &corev1.ServiceAccount{
		APIVersion: "v1", Kind: kindServiceAccount,
		ObjectMeta:                   objectMeta(e, e.name),
		AutomountServiceAccountToken: new(false),
	}

	svc := &corev1.Service{
		APIVersion: "v1", Kind: kindService,
		ObjectMeta: objectMeta(e, e.name),
		Spec: corev1.ServiceSpec{
			Selector: serviceSelector(e),
			Ports: []corev1.ServicePort{
				{Name: portHTTP, Port: 80, TargetPort: intstr.FromString(portHTTP)},
				{Name: portMetrics, Port: 9090, TargetPort: intstr.FromString(portMetrics)},
			},
		},
	}

	services := []client.Object{svc}
	if e.onDemand != nil {
		services = onDemandObjects(e)
	}
	objs := append([]client.Object{cm, policyConfigMap(e), sa, deployment(e, c)}, services...)
	if e.jobMode {
		objs = append(objs, runTemplate(e, c))
	}
	objs = append(objs, ingressPolicy(e, c), egressPolicy(e, c))
	objs = append(objs, gateRBAC(e)...)
	if e.replicas > 1 {
		objs = append(objs, disruptionBudget(e))
	}
	return objs, nil
}

// verbGet is the RBAC verb get.
const verbGet = "get"

// gateRBAC lets the gate create Events, which report failing dependencies for the Degraded condition
// (0001 §8), and keep the namespace's async runs (§6.2); besides the token review, that is all it may do.
func gateRBAC(e *effective) []client.Object {
	name := e.name + "-gate"
	return []client.Object{
		&rbacv1.Role{
			APIVersion: rbacAPI, Kind: kindRole,
			ObjectMeta: objectMeta(e, name),
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{"events.k8s.io"}, Resources: []string{"events"}, Verbs: []string{"create"}},
				// The default run store (0001 §6.2): async runs of the namespace, never Secrets.
				{APIGroups: []string{"crewkube.com"}, Resources: []string{"agentruns"},
					Verbs: []string{"create", verbGet, "list", "watch", "update", "patch"}},
				{APIGroups: []string{"crewkube.com"}, Resources: []string{"agentruns/status"}, Verbs: []string{verbGet, "update", "patch"}},
			},
		},
		&rbacv1.RoleBinding{
			APIVersion: rbacAPI, Kind: kindRoleBinding,
			ObjectMeta: objectMeta(e, name),
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: kindRole, Name: name},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: e.name, Namespace: e.namespace}},
		},
	}
}

// disruptionBudget lets voluntary disruptions, such as node drains, take one replica at a time.
func disruptionBudget(e *effective) *policyv1.PodDisruptionBudget {
	return oneAtATime(objectMeta(e, e.name), map[string]string{labelAgent: e.name})
}

// oneAtATime is a PodDisruptionBudget that lets voluntary disruptions take one of the selected Pods at a time.
func oneAtATime(meta metav1.ObjectMeta, selector map[string]string) *policyv1.PodDisruptionBudget {
	return &policyv1.PodDisruptionBudget{
		APIVersion: "policy/v1", Kind: "PodDisruptionBudget", ObjectMeta: meta,
		Spec: policyv1.PodDisruptionBudgetSpec{
			MaxUnavailable: new(intstr.FromInt32(1)),
			Selector:       &metav1.LabelSelector{MatchLabels: selector},
		},
	}
}

func hardened() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false),
		ReadOnlyRootFilesystem:   new(true),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
}

func restrictedPod() *corev1.PodSecurityContext {
	return &corev1.PodSecurityContext{
		RunAsNonRoot:   new(true),
		SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
	}
}

// spreadOverNodes asks the scheduler to put a Deployment's replicas on different nodes, so a node drain
// or failure leaves some running; soft, so a single-node cluster still schedules them all. Counted per
// revision (pod-template-hash), so a rollout's new Pods spread among themselves.
func spreadOverNodes(selector map[string]string) []corev1.TopologySpreadConstraint {
	return []corev1.TopologySpreadConstraint{{
		MaxSkew: 1, TopologyKey: corev1.LabelHostname, WhenUnsatisfiable: corev1.ScheduleAnyway,
		LabelSelector:  &metav1.LabelSelector{MatchLabels: selector},
		MatchLabelKeys: []string{appsv1.DefaultDeploymentUniqueLabelKey},
	}}
}

func deployment(e *effective, c cluster) *appsv1.Deployment {
	var replicas *int32 // left out, so server-side apply leaves it to whoever scales the Deployment
	if e.replicasSet {
		replicas = new(e.replicas)
	}
	template := podTemplate(e, c)
	if e.jobMode {
		// The serving replicas only accept runs, which Jobs run (0001 §9): no runner, and no skills for it.
		pod := &template.Spec
		pod.InitContainers, pod.Containers = nil, pod.Containers[:1]
		pod.Containers[0].Args = []string{"-accept-only"}
		template.Labels[labelServing] = labelTrue
	}
	template.Spec.TopologySpreadConstraints = spreadOverNodes(serviceSelector(e))
	return &appsv1.Deployment{
		APIVersion: appsAPI, Kind: kindDeployment,
		ObjectMeta: objectMeta(e, e.name),
		Spec: appsv1.DeploymentSpec{
			Replicas: replicas,
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{labelAgent: e.name}},
			Template: template,
		},
	}
}

// serviceSelector selects the agent's Pods; in Job mode only its serving replicas, never a run's Job.
func serviceSelector(e *effective) map[string]string {
	if e.jobMode {
		return map[string]string{labelAgent: e.name, labelServing: labelTrue}
	}
	return map[string]string{labelAgent: e.name}
}

// runTemplate is the Pod of a Job mode agent's run, which the JobDispatcher copies into each run's Job:
// the gate in single-run mode is the main container, the runner a sidecar that stops when it exits.
// Its Pods keep the agent's label for the NetworkPolicies, and lack labelServing, so no call reaches them.
func runTemplate(e *effective, c cluster) *corev1.PodTemplate {
	template := podTemplate(e, c)
	pod := &template.Spec
	runner := pod.Containers[1]
	runner.RestartPolicy = new(corev1.ContainerRestartPolicyAlways)
	runner.Lifecycle = nil // a sidecar stops only after the gate has exited
	pod.InitContainers = append(pod.InitContainers, runner)
	pod.Containers = pod.Containers[:1]
	pod.RestartPolicy = corev1.RestartPolicyNever
	t := &corev1.PodTemplate{APIVersion: "v1", Kind: "PodTemplate", Template: template}
	t.ObjectMeta = objectMeta(e, e.name+runTemplateSuffix)
	t.Labels[labelRunTemplate] = labelTrue
	t.Annotations = map[string]string{annotationConcurrency: strconv.Itoa(e.gate.Concurrency)}
	return t
}

func runtimeClassName(e *effective) *string {
	if e.runtimeClass == "" {
		return nil
	}
	return new(e.runtimeClass)
}

// podTemplate is the agent's Pod: the gate and the runner.
func podTemplate(e *effective, c cluster) corev1.PodTemplateSpec {
	configMount := corev1.VolumeMount{Name: "agent-config", MountPath: "/etc/crewkube/agent", ReadOnly: true}
	podLabels := labels(e)
	// The kubelet cannot reach loopback; the probe goes through the gate and tolerates its restart (0002 §7).
	// By number: a named port is looked up in the probed container, and the runner declares none.
	runnerLive := httpProbe("/health/runner/live", 6)
	runnerLive.HTTPGet.Port = intstr.FromInt32(8080)
	return corev1.PodTemplateSpec{
		Labels: podLabels, Annotations: map[string]string{annotationDigest: e.digest},
		Spec: corev1.PodSpec{
			ServiceAccountName: e.name,
			RuntimeClassName:   runtimeClassName(e),
			// Only the gate gets a token (below); the runner has no Kubernetes credentials (0002 §1).
			AutomountServiceAccountToken: new(false),
			// Drain delay (5 s) plus the longest call plus a margin (0002 §8).
			TerminationGracePeriodSeconds: new(int64(e.timeout.Seconds()) + 15),
			SecurityContext:               restrictedPod(),
			InitContainers:                fetchSkills(e, c),
			Containers: []corev1.Container{
				{
					Name:  "crewkube-gate",
					Image: c.gateImage,
					Ports: []corev1.ContainerPort{
						{Name: portHTTP, ContainerPort: 8080},
						{Name: portMetrics, ContainerPort: 9090},
					},
					Env: append([]corev1.EnvVar{{Name: "POD_NAME", ValueFrom: &corev1.EnvVarSource{
						FieldRef: &corev1.ObjectFieldSelector{FieldPath: "metadata.name"}}}},
						telemetryEnv("OTEL_EXPORTER_OTLP_ENDPOINT", c.otlpEndpoint, c)...),
					LivenessProbe:   httpProbe("/health/live", 3),
					ReadinessProbe:  httpProbe("/health/ready", 3),
					Resources:       e.gateResources,
					SecurityContext: hardened(),
					VolumeMounts: []corev1.VolumeMount{
						{Name: "gate-token", MountPath: strings.TrimSuffix(serviceAccountDir, "/"), ReadOnly: true},
						configMount,
						{Name: "gate-config", MountPath: "/etc/crewkube/gate", ReadOnly: true},
						{Name: "gate-policy", MountPath: path.Dir(gate.PolicyFilePath), ReadOnly: true},
					},
				},
				{
					Name:          "runner",
					Image:         e.runnerImage,
					LivenessProbe: runnerLive,
					// Both containers get SIGTERM together, but the gate takes calls for its 5 s drain delay
					// while the endpoint removal spreads: the runner keeps serving them until then.
					Lifecycle: &corev1.Lifecycle{PreStop: &corev1.LifecycleHandler{Sleep: &corev1.SleepAction{Seconds: 6}}},
					Env: telemetryEnv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
						gateInternalURL+"/internal/otlp/v1/traces", c),
					Resources:       e.runnerResources,
					SecurityContext: hardened(),
					VolumeMounts:    runnerMounts(e, configMount),
				},
			},
			Volumes: append([]corev1.Volume{
				{Name: "gate-token", Projected: &corev1.ProjectedVolumeSource{Sources: append(gateCredentials(e), userIssuerKeys(c)...)}},
				configVolume("agent-config", configMapName(e), "agent.json"),
				configVolume("gate-config", configMapName(e), "gate.json"),
				// The runner's only writable directory, such as a coding agent's working tree (0002 §1).
				{Name: volumeWorkspace, EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: new(resource.MustParse("1Gi"))}},
				// Not named by digest and outside the checksum: a policy change reloads, never rolls out (0001 §7.4).
				{Name: "gate-policy", ConfigMap: &corev1.ConfigMapVolumeSource{
					Name: policyConfigMapName(e), Optional: new(true)}},
			}, skillsVolume(e)...),
		},
	}
}

// gateCredentials are the gate's API server token and CA and, when the agent's provider is reached
// through the model gateway, a token for the gateway's audience.
func gateCredentials(e *effective) []corev1.VolumeProjection {
	sources := []corev1.VolumeProjection{
		{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: tokenFile, ExpirationSeconds: new(int64(3600))}},
		{ConfigMap: &corev1.ConfigMapProjection{
			Name:  "kube-root-ca.crt",
			Items: []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}},
		}},
	}
	if e.viaGateway || slices.ContainsFunc(e.embeddings(), func(em *gate.Embedding) bool { return em.TokenFile != "" }) {
		sources = append(sources, corev1.VolumeProjection{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
			Path: gatewayTokenFile, Audience: gatewayAudience(e.namespace), ExpirationSeconds: new(int64(3600)),
		}})
	}
	// One token per audience the tools call: the namespace's for peers, the Service's for each service (0001 §7.2).
	for _, file := range slices.Sorted(maps.Keys(e.toolAudiences)) {
		sources = append(sources, corev1.VolumeProjection{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{
			Path: file, Audience: e.toolAudiences[file], ExpirationSeconds: new(int64(3600)),
		}})
	}
	// ToolProvider and StateStore credentials reach only the gate container, which alone mounts this volume (0003 §3, §4).
	for _, file := range slices.Sorted(maps.Keys(e.toolSecrets)) {
		ref := e.toolSecrets[file]
		sources = append(sources, corev1.VolumeProjection{Secret: &corev1.SecretProjection{
			LocalObjectReference: ref.LocalObjectReference, Items: []corev1.KeyToPath{{Key: ref.Key, Path: file}},
		}})
	}
	return sources
}

// runnerMounts gives the runner its configuration and, read-only, its skills; the gate needs neither skills nor tokens of the runner.
func runnerMounts(e *effective, config corev1.VolumeMount) []corev1.VolumeMount {
	mounts := []corev1.VolumeMount{config, {Name: volumeWorkspace, MountPath: protocol.WorkspacePath}}
	if len(e.skillItems) > 0 || len(e.ociSkills) > 0 {
		mounts = append(mounts, corev1.VolumeMount{Name: volumeSkills, MountPath: protocol.SkillsPath, ReadOnly: true})
	}
	return mounts
}

func skillsVolume(e *effective) []corev1.Volume {
	inline := corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{Name: configMapName(e), Items: e.skillItems}}
	switch {
	case len(e.ociSkills) > 0:
		// The init container fills an emptyDir with the OCI skills and copies the inline ones in.
		vols := []corev1.Volume{{Name: volumeSkills, EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: new(resource.MustParse("128Mi"))}}}
		if len(e.skillItems) > 0 {
			vols = append(vols, corev1.Volume{Name: "inline-skills", VolumeSource: inline})
		}
		for _, name := range e.pullSecrets {
			vols = append(vols, corev1.Volume{Name: "pull-" + name, Secret: &corev1.SecretVolumeSource{
				SecretName: name, Items: []corev1.KeyToPath{{Key: corev1.DockerConfigJsonKey, Path: configFile}},
			}})
		}
		return vols
	case len(e.skillItems) > 0:
		return []corev1.Volume{{Name: volumeSkills, VolumeSource: inline}}
	}
	return nil
}

// fetchSkills is the init container that fetches the OCI skills: the gate image in fetch mode. It
// alone mounts the pull secrets; the runner sees only the fetched files, read-only.
func fetchSkills(e *effective, c cluster) []corev1.Container {
	if len(e.ociSkills) == 0 {
		return nil
	}
	items, _ := json.Marshal(e.ociSkills)
	args := []string{"-fetch-skills=" + string(items), "-skills-dir=/skills"}
	mounts := []corev1.VolumeMount{{Name: volumeSkills, MountPath: "/skills"}}
	if len(e.skillItems) > 0 {
		args = append(args, "-inline-skills=/inline")
		mounts = append(mounts, corev1.VolumeMount{Name: "inline-skills", MountPath: "/inline", ReadOnly: true})
	}
	for _, name := range e.pullSecrets {
		mounts = append(mounts, corev1.VolumeMount{Name: "pull-" + name, MountPath: pullSecretDir + name, ReadOnly: true})
	}
	return []corev1.Container{{
		Name: "fetch-skills", Image: c.gateImage, Args: args,
		Resources: e.gateResources, SecurityContext: hardened(), VolumeMounts: mounts,
	}}
}

func httpProbe(route string, failureThreshold int32) *corev1.Probe {
	return &corev1.Probe{
		HTTPGet:          &corev1.HTTPGetAction{Path: route, Port: intstr.FromString(portHTTP)},
		PeriodSeconds:    10,
		FailureThreshold: failureThreshold,
	}
}

// configVolume mounts one key of the configuration ConfigMap as config.json.
func configVolume(name, configMap, key string) corev1.Volume {
	return corev1.Volume{Name: name, ConfigMap: &corev1.ConfigMapVolumeSource{
		Name:  configMap,
		Items: []corev1.KeyToPath{{Key: key, Path: configFile}},
	}}
}

func port(p int32, proto corev1.Protocol) networkingv1.NetworkPolicyPort {
	return networkingv1.NetworkPolicyPort{Protocol: new(proto), Port: new(intstr.FromInt32(p))}
}

// ingressPolicy admits only the gate's ports: 8080 from the cluster, 9090 from the metrics namespaces (0001 §7.1).
func ingressPolicy(e *effective, c cluster) *networkingv1.NetworkPolicy {
	rules := withMetricsRule([]networkingv1.NetworkPolicyIngressRule{{
		From:  []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{}}},
		Ports: []networkingv1.NetworkPolicyPort{port(8080, corev1.ProtocolTCP)},
	}}, c)
	return &networkingv1.NetworkPolicy{
		APIVersion: networkingAPI, Kind: kindNetworkPolicy,
		ObjectMeta: objectMeta(e, e.name+"-ingress"),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{labelAgent: e.name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:     rules,
		},
	}
}

// withMetricsRule admits port 9090 from the metrics namespaces.
func withMetricsRule(rules []networkingv1.NetworkPolicyIngressRule, c cluster) []networkingv1.NetworkPolicyIngressRule {
	if len(c.metricsNamespaces) == 0 {
		return rules
	}
	return append(rules, networkingv1.NetworkPolicyIngressRule{
		From: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{
			MatchExpressions: []metav1.LabelSelectorRequirement{{
				Key: namespaceLabel, Operator: metav1.LabelSelectorOpIn, Values: c.metricsNamespaces,
			}},
		}}},
		Ports: []networkingv1.NetworkPolicyPort{port(9090, corev1.ProtocolTCP)},
	})
}

// egressPolicy allows the cluster DNS, the API server, and the Pods behind the Agent's declared
// destinations (egress.go); never other Pods, never the internet (0001 §7.1).
func egressPolicy(e *effective, c cluster) *networkingv1.NetworkPolicy {
	rules := baseEgress(c)
	if len(e.egress) > 0 {
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{To: e.egress})
	}
	return &networkingv1.NetworkPolicy{
		APIVersion: networkingAPI, Kind: kindNetworkPolicy,
		ObjectMeta: objectMeta(e, e.name+"-egress"),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{labelAgent: e.name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress:      rules,
		},
	}
}

// baseEgress are the rules every gate needs: the cluster DNS and the API server.
func baseEgress(c cluster) []networkingv1.NetworkPolicyEgressRule {
	rules := make([]networkingv1.NetworkPolicyEgressRule, 0, 2+len(c.apiServer))
	rules = append(rules, networkingv1.NetworkPolicyEgressRule{
		To: []networkingv1.NetworkPolicyPeer{{
			NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{namespaceLabel: "kube-system"}},
			PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}},
		}},
		Ports: []networkingv1.NetworkPolicyPort{port(53, corev1.ProtocolUDP), port(53, corev1.ProtocolTCP)},
	})
	for _, a := range c.apiServer {
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{
			To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: hostCIDR(a.ip)}}},
			Ports: []networkingv1.NetworkPolicyPort{port(a.port, corev1.ProtocolTCP)},
		})
	}
	return rules
}

// clusterEgress adds every Pod of the cluster to baseEgress, for the model gateway: it runs no agent
// code and reaches the in-cluster model servers its providers name.
func clusterEgress(c cluster) []networkingv1.NetworkPolicyEgressRule {
	return append(baseEgress(c), networkingv1.NetworkPolicyEgressRule{
		To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{}}},
	})
}

func hostCIDR(ip string) string {
	for _, ch := range ip {
		if ch == ':' {
			return ip + "/128"
		}
	}
	return ip + "/32"
}

// telemetryEnv sets one OTLP endpoint variable when the cluster has a collector (0002 §9).
func telemetryEnv(name, value string, c cluster) []corev1.EnvVar {
	if c.otlpEndpoint == "" {
		return nil
	}
	return []corev1.EnvVar{{Name: name, Value: value}}
}

func policyConfigMapName(e *effective) string { return e.name + "-policy" }

// policyConfigMap holds what the covering AgentPolicies add, read by the gate only (0001 §7.4).
func policyConfigMap(e *effective) *corev1.ConfigMap {
	file := gate.PolicyFile{}
	if e.policy != nil {
		file = e.policy.file
	}
	b, _ := json.Marshal(file)
	return &corev1.ConfigMap{
		APIVersion: "v1", Kind: kindConfigMap,
		ObjectMeta: objectMeta(e, policyConfigMapName(e)),
		Data:       map[string]string{path.Base(gate.PolicyFilePath): string(b)},
	}
}
