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

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/crewkube/crewkube/internal/protocol"
)

// Labels and annotations on generated objects.
const (
	labelAgent       = "crewkube.com/agent"
	labelConfig      = "crewkube.com/config"
	annotationDigest = "crewkube.com/config-digest"
)

// cluster is what rendering needs to know about the cluster and the operator.
type cluster struct {
	gateImage string
	// apiServer are the API server's addresses (ClusterIP and endpoints) with their ports;
	// the gate reads the issuer keys from it (0001 §7.2).
	apiServer []apiAddress
	// metricsNamespaces may scrape port 9090 (0001 §7.1).
	metricsNamespaces []string
}

type apiAddress struct {
	ip   string
	port int32
}

func configMapName(e *effective) string { return e.name + "-" + e.digest }

func labels(e *effective) map[string]string {
	return map[string]string{
		labelAgent:                     e.name,
		"app.kubernetes.io/name":       "crewkube-agent",
		"app.kubernetes.io/instance":   e.name,
		"app.kubernetes.io/managed-by": "crewkube",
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
		APIVersion: "v1", Kind: "ConfigMap",
		ObjectMeta: objectMeta(e, configMapName(e)),
		Immutable:  new(true),
		Data:       map[string]string{"agent.json": string(agentJSON), "gate.json": string(gateJSON)},
	}
	maps.Copy(cm.Data, e.skillData)
	cm.Labels[labelConfig] = "true"

	sa := &corev1.ServiceAccount{
		APIVersion: "v1", Kind: "ServiceAccount",
		ObjectMeta:                   objectMeta(e, e.name),
		AutomountServiceAccountToken: new(false),
	}

	svc := &corev1.Service{
		APIVersion: "v1", Kind: "Service",
		ObjectMeta: objectMeta(e, e.name),
		Spec: corev1.ServiceSpec{
			Selector: map[string]string{labelAgent: e.name},
			Ports: []corev1.ServicePort{
				{Name: "http", Port: 80, TargetPort: intstr.FromString("http")},
				{Name: "metrics", Port: 9090, TargetPort: intstr.FromString("metrics")},
			},
		},
	}

	return []client.Object{cm, sa, deployment(e, c), svc, ingressPolicy(e, c), egressPolicy(e, c)}, nil
}

func deployment(e *effective, c cluster) *appsv1.Deployment {
	hardened := &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false),
		ReadOnlyRootFilesystem:   new(true),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
	configMount := corev1.VolumeMount{Name: "agent-config", MountPath: "/etc/crewkube/agent", ReadOnly: true}
	podLabels := labels(e)

	return &appsv1.Deployment{
		APIVersion: "apps/v1", Kind: "Deployment",
		ObjectMeta: objectMeta(e, e.name),
		Spec: appsv1.DeploymentSpec{
			Replicas: new(e.replicas),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{labelAgent: e.name}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: podLabels, Annotations: map[string]string{annotationDigest: e.digest}},
				Spec: corev1.PodSpec{
					ServiceAccountName: e.name,
					// Only the gate gets a token (below); the runner has no Kubernetes credentials (0002 §1).
					AutomountServiceAccountToken: new(false),
					// Drain delay (5 s) plus the longest call plus a margin (0002 §8).
					TerminationGracePeriodSeconds: new(int64(e.timeout.Seconds()) + 15),
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot:   new(true),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Containers: []corev1.Container{
						{
							Name:  "crewkube-gate",
							Image: c.gateImage,
							Ports: []corev1.ContainerPort{
								{Name: "http", ContainerPort: 8080},
								{Name: "metrics", ContainerPort: 9090},
							},
							LivenessProbe:   httpProbe("/health/live", 3),
							ReadinessProbe:  httpProbe("/health/ready", 3),
							Resources:       e.gateResources,
							SecurityContext: hardened,
							VolumeMounts: []corev1.VolumeMount{
								{Name: "gate-token", MountPath: "/var/run/secrets/kubernetes.io/serviceaccount", ReadOnly: true},
								configMount,
								{Name: "gate-config", MountPath: "/etc/crewkube/gate", ReadOnly: true},
							},
						},
						{
							Name:  "runner",
							Image: e.runnerImage,
							// The kubelet cannot reach loopback; the probe goes through the gate and tolerates its restart (0002 §7).
							LivenessProbe:   httpProbe("/health/runner/live", 6),
							Resources:       e.runnerResources,
							SecurityContext: hardened,
							VolumeMounts:    runnerMounts(e, configMount),
						},
					},
					Volumes: append([]corev1.Volume{
						{Name: "gate-token", Projected: &corev1.ProjectedVolumeSource{
							Sources: []corev1.VolumeProjection{
								{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token", ExpirationSeconds: new(int64(3600))}},
								{ConfigMap: &corev1.ConfigMapProjection{
									Name:  "kube-root-ca.crt",
									Items: []corev1.KeyToPath{{Key: "ca.crt", Path: "ca.crt"}},
								}},
							},
						}},
						configVolume("agent-config", configMapName(e), "agent.json"),
						configVolume("gate-config", configMapName(e), "gate.json"),
					}, skillsVolume(e)...),
				},
			},
		},
	}
}

