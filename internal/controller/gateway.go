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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	crewkubev1beta1 "github.com/crewkube/crewkube/api/v1beta1"
	"github.com/crewkube/crewkube/internal/gate"
)

const (
	gatewayName      = "crewkube-model-gateway"
	gatewayTokenFile = "model-gateway-token"
	gatewayKeysPath  = "/etc/crewkube/keys"
	keyAsBearer      = "Authorization"
	// annotationUsableBy on a Secret lists who may use it (0001 §7.2).
	annotationUsableBy = "crewkube.com/usable-by"
)

// Default URLs and key headers per provider type (0002 §5).
var (
	defaultProviderURLs = map[crewkubev1beta1.ModelProviderType]string{
		crewkubev1beta1.ProviderOpenAI:    "https://api.openai.com/v1",
		crewkubev1beta1.ProviderGemini:    "https://generativelanguage.googleapis.com/v1beta/openai",
		crewkubev1beta1.ProviderAnthropic: "https://api.anthropic.com",
	}
	keyHeaders = map[crewkubev1beta1.ModelProviderType]string{
		crewkubev1beta1.ProviderOpenAI:           keyAsBearer,
		crewkubev1beta1.ProviderGemini:           keyAsBearer,
		crewkubev1beta1.ProviderOpenAICompatible: keyAsBearer,
		crewkubev1beta1.ProviderAzureOpenAI:      "api-key",
		crewkubev1beta1.ProviderAnthropic:        "x-api-key",
	}
)

func providerURL(p *crewkubev1beta1.ModelProvider) string {
	if p.Spec.URL != "" {
		return p.Spec.URL
	}
	return defaultProviderURLs[p.Spec.Type]
}

// ClusterDomain is the cluster's DNS domain (Helm value clusterDomain), set once at startup.
var ClusterDomain = "cluster.local"

// inCluster says whether a URL names a Service in the cluster: a single-label host, or one in .svc or
// .svc.<cluster domain>. Other names count as outside: models and tools there go through a gateway.
func inCluster(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := u.Hostname()
	return host != "" && net.ParseIP(host) == nil &&
		(!strings.Contains(host, ".") || strings.HasSuffix(host, ".svc") || strings.HasSuffix(host, ".svc."+ClusterDomain))
}

// viaGateway says whether Agents reach the provider through the namespace's model gateway:
// it has a key, or it is outside the cluster (0001 §5).
func viaGateway(p *crewkubev1beta1.ModelProvider) bool {
	return p.Spec.CredentialRef != nil || !inCluster(providerURL(p))
}

func gatewayAudience(namespace string) string { return gate.GatewayAudience(namespace) }

func gatewayURL(namespace, provider string) string {
	return "http://" + gatewayName + "." + namespace + ".svc/providers/" + provider
}

// usableBy says whether a Secret's usable-by annotation names user (such as modelprovider/<name>), or everyone.
func usableBy(secret *metav1.PartialObjectMetadata, user string) bool {
	for who := range strings.SplitSeq(secret.Annotations[annotationUsableBy], ",") {
		if who = strings.TrimSpace(who); who == "*" || who == user {
			return true
		}
	}
	return false
}

func gatewayLabels() map[string]string {
	return map[string]string{
		labelName:      gatewayName,
		labelManagedBy: managedBy,
	}
}

func gatewayMeta(namespace string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: gatewayName, Namespace: namespace, Labels: gatewayLabels()}
}

