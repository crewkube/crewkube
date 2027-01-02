# 6. Add a tool

A **tool** is an operation the agent may call while it works: an HTTP operation of one of your Services, a tool of an MCP server, or another agent. The model decides when to call it; the gate checks every call against the tool's schema and the agent's budget, and the agent can reach nothing else.

## Connect a hosted model

Calling tools needs a model that reliably decides when to use one. Qwen3 0.6B rarely does, so this step moves the agent to a hosted model. CrewKube keeps the key out of your agents: only a generated **model gateway** in the namespace reads it and reaches the internet ([Models](../concepts/models.md)).

Store the key in a Secret; `read -rs` keeps it off the screen and out of your shell history. The annotation lets the provider `hosted` use the Secret.

```sh
read -rs API_KEY && kubectl create secret generic hosted-key --from-literal=api-key="$API_KEY" && unset API_KEY
kubectl annotate secret hosted-key crewkube.com/usable-by=modelprovider/hosted
```

=== "OpenAI"

    ```yaml title="hosted.yaml"
    apiVersion: crewkube.com/v1beta1
    kind: ModelProvider
    metadata:
      name: hosted
    spec:
      type: openai              # the URL defaults to https://api.openai.com/v1
      credentialRef:            # the Secret key the model gateway reads
        name: hosted-key
        key: api-key
    ```

=== "DeepSeek"

    ```yaml title="hosted.yaml"
    apiVersion: crewkube.com/v1beta1
    kind: ModelProvider
    metadata:
      name: hosted
    spec:
      type: openai-compatible   # DeepSeek speaks the OpenAI-compatible API
      url: https://api.deepseek.com/v1
      credentialRef:            # the Secret key the model gateway reads
        name: hosted-key
        key: api-key
    ```

```sh
kubectl apply -f hosted.yaml
kubectl wait modelprovider/hosted --for=condition=Ready --timeout=2m
```

Anthropic, Gemini, and Azure OpenAI work the same way; see [Use a hosted model](../guides/hosted-model.md).

## A service to call

Your applications already have services. This step uses a stand-in: a small web server that answers which plan a customer is on. Acme is on the Gold plan; everyone else on Basic.

```yaml title="plans.yaml"
apiVersion: v1
kind: ConfigMap
metadata:
  name: plans
data:
  plan: |
    #!/bin/sh
    body=$(head -c "${CONTENT_LENGTH:-0}")
    plan=basic
    echo "$body" | grep -qi acme && plan=gold
    printf 'Content-Type: application/json\r\n\r\n{"plan":"%s"}\n' "$plan"
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: plans
spec:
  selector:
    matchLabels:
      app: plans
  template:
    metadata:
      labels:
        app: plans
    spec:
      containers:
        - name: plans
          image: busybox:1.37
          command: [httpd, -f, -p, "8080", -h, /www]
          ports:
            - containerPort: 8080
          volumeMounts:
            - name: cgi
              mountPath: /www/cgi-bin
      volumes:
        - name: cgi
          configMap:
            name: plans
            defaultMode: 0555
---
apiVersion: v1
kind: Service
metadata:
  name: plans
spec:
  selector:
    app: plans
  ports:
    - port: 80
      targetPort: 8080
```

```sh
kubectl apply -f plans.yaml
kubectl rollout status deployment/plans
```

## Give the agent the tool

The agent moves to the hosted model and gets the tool `customerPlan` and a new, optional input field `customer`. An optional field is a compatible change, so the interface keeps its version `v1`.

```yaml title="hello.yaml"
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: hello
spec:
  instructions: |                                 # changed: when to use the tool
    You summarize support tickets.
    When the ticket names a customer, look up their plan with customerPlan.
    Tickets from Gold customers are always urgent.
  model:
    provider: hosted                              # changed: was local
    name: gpt-4.1-mini                            # changed; with DeepSeek: deepseek-chat
  tools:                                          # new
    - name: customerPlan                          # new: the name the model sees
      description: Look up the plan a customer is on.
      target:
        service:                                  # new: one HTTP operation of a Service
          serviceRef:
            name: plans
            port: 80
          path: /cgi-bin/plan                     # POST with the arguments as JSON body
          inputSchema:
            type: object
            required: [customer]
            properties:
              customer:
                type: string
          outputSchema:
            type: object
            required: [plan]
            properties:
              plan:
                enum: [basic, gold]
  interfaces:
    - name: summarize
      version: v1
      description: Summarize a ticket in one sentence and rate its urgency.
      inputSchema:
        type: object
        required: [subject, body]
        properties:
          subject:
            type: string
          body:
            type: string
          customer:                               # new: optional, so v1 stays compatible
            type: string
      outputSchema:
        type: object
        required: [summary, urgent]
        properties:
          summary:
            type: string
          urgent:
            type: boolean
      allowedCallers:
        - serviceAccount: demo-caller
    - name: route
      version: v1
      description: Choose the team for a ticket.
      inputSchema:
        type: object
        required: [subject, body]
        properties:
          subject:
            type: string
          body:
            type: string
      decision:
        options:
          billing: Invoices, payments, refunds, prices
          technical: Errors, outages, bugs, how the product works
          account: Login, users, permissions
        reason: true
      allowedCallers:
        - serviceAccount: demo-caller
```

```sh
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=WorkloadReady --timeout=2m
echo '{"subject":"Invoice layout","body":"Can we get the invoice in another format?","customer":"Acme"}' | \
  kubectl crewkube call hello summarize/v1 --caller demo-caller -f -
```

```json
{"summary":"Acme asks for the invoice in another format.","urgent":true}
```

Nothing in the ticket is urgent; the Gold plan the tool returned makes it so. With `"customer":"Globex"` the same ticket is not urgent. The gate's audit line shows the tool call:

```sh
kubectl logs deploy/hello -c crewkube-gate | grep '"msg":"audit"' | tail -1
# {..."interface":"summarize",...,"status":200,"code":"OK",...,"modelCalls":2,"toolCalls":1,...}
```

The operator opened the network path from the agent to `plans` and to nothing else: a service the agent has no tool for is unreachable from its Pods.

[Next: next steps](next-steps.md){ .md-button .md-button--primary }