// runnerMounts gives the runner its configuration and, read-only, its skills; the gate needs neither skills nor tokens of the runner.
func runnerMounts(e *effective, config corev1.VolumeMount) []corev1.VolumeMount {
	if len(e.skillItems) == 0 {
		return []corev1.VolumeMount{config}
	}
	return []corev1.VolumeMount{config, {Name: "skills", MountPath: protocol.SkillsPath, ReadOnly: true}}
}

func skillsVolume(e *effective) []corev1.Volume {
	if len(e.skillItems) == 0 {
		return nil
	}
	return []corev1.Volume{{Name: "skills", ConfigMap: &corev1.ConfigMapVolumeSource{
		Name: configMapName(e), Items: e.skillItems,
	}}}
}

func httpProbe(path string, failureThreshold int32) *corev1.Probe {
	return &corev1.Probe{
		HTTPGet:          &corev1.HTTPGetAction{Path: path, Port: intstr.FromString("http")},
		PeriodSeconds:    10,
		FailureThreshold: failureThreshold,
	}
}

// configVolume mounts one key of the configuration ConfigMap as config.json.
func configVolume(name, configMap, key string) corev1.Volume {
	return corev1.Volume{Name: name, ConfigMap: &corev1.ConfigMapVolumeSource{
		Name:  configMap,
		Items: []corev1.KeyToPath{{Key: key, Path: "config.json"}},
	}}
}

func port(p int32, proto corev1.Protocol) networkingv1.NetworkPolicyPort {
	return networkingv1.NetworkPolicyPort{Protocol: new(proto), Port: new(intstr.FromInt32(p))}
}

// ingressPolicy admits only the gate's ports: 8080 from the cluster, 9090 from the metrics namespaces (0001 §7.1).
func ingressPolicy(e *effective, c cluster) *networkingv1.NetworkPolicy {
	rules := []networkingv1.NetworkPolicyIngressRule{{
		From:  []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{}}},
		Ports: []networkingv1.NetworkPolicyPort{port(8080, corev1.ProtocolTCP)},
	}}
	if len(c.metricsNamespaces) > 0 {
		rules = append(rules, networkingv1.NetworkPolicyIngressRule{
			From: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{
				MatchExpressions: []metav1.LabelSelectorRequirement{{
					Key: "kubernetes.io/metadata.name", Operator: metav1.LabelSelectorOpIn, Values: c.metricsNamespaces,
				}},
			}}},
			Ports: []networkingv1.NetworkPolicyPort{port(9090, corev1.ProtocolTCP)},
		})
	}
	return &networkingv1.NetworkPolicy{
		APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy",
		ObjectMeta: objectMeta(e, e.name+"-ingress"),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{labelAgent: e.name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress:     rules,
		},
	}
}

// egressPolicy allows the cluster DNS, Pods in the cluster, and the API server; never the internet (0001 §7.1).
func egressPolicy(e *effective, c cluster) *networkingv1.NetworkPolicy {
	rules := make([]networkingv1.NetworkPolicyEgressRule, 0, 2+len(c.apiServer))
	rules = append(rules,
		networkingv1.NetworkPolicyEgressRule{
			To: []networkingv1.NetworkPolicyPeer{{
				NamespaceSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"kubernetes.io/metadata.name": "kube-system"}},
				PodSelector:       &metav1.LabelSelector{MatchLabels: map[string]string{"k8s-app": "kube-dns"}},
			}},
			Ports: []networkingv1.NetworkPolicyPort{port(53, corev1.ProtocolUDP), port(53, corev1.ProtocolTCP)},
		},
		networkingv1.NetworkPolicyEgressRule{To: []networkingv1.NetworkPolicyPeer{{NamespaceSelector: &metav1.LabelSelector{}}}},
	)
	for _, a := range c.apiServer {
		rules = append(rules, networkingv1.NetworkPolicyEgressRule{
			To:    []networkingv1.NetworkPolicyPeer{{IPBlock: &networkingv1.IPBlock{CIDR: hostCIDR(a.ip)}}},
			Ports: []networkingv1.NetworkPolicyPort{port(a.port, corev1.ProtocolTCP)},
		})
	}
	return &networkingv1.NetworkPolicy{
		APIVersion: "networking.k8s.io/v1", Kind: "NetworkPolicy",
		ObjectMeta: objectMeta(e, e.name+"-egress"),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{labelAgent: e.name}},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress:      rules,
		},
	}
}

func hostCIDR(ip string) string {
	for _, ch := range ip {
		if ch == ':' {
			return ip + "/128"
		}
	}
	return ip + "/32"
}
