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
	"encoding/json"
	"os/exec"
	"regexp"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/crewkube/crewkube/test/utils"
)

// artifactsYAML is the fake S3 store (the fakemcp image in -s3 mode) as the namespace's s3 StateStore,
// and the Agent reports on the test runner, which writes an input's report as an artifact.
const artifactsYAML = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: fakes3
  namespace: crewkube-demo
spec:
  selector:
    matchLabels:
      app: fakes3
  template:
    metadata:
      labels:
        app: fakes3
    spec:
      automountServiceAccountToken: false
      containers:
        - name: fakes3
          image: ghcr.io/crewkube/fakemcp:dev
          args: ["-s3", "agents-key=crewkube-demo/"]
          ports:
            - containerPort: 8080
---
apiVersion: v1
kind: Service
metadata:
  name: fakes3
  namespace: crewkube-demo
spec:
  selector:
    app: fakes3
  ports:
    - port: 80
      targetPort: 8080
---
apiVersion: v1
kind: Secret
metadata:
  name: s3
  namespace: crewkube-demo
  annotations:
    crewkube.com/usable-by: statestore/files
stringData:
  secret: not-checked-by-the-fake
---
apiVersion: crewkube.com/v1alpha1
kind: StateStore
metadata:
  name: files
  namespace: crewkube-demo
spec:
  type: s3
  url: http://fakes3.crewkube-demo.svc/agents
  username: agents-key
  credentialRef:
    name: s3
    key: secret
  serves: [artifacts]
---
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata:
  name: reports
  namespace: crewkube-demo
spec:
  instructions: Write reports.
  model:
    provider: local
    name: qwen3:0.6b
  runner:
    image: ghcr.io/crewkube/checkpointrunner:dev
  limits:
    maxArtifactBytes: 1Ki
  interfaces:
    - name: report
      version: v1
      inputSchema:
        type: object
        properties:
          report: {type: string}
          doc: {type: object}
        required: [report]
      outputSchema:
        type: object
        properties:
          report: {type: object, format: crewkube-artifact}
        required: [report]
      allowedCallers:
        - serviceAccount: caller
        - serviceAccount: stranger
`

// Acceptance row Artifacts (0001 §13): a run writes a file through its gate and answers a reference;
// the caller downloads it through the gate and passes it on unchanged; another caller can do neither.
var _ = Describe("Artifacts", Ordered, func() {
	reports := "http://reports/v1/interfaces/report/v1"
	runID := regexp.MustCompile(`(?im)^Crewkube-Run-Id: *(\S+)`)
	var ref map[string]any
	var download string

	BeforeAll(func() {
		deployAgent()
		Eventually(func() error {
			cmd := exec.Command("kubectl", "apply", "-f", "-")
			cmd.Stdin = strings.NewReader(artifactsYAML)
			_, err := utils.Run(cmd)
			return err
		}, "1m", "3s").Should(Succeed())
		kubectl("rollout", "status", "deployment/fakes3", "--timeout=3m")
		Eventually(func() string {
			return kubectl("get", "statestore", "files", "-o", `jsonpath={.status.conditions[?(@.type=="Ready")].status}`)
		}, "2m", "3s").Should(Equal("True"))
		waitAgentReady("reports")
	})
	AfterAll(removeAgent)

	It("answers a reference to the file a run wrote, which only its caller downloads", func() {
		var status, out string
		Eventually(func() string {
			status, out = curlAs("report-write", "", "-D", "-", "-H", "Content-Type: application/json",
				"-H", "Authorization: Bearer "+callerToken(), "-d", `{"report":"all green"}`, reports)
			return status
		}, "1m", "3s").Should(Equal("200"), out)
		id := runID.FindStringSubmatch(out)
		Expect(id).NotTo(BeNil(), out)
		var body struct {
			Report map[string]any `json:"report"`
		}
		Expect(json.Unmarshal([]byte(jsonPart(out)), &body)).To(Succeed(), out)
		ref = body.Report
		Expect(ref["uri"]).To(HavePrefix("s3://agents/crewkube-demo/reports/" + id[1] + "/report.txt"))
		Expect(ref["digest"]).To(HavePrefix("sha256:"))
		Expect(ref["size"]).To(BeEquivalentTo(len("all green")))

		download = "http://reports/v1/runs/" + id[1] + "/artifacts/report.txt"
		status, out = curlAs("report-get", "", "-H", "Authorization: Bearer "+callerToken(), download)
		Expect(status).To(Equal("200"))
		Expect(strings.TrimSpace(out)).To(Equal("all green"))
		strangerToken := token("stranger", "crewkube.com/"+agentNS)
		status, out = curlAs("report-stranger", "", "-H", "Authorization: Bearer "+strangerToken, download)
		Expect(status).To(Equal("404"), out)
	})

	It("lets the caller pass its reference on, refuses a stranger's or a changed one, and bounds the size", func() {
		input := func(doc map[string]any, report string) string {
			b, _ := json.Marshal(map[string]any{"report": report, "doc": doc})
			return string(b)
		}
		status, out := postBody("report-reuse", reports, callerToken(), input(ref, " and checked"))
		Expect(status).To(Equal("200"), out)
		var body struct {
			Report map[string]any `json:"report"`
		}
		Expect(json.Unmarshal([]byte(out), &body)).To(Succeed(), out)
		uri, _ := body.Report["uri"].(string)
		id, name, _ := strings.Cut(strings.TrimPrefix(uri, "s3://agents/crewkube-demo/reports/"), "/")
		Expect(name).To(Equal("report.txt"), uri)
		_, got := curlAs("report-reused", "", "-H", "Authorization: Bearer "+callerToken(),
			"http://reports/v1/runs/"+id+"/artifacts/report.txt")
		Expect(strings.TrimSpace(got)).To(Equal("all green and checked"), "the run read the artifact in its input")

		status, out = postBody("report-foreign", reports, token("stranger", "crewkube.com/"+agentNS), input(ref, "x"))
		Expect(status).To(Equal("400"), out)
		changed := map[string]any{}
		for k, v := range ref {
			changed[k] = v
		}
		changed["size"] = 1
		status, out = postBody("report-changed", reports, callerToken(), input(changed, "x"))
		Expect(status).To(Equal("400"), out)

		status, out = postBody("report-large", reports, callerToken(), `{"report":"`+strings.Repeat("x", 2048)+`"}`)
		Expect(status).To(Equal("502"), out) // the runner's write is refused, so its output is no reference
	})
})