// renderGateway returns the namespace's model gateway for the providers that need it (sorted by name).
// longestRun is the longest run deadline of the Agents it serves: in-flight model calls never outlast it.
func renderGateway(namespace string, providers []*crewkubev1beta1.ModelProvider, longestRun time.Duration,
	c cluster) ([]client.Object, error) {
	file := gate.GatewayFile{Namespace: namespace, Providers: map[string]gate.GatewayProvider{}}
	var keys []corev1.VolumeProjection
	var outsidePorts []int32
	for _, p := range providers {
		gp := gate.GatewayProvider{Protocol: protocols[p.Spec.Type], Upstream: providerURL(p)}
		if ref := p.Spec.CredentialRef; ref != nil {
			gp.KeyHeader, gp.KeyFile = keyHeaders[p.Spec.Type], gatewayKeysPath+"/"+p.Name
			keys = append(keys, corev1.VolumeProjection{Secret: &corev1.SecretProjection{
				Name: ref.Name, Items: []corev1.KeyToPath{{Key: ref.Key, Path: p.Name}},
			}})
		}
		file.Providers[p.Name] = gp
		if !inCluster(gp.Upstream) {
			outsidePorts = append(outsidePorts, urlPort(gp.Upstream))
		}
	}
	data, err := json.Marshal(file)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(data)

	sa := &corev1.ServiceAccount{APIVersion: "v1", Kind: kindServiceAccount, ObjectMeta: gatewayMeta(namespace)}
	role := &rbacv1.Role{
		APIVersion: rbacAPI, Kind: kindRole, ObjectMeta: gatewayMeta(namespace),
		// The gateway reads the Agent and the ModelProvider to check access; never Secrets, which are mounted.
		Rules: []rbacv1.PolicyRule{{APIGroups: []string{crewkubev1beta1.GroupVersion.Group},
			Resources: []string{"agents", "agentprofiles", "agentmemories", "agentknowledges", "modelproviders"}, Verbs: []string{verbGet}}},
	}
	binding := &rbacv1.RoleBinding{
		APIVersion: rbacAPI, Kind: kindRoleBinding, ObjectMeta: gatewayMeta(namespace),
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: kindRole, Name: gatewayName},
		Subjects: []rbacv1.Subject{{Kind: kindServiceAccount, Name: gatewayName, Namespace: namespace}},
	}
	cm := &corev1.ConfigMap{APIVersion: "v1", Kind: kindConfigMap, ObjectMeta: gatewayMeta(namespace),
		Data: map[string]string{configFile: string(data)}}
	svc := &corev1.Service{APIVersion: "v1", Kind: kindService, ObjectMeta: gatewayMeta(namespace),
		Spec: corev1.ServiceSpec{
			Selector: gatewayLabels(),
			Ports: []corev1.ServicePort{
				{Name: portHTTP, Port: 80, TargetPort: intstr.FromString(portHTTP)},
				{Name: portMetrics, Port: 9090, TargetPort: intstr.FromString(portMetrics)},
			},
		}}
	return []client.Object{sa, role, binding, cm,
		gatewayDeployment(namespace, hex.EncodeToString(digest[:])[:10], keys, longestRun, c), svc,
		gatewayIngress(namespace, c), gatewayEgress(namespace, outsidePorts, c),
		oneAtATime(gatewayMeta(namespace), gatewayLabels())}, nil
}

func urlPort(raw string) int32 {
	u, _ := url.Parse(raw)
	if p, err := strconv.ParseInt(u.Port(), 10, 32); err == nil {
		return int32(p)
	}
	if u.Scheme == "http" {
		return 80
	}
	return 443
}

