# Test your agents

Test the agents, Flows, and tools you build on CrewKube without a real model: every release publishes the two fake servers CrewKube's own tests use. Run them in a kind cluster with the released chart, point a ModelProvider and a ToolProvider at them, and your tests check what CrewKube does (callers, schemas, tool calls, runs) on every run, the same way each time.

| Image | What it does |
|---|---|
| `ghcr.io/crewkube/fakemodel:<version>` | A scripted model server: the OpenAI-compatible Chat Completions, Responses, and Embeddings APIs and the Anthropic Messages API. It answers every call with one text, calls the first tool it is offered once (then answers the text and the tool's result), and answers a structured output with a minimal instance of the interface's schema. |
| `ghcr.io/crewkube/fakemcp:<version>` | An MCP server (Streamable HTTP) that lists the tools you give it and answers every call with the tool's name and arguments. |

Both are signed and scanned like the other release images. They are for tests only: never run them where real callers reach them, and the [security policy](../community/security.md) does not promise fixes for them.

## A fake model

Deploy the fake model in the agent's namespace and name it in a ModelProvider of type `openai-compatible`:

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: fakemodel
spec:
  selector:
    matchLabels: {app: fakemodel}
  template:
    metadata:
      labels: {app: fakemodel}
    spec:
      automountServiceAccountToken: false
      securityContext: {runAsNonRoot: true}
      containers:
        - name: fakemodel
          image: ghcr.io/crewkube/fakemodel:0.7.0
          args: ["-text", "Restart the checkout Pod."]
          ports: [{containerPort: 8080}]
          securityContext:
            allowPrivilegeEscalation: false
            readOnlyRootFilesystem: true
            capabilities: {drop: [ALL]}
---
apiVersion: v1
kind: Service
metadata:
  name: fakemodel
spec:
  selector: {app: fakemodel}
  ports: [{port: 80, targetPort: 8080}]
---
apiVersion: crewkube.com/v1beta1
kind: ModelProvider
metadata:
  name: model
spec:
  type: openai-compatible
  url: http://fakemodel/v1
```

An in-cluster provider without a key is called directly, so no model gateway starts. Flags change the answers:

| Flag | Effect |
|---|---|
| `-text` | The answer to every call (default `Hello from the fake model`). |
| `-call-all-tools` | Call every offered tool in turn, not only the first. |
| `-only-tools` | Call only the offered tools whose name contains this. |
| `-args-from-user` | Fill every string argument of a tool call with the last user message. |
| `-choose` | The value to answer for a schema enum that has it, such as a [decision](../concepts/interfaces.md#decisions) option. |
| `-echo-user-messages` | Append the request's user messages to every answer, to check what a session sends. |
| `-delay` | How long every answer takes, to test timeouts and long calls. |

## A fake MCP server

Deploy `fakemcp` the same way, with the tools it lists in `-tools` as a JSON array of `{name, description, inputSchema}`, and name its Service in a [ToolProvider](../reference/toolprovider.md):

```yaml
containers:
  - name: fakemcp
    image: ghcr.io/crewkube/fakemcp:0.7.0
    args:
      - -tools
      - '[{"name":"get_pods","description":"List Pods.","inputSchema":{"type":"object","properties":{"namespace":{"type":"string"}}}}]'
```

The fake model calls the tool, the fake server answers with the tool's name and arguments, and the agent's answer and its [run timeline](../concepts/runs.md) show that the call went through the gate.

## In CI

Create a kind cluster, load or pull the images, install the released chart as in [Install](../getting-started/install.md), apply your resources with the fakes, and call your agents as their callers do. Check the parts CrewKube decides: the status codes, the output against its schema, which tools were called. Leave judging the content to an [evaluation](../concepts/evaluation.md) on a real model.
