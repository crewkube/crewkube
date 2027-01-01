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
	"maps"
	"path"
	"slices"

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
	egressName      = "crewkube-egress-gateway"
	egressTokenFile = "egress-gateway-token"
	egressKeysPath  = "/etc/crewkube/credentials"
	egressCAFile    = "ca.pem"
)

// egressSettings are the operator's settings for every egress gateway (Helm values egressGateway.*).
type egressSettings struct {
	// privateNetworks are CIDRs outside the cluster that the gateway may reach although they are private.
	privateNetworks []string
	// ca is extra trusted CA certificates (PEM), for servers with a company CA.
	ca string
}

// egressURL is where gates call an outside ToolProvider: the namespace's egress gateway, which names the
// ToolProvider and never takes a URL from the gate (0001 §7.1).
func egressURL(namespace, toolProvider string) string {
	return "http://" + egressName + "." + namespace + ".svc/toolproviders/" + toolProvider
}

func egressLabels() map[string]string {
	return map[string]string{labelName: egressName, labelManagedBy: managedBy}
}

func egressMeta(namespace, suffix string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: egressName + suffix, Namespace: namespace, Labels: egressLabels()}
}

// renderEgress returns the namespace's egress gateway for its ToolProviders outside the cluster (sorted
// by name). Their credentials are mounted into the gateway only, never into an agent Pod.
func renderEgress(namespace string, providers []*crewkubev1beta1.ToolProvider, s egressSettings, c cluster) ([]client.Object, error) {
	file := gate.EgressFile{Namespace: namespace, ToolProviders: map[string]gate.EgressTarget{}, PrivateNetworks: s.privateNetworks}
	data := map[string]string{}
	if s.ca != "" {
		file.CAFile = path.Dir(gate.EgressFilePath) + "/" + egressCAFile
		data[egressCAFile] = s.ca
	}
	var keys []corev1.VolumeProjection
	ports := make([]int32, 0, len(providers))
	for _, p := range providers {
		t := gate.EgressTarget{URL: p.Spec.URL}
		if p.Spec.Protocol == crewkubev1beta1.ProtocolA2A {
			t.CardURL = agentCardURL(p.Spec.URL)
		}
		if ref := p.Spec.CredentialRef; ref != nil {
			t.CredentialHeader, t.CredentialFile = ref.Header, egressKeysPath+"/"+p.Name
			keys = append(keys, corev1.VolumeProjection{Secret: &corev1.SecretProjection{
				Name:  ref.Name,
				Items: []corev1.KeyToPath{{Key: ref.Key, Path: p.Name}},
				// A Secret deleted later fails that ToolProvider's calls, not the gateway's other ones.
				Optional: new(true),
			}})
		}
		file.ToolProviders[p.Name] = t
		ports = append(ports, urlPort(p.Spec.URL))
	}
	b, err := json.Marshal(file)
	if err != nil {
		return nil, err
	}
	data[path.Base(gate.EgressFilePath)] = string(b)
	sum := sha256.New()
	for _, k := range slices.Sorted(maps.Keys(data)) {
		sum.Write([]byte(k + "\x00" + data[k] + "\x00"))
	}
	digest := hex.EncodeToString(sum.Sum(nil))[:10]

	sa := &corev1.ServiceAccount{APIVersion: "v1", Kind: kindServiceAccount, ObjectMeta: egressMeta(namespace, "")}
	role := &rbacv1.Role{
		APIVersion: rbacAPI, Kind: kindRole, ObjectMeta: egressMeta(namespace, ""),
		// The gateway reads the Agent and the ToolProvider to check access; never Secrets, which are mounted.
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{crewkubev1beta1.GroupVersion.Group}, Resources: []string{"agents", "toolproviders"}, Verbs: []string{verbGet}},
			{APIGroups: []string{crewkubev1beta1.GroupVersion.Group}, Resources: []string{"agentpolicies"}, Verbs: []string{"list"}},
		},
	}
	binding := &rbacv1.RoleBinding{
		APIVersion: rbacAPI, Kind: kindRoleBinding, ObjectMeta: egressMeta(namespace, ""),
		RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: kindRole, Name: egressName},
		Subjects: []rbacv1.Subject{{Kind: kindServiceAccount, Name: egressName, Namespace: namespace}},
	}
	cm := &corev1.ConfigMap{APIVersion: "v1", Kind: kindConfigMap, ObjectMeta: egressMeta(namespace, ""), Data: data}
	svc := &corev1.Service{APIVersion: "v1", Kind: kindService, ObjectMeta: egressMeta(namespace, ""),
		Spec: corev1.ServiceSpec{
			Selector: egressLabels(),
			Ports: []corev1.ServicePort{
				{Name: portHTTP, Port: 80, TargetPort: intstr.FromString(portHTTP)},
				{Name: portMetrics, Port: 9090, TargetPort: intstr.FromString(portMetrics)},
			},
		}}
	return []client.Object{sa, role, binding, cm, egressDeployment(namespace, digest, keys, c), svc,
		egressIngress(namespace, c), egressEgress(namespace, ports, s.privateNetworks, c),
		oneAtATime(egressMeta(namespace, ""), egressLabels())}, nil
}

