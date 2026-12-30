# 3. First agent

## Run a model in the cluster

An Agent never holds a model endpoint or key. It names a **ModelProvider** in its namespace. Start with a small model in your cluster: Qwen3 0.6B on Ollama. Nothing leaves the cluster, and no key is needed.

```yaml title="ollama.yaml"
apiVersion: v1
kind: Namespace
metadata:
  name: models
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ollama
  namespace: models
spec:
  selector:
    matchLabels:
      app: ollama
  template:
    metadata:
      labels:
        app: ollama
    spec:
      containers:
        - name: ollama
          image: ollama/ollama:0.40.22
          ports:
            - containerPort: 11434
          resources:
            requests:
              cpu: 500m
              memory: 1Gi
            limits:
              memory: 3Gi
          volumeMounts:
            - name: models
              mountPath: /root/.ollama    # pulled models survive a container restart
      volumes:
        - name: models
          emptyDir: {}
---
apiVersion: v1
kind: Service
metadata:
  name: ollama
  namespace: models
spec:
  selector:
    app: ollama
  ports:
    - port: 11434
```

```sh
kubectl apply -f ollama.yaml
kubectl -n models rollout status deployment/ollama --timeout=10m
kubectl -n models exec deployment/ollama -- ollama pull qwen3:0.6b
```

Now connect it to the `demo` namespace with a ModelProvider. Ollama speaks the OpenAI-compatible API; the agent's gate calls an in-cluster model without a key directly.

```yaml title="local.yaml"
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: local
spec:
  type: openai-compatible
  url: http://ollama.models:11434/v1
```

```sh
kubectl apply -f local.yaml
kubectl wait modelprovider/local --for=condition=Ready --timeout=2m
```

Any server with an OpenAI-compatible API works the same way, such as vLLM.

## Deploy the agent

Create the ServiceAccount that may call the agent:

```sh
kubectl create serviceaccount demo-caller
```

The smallest agent needs instructions, a model, and its allowed callers:

```yaml title="hello.yaml"
apiVersion: crewkube.com/v1beta1
kind: Agent
metadata:
  name: hello
spec:
  instructions: Answer in one sentence.   # the system prompt
  model:
    provider: local                       # the ModelProvider above
    name: qwen3:0.6b                      # the model's name at the provider
  callers:                                # who may call the agent; nobody else can
    - serviceAccount: demo-caller
```

```sh
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=Ready --timeout=2m
```

The operator creates a ServiceAccount, a ConfigMap with the effective configuration, a Deployment, a Service, and NetworkPolicies for the agent. Each Pod runs two containers: the [CrewKube gate](../concepts/gate.md), the only way in and out, and the built-in [runner](../concepts/runner.md) nano, which listens on loopback only.

```sh
kubectl get agents
# NAME    READY   REASON   REVISION   ENDPOINT                AGE
# hello   True    Ready    1          http://hello.demo.svc   20s
```

`2/2` means both containers are running:

```sh
kubectl get pods -l crewkube.com/agent=hello
# NAME                     READY   STATUS    AGE
# hello-7d9f8b6c4d-q2x7m   2/2     Running   20s
```

[Next: call it](call.md){ .md-button .md-button--primary }
