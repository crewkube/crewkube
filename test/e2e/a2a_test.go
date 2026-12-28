//go:build e2e
// +build e2e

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
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// Acceptance row A2A tool (0001 §13): an A2A agent CrewKube does not run, as a tool.
var _ = Describe("A2A tool", Ordered, Label("tools"), func() {
	BeforeAll(func() {
		deployAgent()
		applyStdin(a2aYAML)
		for _, d := range []string{"a2a-orders", "a2a-slow", "fakemodel-a2a"} {
			kubectl("rollout", "status", "deployment/"+d, "--timeout=3m")
		}
		Eventually(func() string {
			return kubectl("get", "toolprovider", "orders-a2a", "slow-a2a", "-o", `jsonpath={.items[*].status.conditions[?(@.type=="Ready")].status}`)
		}, "2m", "2s").Should(Equal("True True"))
		waitAgentReady("a2a-user")
		waitAgentReady("a2a-waiter")
	})
	AfterAll(func() {
		kubectl("delete", "--ignore-not-found", "agent", "a2a-user", "a2a-waiter")
		kubectl("delete", "--ignore-not-found", "toolprovider", "orders-a2a", "slow-a2a")
		kubectl("delete", "--ignore-not-found", "deployment,service", "a2a-orders", "a2a-slow", "fakemodel-a2a")
		kubectl("delete", "--ignore-not-found", "modelprovider", "a2a-model")
		removeAgent()
	})

	It("sends the arguments as a data part, follows the task to its end, and returns its data", func() {
		status, body := postBody("a2a-call", "http://a2a-user/v1/interfaces/ask/v1", callerToken(), `{"prompt":"look it up"}`)
		Expect(status).To(Equal("200"), body)
		Expect(body).To(ContainSubstring("echo"), "the task's data part reached the model")
		Expect(body).NotTo(ContainSubstring("ToolFailed"))
		status, calls := curlAs("a2a-calls", "", "http://a2a-orders/calls")
		Expect(status).To(Equal("200"), calls)
		Expect(calls).To(ContainSubstring(`"authorization":"Bearer ey`), "the gate sends a token for the ToolProvider")
		Expect(calls).To(ContainSubstring(`"version":"1.0"`))
		Expect(calls).To(ContainSubstring(fmt.Sprintf(`"callChain":"%s/a2a-user"`, agentNS)))
	})

	It("cancels the task when the run's deadline passes", func() {
		status, body := postBody("a2a-deadline", "http://a2a-waiter/v1/interfaces/ask/v1", callerToken(), `{"prompt":"wait"}`)
		Expect(status).To(Equal("504"), body)
		Expect(body).To(ContainSubstring("DeadlineExceeded"))
		Eventually(func() string { _, calls := curlAs("a2a-cancels", "", "http://a2a-slow/calls"); return calls },
			"1m", "5s").Should(ContainSubstring(`"canceled":true`))
	})
})

// a2aYAML: two fake A2A agents (one never ends its tasks), their ToolProviders, a fake model that
// calls every tool, and an Agent on each.
const a2aYAML = `
apiVersion: apps/v1
kind: Deployment
metadata: {name: a2a-orders, namespace: crewkube-demo}
spec:
  selector: {matchLabels: {app: a2a-orders}}
  template:
    metadata: {labels: {app: a2a-orders}}
    spec:
      automountServiceAccountToken: false
      securityContext: {runAsNonRoot: true}
      containers:
        - name: fakea2a
          image: ghcr.io/crewkube/fakemcp:dev
          args: ["-a2a-skills", "lookup"]
          ports: [{containerPort: 8080}]
          securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: a2a-slow, namespace: crewkube-demo}
spec:
  selector: {matchLabels: {app: a2a-slow}}
  template:
    metadata: {labels: {app: a2a-slow}}
    spec:
      automountServiceAccountToken: false
      securityContext: {runAsNonRoot: true}
      containers:
        - name: fakea2a
          image: ghcr.io/crewkube/fakemcp:dev
          args: ["-a2a-skills", "lookup", "-a2a-hang"]
          ports: [{containerPort: 8080}]
          securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}
---
apiVersion: v1
kind: Service
metadata: {name: a2a-orders, namespace: crewkube-demo}
spec:
  selector: {app: a2a-orders}
  ports: [{name: http, port: 80, targetPort: 8080}]
---
apiVersion: v1
kind: Service
metadata: {name: a2a-slow, namespace: crewkube-demo}
spec:
  selector: {app: a2a-slow}
  ports: [{name: http, port: 80, targetPort: 8080}]
---
apiVersion: crewkube.com/v1alpha1
kind: ToolProvider
metadata: {name: orders-a2a, namespace: crewkube-demo}
spec:
  protocol: a2a
  serviceRef: {name: a2a-orders, port: http}
  path: /a2a
---
apiVersion: crewkube.com/v1alpha1
kind: ToolProvider
metadata: {name: slow-a2a, namespace: crewkube-demo}
spec:
  protocol: a2a
  serviceRef: {name: a2a-slow, port: http}
  path: /a2a
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: fakemodel-a2a, namespace: crewkube-demo}
spec:
  selector: {matchLabels: {app: fakemodel-a2a}}
  template:
    metadata: {labels: {app: fakemodel-a2a}}
    spec:
      automountServiceAccountToken: false
      securityContext: {runAsNonRoot: true}
      containers:
        - name: fakemodel
          image: ghcr.io/crewkube/fakemodel:dev
          args: ["-call-all-tools"]
          ports: [{containerPort: 8080}]
          securityContext: {allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}
---
apiVersion: v1
kind: Service
metadata: {name: fakemodel-a2a, namespace: crewkube-demo}
spec:
  selector: {app: fakemodel-a2a}
  ports: [{port: 80, targetPort: 8080}]
---
apiVersion: crewkube.com/v1alpha1
kind: ModelProvider
metadata: {name: a2a-model, namespace: crewkube-demo}
spec:
  type: openai-compatible
  url: http://fakemodel-a2a/v1
---
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata: {name: a2a-user, namespace: crewkube-demo}
spec:
  instructions: Look up the order.
  model: {provider: a2a-model, name: fake}
  callers: [{serviceAccount: caller}]
  tools:
    - name: lookupOrder
      description: Look up an order.
      target:
        toolProvider:
          name: orders-a2a
          tool: lookup
          inputSchema: {type: object, properties: {orderId: {type: string}}}
---
apiVersion: crewkube.com/v1alpha1
kind: Agent
metadata: {name: a2a-waiter, namespace: crewkube-demo}
spec:
  instructions: Look up the order.
  model: {provider: a2a-model, name: fake}
  callers: [{serviceAccount: caller}]
  limits:
    budget: {maxDuration: 10s}
  tools:
    - name: lookupOrder
      description: Look up an order.
      target:
        toolProvider:
          name: slow-a2a
          tool: lookup
          inputSchema: {type: object, properties: {orderId: {type: string}}}
`
