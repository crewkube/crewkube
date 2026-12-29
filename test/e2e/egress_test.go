//go:build e2e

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

package e2e

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// outsideCerts writes a CA and a server certificate for ip into dir: ca.pem, tls.crt, tls.key.
func outsideCerts(dir, ip string) {
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "crewkube e2e CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour), IsCA: true,
		KeyUsage: x509.KeyUsageCertSign, BasicConstraintsValid: true}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	Expect(err).NotTo(HaveOccurred())
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: ip},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IPAddresses: []net.IP{net.ParseIP(ip), net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, caKey)
	Expect(err).NotTo(HaveOccurred())
	keyDER, _ := x509.MarshalECPrivateKey(key)
	for name, block := range map[string]*pem.Block{
		"ca.pem": {Type: "CERTIFICATE", Bytes: caDER}, "tls.crt": {Type: "CERTIFICATE", Bytes: leafDER},
		"tls.key": {Type: "EC PRIVATE KEY", Bytes: keyDER},
	} {
		Expect(os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o644)).To(Succeed())
	}
}

func docker(args ...string) string {
	out, err := utils.Run(exec.Command("docker", args...))
	Expect(err).NotTo(HaveOccurred(), out)
	return strings.TrimSpace(out)
}

// Acceptance row Egress (0001 §13): an MCP server outside the cluster, a container on kind's Docker
// network, is reached only through the namespace's egress gateway, which holds its credential.
var _ = Describe("Egress", Ordered, func() {
	container := "crewkube-e2e-outside-mcp-" + os.Getenv("KIND_CLUSTER")
	var ip, hostPort, certs string

	// calls lists the outside server's calls, read from the host through its published port.
	calls := func() string {
		pool := x509.NewCertPool()
		pem, _ := os.ReadFile(filepath.Join(certs, "ca.pem"))
		pool.AppendCertsFromPEM(pem)
		c := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
		resp, err := c.Get("https://127.0.0.1:" + hostPort + "/mcp/calls")
		if err != nil {
			return err.Error()
		}
		defer func() { _ = resp.Body.Close() }()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}

	BeforeAll(func() {
		deployAgent()
		_, _ = utils.Run(exec.Command("docker", "rm", "-f", container))
		certs = GinkgoT().TempDir()
		Expect(os.Chmod(certs, 0o755)).To(Succeed())
		// The certificate names the address, which is known once a container runs: run one over plain
		// HTTP to get an address, then the HTTPS server on the same address.
		docker("run", "-d", "--name", container, "--network", "kind", "ghcr.io/crewkube/fakemcp:dev")
		ip = docker("inspect", "-f", "{{.NetworkSettings.Networks.kind.IPAddress}}", container)
		docker("rm", "-f", container)
		outsideCerts(certs, ip)
		docker("run", "-d", "--name", container, "--network", "kind", "--ip", ip, "-p", "127.0.0.1::8443",
			"-v", certs+":/certs:ro", "ghcr.io/crewkube/fakemcp:dev", "-listen", ":8443",
			"-tls-cert", "/certs/tls.crt", "-tls-key", "/certs/tls.key", "-credential-header", "X-Api-Key", "-tools", outsideTools)
		_, hostPort, _ = strings.Cut(docker("port", container, "8443/tcp"), "127.0.0.1:")
		Eventually(calls, "30s", "1s").Should(MatchRegexp(`^(null|\[)`)) // up, and over HTTPS

		err := redeploy(fmt.Sprintf("DEPLOY_ARGS=--set egressGateway.privateNetworks={%s/32} "+
			"--set-file egressGateway.caBundle=%s", ip, filepath.Join(certs, "ca.pem")))
		Expect(err).NotTo(HaveOccurred())
		// The webhook can still route to the operator Pod the redeploy replaced: retry until it answers.
		Eventually(func() error {
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(fmt.Sprintf(egressYAML, ip))
			_, err := utils.Run(cmd)
			return err
		}, "2m", "5s").Should(Succeed())
		kubectl("rollout", "status", "deployment/fakemodel-egress", "--timeout=3m")
		Eventually(func() string {
			return kubectl("get", "toolprovider", "outside", "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status}`)
		}, "3m", "2s").Should(Equal("True"))
		waitAgentReady("researcher")
	})
	AfterAll(func() {
		kubectl("delete", "agent", "researcher", "--ignore-not-found")
		kubectl("delete", "toolprovider", "outside", "--ignore-not-found")
		kubectl("delete", "deployment,service", "fakemodel-egress", "--ignore-not-found")
		kubectl("delete", "modelprovider", "egress-model", "--ignore-not-found")
		kubectl("delete", "secret", "outside-key", "--ignore-not-found")
		_, _ = utils.Run(exec.Command("docker", "rm", "-f", container))
		_ = redeploy()
		removeAgent()
	})

	It("reaches a tool server outside the cluster only through the egress gateway, with a credential the agent Pod never holds", func() {
		status, body := postBody("egress-call", "http://researcher/v1/interfaces/ask/v1", callerToken(), `{"prompt":"look it up"}`)
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring("lookupOrder"))
		Expect(body).NotTo(ContainSubstring("ToolFailed"))
		got := calls()
		Expect(got).To(ContainSubstring(`"credential":"outside-key"`))
		Expect(got).NotTo(ContainSubstring(`"audience"`), "the gate's token never leaves the cluster")

		// The agent Pod has no Secret with the credential, and its network policy keeps it from the server.
		Expect(kubectl("get", "deployment", "researcher", "-o", "jsonpath={.spec.template.spec.volumes}")).NotTo(ContainSubstring("outside-key"))
		// A long-running Pod with the agent's label: kindnet applies a new Pod's policy only after a while.
		kubectl("run", "egress-direct", "--restart=Never", "--labels=crewkube.com/agent=researcher", "--image="+curlImage,
			"--command", "--", "sleep", "600")
		defer kubectl("delete", "pod", "egress-direct", "--wait=false")
		kubectl("wait", "--for=condition=Ready", "pod/egress-direct", "--timeout=3m")
		direct := func() string {
			out, _ := exec.Command("kubectl", "-n", agentNS, "exec", "egress-direct", "--", "curl", "-sk", "-o", "/dev/null",
				"--connect-timeout", "5", "-w", "%{http_code}", "https://"+ip+":8443/mcp").Output() // unlogged
			return string(out)
		}
		Eventually(direct, "1m", "5s").Should(Equal("000"))
		Consistently(direct, "15s", "5s").Should(Equal("000"))
		// The gateway admits agent Pods only, and of them only gates with a token for it.
		status, body = curlAs("egress-stranger", "app.kubernetes.io/name=crewkube-agent", "-H", "Authorization: Bearer "+callerToken(),
			"http://crewkube-egress-gateway/toolproviders/outside")
		Expect(status).To(Equal("401"), body)
	})

	It("keeps reaching the tool server while one of the gateway's two replicas stops", func() {
		duringReplicaStop(agentNS, "app.kubernetes.io/name=crewkube-egress-gateway", func(i int) (string, string) {
			status, body := postBody(fmt.Sprint("egress-ha-", i), "http://researcher/v1/interfaces/ask/v1", callerToken(),
				`{"prompt":"look it up"}`)
			if strings.Contains(body, "ToolFailed") {
				return "tool failed", body
			}
			return status, body
		})
	})

	It("refuses a ToolProvider host a Hard egress rule does not allow, at rollout and in the gateway", func() {
		ask := func(name string) (string, string) {
			return postBody(name, "http://researcher/v1/interfaces/ask/v1", callerToken(), `{"prompt":"look it up"}`)
		}
		applyStdin(policy("egress-hosts", `  egress:
    enforcement: Hard
    allowedHosts: [api.example.com]
`))
		DeferCleanup(func() { kubectl("delete", "agentpolicy", "egress-hosts", "--ignore-not-found") })
		Eventually(func() string {
			return kubectl("get", "agent", "researcher", "-o", `jsonpath={.status.conditions[?(@.type=="PolicyCompliant")].message}`)
		}, "1m", "2s").Should(Equal("AgentPolicy egress-hosts: egress rule, spec.tools[0]"))
		Eventually(func() string { s, _ := ask("egress-suspended"); return s }, "3m", "5s").Should(Equal("503"))

		// The gateway checks the rule itself, so a gate that still called would be refused too.
		gateToken := token("researcher", "crewkube.com/"+agentNS+"/egress-gateway")
		Eventually(func() string {
			_, body := curlAs("egress-policy", "app.kubernetes.io/name=crewkube-agent", "-H", "Authorization: Bearer "+gateToken,
				"http://crewkube-egress-gateway/toolproviders/outside")
			return body
		}, "1m", "5s").Should(ContainSubstring("AgentPolicy egress-hosts does not allow the host of ToolProvider outside"))

		kubectl("delete", "agentpolicy", "egress-hosts")
		Eventually(func() string { s, _ := ask("egress-resumed"); return s }, "3m", "5s").Should(Equal("200"))
	})

	// The blueprint as its README says, with the carrier's URL pointing at the outside server.
	It("runs the carrier-tracking blueprint: the carrier's tool outside the cluster, its key only in the egress gateway", func() {
		DeferCleanup(func() {
			_, _ = utils.Run(exec.Command("kubectl", "delete", "-k", "blueprints/carrier-tracking", "--wait", "--timeout=3m"))
		})
		Eventually(func() error {
			_, err := utils.Run(exec.Command("kubectl", "apply", "-k", "blueprints/carrier-tracking"))
			return err
		}, "1m", "3s").Should(Succeed())
		in := func(args ...string) string {
			out, err := utils.Run(exec.Command("kubectl", append([]string{"-n", "logistics"}, args...)...))
			Expect(err).NotTo(HaveOccurred(), out)
			return strings.TrimSpace(out)
		}
		in("patch", "toolprovider", "carrier", "--type=merge", "-p", `{"spec":{"url":"https://`+ip+`:8443/mcp"}}`)
		applyStdin(`{"apiVersion":"crewkube.com/v1beta1","kind":"ModelProvider","metadata":{"name":"model","namespace":"logistics"},` +
			`"spec":{"type":"openai-compatible","url":"http://fakemodel.` + agentNS + `/v1"}}`)
		waitAgentReadyIn("logistics", "shipment-exceptions")

		bearer := in("create", "token", "carrier-events", "--audience", "crewkube.com/logistics")
		input, err := os.ReadFile("blueprints/shipment-exceptions/samples/address.json")
		Expect(err).NotTo(HaveOccurred())
		var status, body string
		Eventually(func() string { // 000: kindnet has not yet programmed the new Pod's NetworkPolicy
			status, body = curlAs("carrier-call", "", "-H", "Content-Type: application/json", "-H", "Authorization: Bearer "+bearer,
				"-d", string(input), "http://shipment-exceptions.logistics/v1/interfaces/handle/v1")
			return status
		}, "2m", "5s").ShouldNot(Equal("000"))
		Expect(status).To(Equal("200"), body)
		Expect(lastLine(body)).To(ContainSubstring(`"decision":`))
		Expect(calls()).To(ContainSubstring(`"tool":"track_parcel"`))
		Expect(calls()).To(ContainSubstring(`"credential":"replace-with-your-carrier-api-key"`))
		Expect(in("get", "deployment", "shipment-exceptions", "-o", "jsonpath={.spec.template.spec.volumes}")).
			NotTo(ContainSubstring("carrier-key"))
	})
})