func egressDeployment(namespace, digest string, keys []corev1.VolumeProjection, c cluster) *appsv1.Deployment {
	volumes := []corev1.Volume{{Name: volumeConfig, ConfigMap: &corev1.ConfigMapVolumeSource{Name: egressName}}}
	mounts := []corev1.VolumeMount{{Name: volumeConfig, MountPath: path.Dir(gate.EgressFilePath), ReadOnly: true}}
	if len(keys) > 0 {
		volumes = append(volumes, corev1.Volume{Name: "credentials", Projected: &corev1.ProjectedVolumeSource{Sources: keys}})
		mounts = append(mounts, corev1.VolumeMount{Name: "credentials", MountPath: egressKeysPath, ReadOnly: true})
	}
	return &appsv1.Deployment{
		APIVersion: appsAPI, Kind: kindDeployment, ObjectMeta: egressMeta(namespace, ""),
		Spec: appsv1.DeploymentSpec{
			Replicas: new(int32(2)),
			Selector: &metav1.LabelSelector{MatchLabels: egressLabels()},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: egressLabels(), Annotations: map[string]string{annotationDigest: digest}},
				Spec: corev1.PodSpec{
					ServiceAccountName:        egressName,
					TopologySpreadConstraints: spreadOverNodes(egressLabels()),
					// A tool call can wait for an approval up to its run's deadline; the gate retries a
					// connection the gateway closes, so a short drain is enough.
					TerminationGracePeriodSeconds: new(int64(60)),
					SecurityContext:               restrictedPod(),
					Containers: []corev1.Container{{
						Name:  "egress-gateway",
						Image: c.gateImage,
						Args:  []string{"--egress-config=" + gate.EgressFilePath},
						Ports: []corev1.ContainerPort{
							{Name: portHTTP, ContainerPort: 8080},
							{Name: portMetrics, ContainerPort: 9090},
						},
						LivenessProbe:   httpProbe("/health/live", 3),
						ReadinessProbe:  httpProbe("/health/ready", 3),
						Resources:       resources("50m", "64Mi"),
						SecurityContext: hardened(),
						VolumeMounts:    mounts,
					}},
					Volumes: volumes,
				},
			},
		},
	}
}

// egressIngress admits only agent Pods of the namespace on 8080, and the metrics namespaces on 9090.
func egressIngress(namespace string, c cluster) *networkingv1.NetworkPolicy {
	return &networkingv1.NetworkPolicy{
		APIVersion: networkingAPI, Kind: kindNetworkPolicy, ObjectMeta: egressMeta(namespace, "-ingress"),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: egressLabels()},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
			Ingress: withMetricsRule([]networkingv1.NetworkPolicyIngressRule{{
				From: []networkingv1.NetworkPolicyPeer{{PodSelector: &metav1.LabelSelector{
					MatchLabels: map[string]string{labelName: agentAppName}}}},
				Ports: []networkingv1.NetworkPolicyPort{port(8080, corev1.ProtocolTCP)},
			}}, c),
		},
	}
}

// privateRanges are left out of the egress gateway's internet rule: the gateway refuses them itself,
// and the NetworkPolicy keeps it from reaching them should that check ever fail.
var privateRanges = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "169.254.0.0/16", "127.0.0.0/8"}

// egressEgress lets the gateway reach the DNS and the API server, and the ports of its ToolProviders
// on the internet and the configured private networks; nothing else in the cluster.
func egressEgress(namespace string, ports []int32, privateNetworks []string, c cluster) *networkingv1.NetworkPolicy {
	rules := baseEgress(c)
	slices.Sort(ports)
	ports = slices.Compact(ports)
	policyPorts := make([]networkingv1.NetworkPolicyPort, 0, len(ports))
	for _, p := range ports {
		policyPorts = append(policyPorts, port(p, corev1.ProtocolTCP))
	}
	to := make([]networkingv1.NetworkPolicyPeer, 0, 2+len(privateNetworks))
	to = append(to, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: privateRanges}},
		networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: "::/0", Except: []string{"fc00::/7", "fe80::/10", "::1/128"}}})
	for _, cidr := range privateNetworks {
		to = append(to, networkingv1.NetworkPolicyPeer{IPBlock: &networkingv1.IPBlock{CIDR: cidr}})
	}
	rules = append(rules, networkingv1.NetworkPolicyEgressRule{To: to, Ports: policyPorts})
	return &networkingv1.NetworkPolicy{
		APIVersion: networkingAPI, Kind: kindNetworkPolicy, ObjectMeta: egressMeta(namespace, "-egress"),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: metav1.LabelSelector{MatchLabels: egressLabels()},
			PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeEgress},
			Egress:      rules,
		},
	}
}

// egressObjects names every object renderEgress returns, for removal.
func egressObjects(namespace string) []client.Object {
	return []client.Object{
		&corev1.ServiceAccount{ObjectMeta: egressMeta(namespace, "")}, &rbacv1.Role{ObjectMeta: egressMeta(namespace, "")},
		&rbacv1.RoleBinding{ObjectMeta: egressMeta(namespace, "")}, &corev1.ConfigMap{ObjectMeta: egressMeta(namespace, "")},
		&appsv1.Deployment{ObjectMeta: egressMeta(namespace, "")}, &corev1.Service{ObjectMeta: egressMeta(namespace, "")},
		&networkingv1.NetworkPolicy{ObjectMeta: egressMeta(namespace, "-ingress")},
		&networkingv1.NetworkPolicy{ObjectMeta: egressMeta(namespace, "-egress")},
		&policyv1.PodDisruptionBudget{ObjectMeta: egressMeta(namespace, "")},
	}
}