func gatewayDeployment(namespace, digest string, keys []corev1.VolumeProjection, longestRun time.Duration,
	c cluster) *appsv1.Deployment {
	volumes := []corev1.Volume{{Name: volumeConfig, ConfigMap: &corev1.ConfigMapVolumeSource{Name: gatewayName}}}
	mounts := []corev1.VolumeMount{{Name: volumeConfig, MountPath: "/etc/crewkube/gateway", ReadOnly: true}}
	replicas, size := int32(2), resources("50m", "64Mi")
	if c.modelGateway.Replicas > 0 {
		replicas = c.modelGateway.Replicas
	}
	if c.modelGateway.Resources.Requests != nil || c.modelGateway.Resources.Limits != nil {
		size = c.modelGateway.Resources
	}
	if len(keys) > 0 {
		volumes = append(volumes, corev1.Volume{Name: "keys", Projected: &corev1.ProjectedVolumeSource{Sources: keys}})
		mounts = append(mounts, corev1.VolumeMount{Name: "keys", MountPath: gatewayKeysPath, ReadOnly: true})
	}
	return &appsv1.Deployment{
		APIVersion: appsAPI, Kind: kindDeployment, ObjectMeta: gatewayMeta(namespace),
		Spec: appsv1.DeploymentSpec{
			Replicas: &replicas,
			Selector: &metav1.LabelSelector{MatchLabels: gatewayLabels()},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: gatewayLabels(), Annotations: map[string]string{annotationDigest: digest}},
				Spec: corev1.PodSpec{
					ServiceAccountName:        gatewayName,
					TopologySpreadConstraints: spreadOverNodes(gatewayLabels()),
					// Like an agent Pod: drain delay plus the longest call plus a margin. A longer period also
					// delays namespace deletion, which waits for Pods first.
					TerminationGracePeriodSeconds: new(int64(longestRun.Seconds()) + 15),
					SecurityContext:               restrictedPod(),
					Containers: []corev1.Container{{
						Name:  "model-gateway",
						Image: c.gateImage,
						Args:  []string{"--gateway-config=" + gate.GatewayFilePath},
						Ports: []corev1.ContainerPort{
							{Name: portHTTP, ContainerPort: 8080},
							{Name: portMetrics, ContainerPort: 9090},
						},
						LivenessProbe:   httpProbe("/health/live", 3),
						ReadinessProbe:  httpProbe("/health/ready", 3),
						Resources:       size,
						SecurityContext: hardened(),
						VolumeMounts:    mounts,
					}},
					Volumes: volumes,
				},
			},
		},
	}
}

// gatewayIngress admits only agent Pods of the namespace on 8080, and the metrics namespaces on 9090.
func gatewayIngress(namespace string, c cluster) *networkingv1.NetworkPolicy {
	meta := gatewayMeta(namespace)
	meta.Name += "-ingress"
	return &networkingv1.NetworkPolicy{
		APIVersion: networkingAPI, Kind: kindNetworkPolicy, ObjectMeta: meta,
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: gatewayLabels()},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: withMetricsRule([]networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{labelName: agentAppName}}}},
				Ports: []networkingv1.NetworkPolicyPort{port(8080, corev1.ProtocolTCP)},
			}}, c),
		},
	}
}

// gatewayEgress adds to in-cluster traffic the ports of providers outside the cluster, to any
// address: NetworkPolicy cannot name hosts whose addresses change (0001 §7.1).
func gatewayEgress(namespace string, outsidePorts []int32, c cluster) *networkingv1.NetworkPolicy {
	meta := gatewayMeta(namespace)
	meta.Name += "-egress"
	rules := clusterEgress(c)
	slices.Sort(outsidePorts)
	for _, p := range slices.Compact(outsidePorts) {
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{
				{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0"}},
				{IPBlock: &networkingv1.IPBlock{CIDR: "::/0"}},
			},
			Ports: []networkingv1.NetworkPolicyPort{port(p, corev1.ProtocolTCP)},
		})
	}
	return &networkingv1.NetworkPolicy{
		APIVersion: networkingAPI, Kind: kindNetworkPolicy, ObjectMeta: meta,
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: gatewayLabels()},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress:      rules,
		},
	}
}

// gatewayObjects names every object renderGateway returns, for removal.
func gatewayObjects(namespace string) []client.Object {
	meta := func(suffix string) metav1.ObjectMeta {
		m := gatewayMeta(namespace)
		m.Name += suffix
		return m
	}
	return []client.Object{
		&corev1.ServiceAccount{ObjectMeta: meta("")}, &rbacv1.Role{ObjectMeta: meta("")},
		&rbacv1.RoleBinding{ObjectMeta: meta("")}, &corev1.ConfigMap{ObjectMeta: meta("")},
		&appsv1.Deployment{ObjectMeta: meta("")}, &corev1.Service{ObjectMeta: meta("")},
		&networkingv1.NetworkPolicy{ObjectMeta: meta("-ingress")}, &networkingv1.NetworkPolicy{ObjectMeta: meta("-egress")},
		&policyv1.PodDisruptionBudget{ObjectMeta: meta("")},
	}
}