// outsideTools are the tools of the server outside the cluster: the researcher's and the carrier's.
const outsideTools = `[{"name":"lookupOrder","description":"Look up an order.",` +
	`"inputSchema":{"type":"object","properties":{"orderId":{"type":"string"}},"required":["orderId"]}},` +
	`{"name":"track_parcel","description":"A parcel's tracking history.",` +
	`"inputSchema":{"type":"object","properties":{"trackingNumber":{"type":"string"}},"required":["trackingNumber"]}}]`

// egressYAML (%s: the outside server's address): its credential, a ToolProvider outside the cluster,
// and an Agent whose fake model calls every tool it is offered.
const egressYAML = `apiVersion: v1
kind: Secret
metadata:
  name: outside-key
  namespace: crewkube-demo
  annotations:
    crewkube.com/usable-by: toolprovider/outside
stringData:
  key: outside-key
---
apiVersion: crewkube.com/v1beta1
kind: ToolProvider
metadata:
  name: outside
  namespace: crewkube-demo
spec:
  protocol: mcp
  url: https://%[1]s:8443/mcp
  credentialRef:
    name: outside-key
    key: key
    header: X-Api-Key
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: fakemodel-egress
  namespace: crewkube-demo
spec:
  selector:
    matchLabels:
      app: fakemodel-egress
  template:
    metadata:
      labels:
        app: fakemodel-egress
    spec:
      automountServiceAccountToken: false
      securityContext:
        runAsNonRoot: true
      containers:
        - name: fakemodel
          image: ghcr.io/crewkube/fakemodel:dev
          args: ["-call-all-tools"]
          ports:
            - containerPort: 8080
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities:
              drop:
                - ALL
---
apiVersion: v1
kind: Service
metadata:
  name: fakemodel-egress
  namespace: crewkube-demo
spec:
  selector:
    app: fakemodel-egress
  ports:
    - port: 80
      targetPort: 8080
---
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: egress-model
  namespace: crewkube-demo
spec:
  type: openai-compatible
  url: http://fakemodel-egress/v1
---
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: researcher
  namespace: crewkube-demo
spec:
  instructions: Look things up.
  model:
    provider: egress-model
    name: fake
  tools:
    - name: lookupOrder
      description: Look up an order.
      target:
        toolProvider:
          name: outside
          tool: lookupOrder
  callers:
    - serviceAccount: caller
`
