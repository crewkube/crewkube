# Use a hosted model

A small model in the cluster is enough to try CrewKube. For real work, a larger hosted model gives better answers: it follows longer instructions, calls tools reliably, and decides well when to load a skill. This guide connects the `hello` agent of [Getting started](../getting-started/index.md) to OpenAI or DeepSeek.

!!! info "What you need"

    The `demo` namespace and the `hello` agent from [Getting started](../getting-started/index.md), and an API key for OpenAI or DeepSeek.

## Store the key

CrewKube keeps the key away from your agents. For a provider with a key, it runs a small **model gateway** in the namespace: only the gateway reads the key and reaches the internet. Agent Pods never see the key and never leave the cluster. See [Models](../concepts/models.md).

Store the key in a Secret. `read -rs` keeps it out of your shell history and screen:

=== "OpenAI"

    ```sh
    read -rs API_KEY && kubectl create secret generic hosted-key --from-literal=api-key="$API_KEY" && unset API_KEY
    kubectl annotate secret hosted-key crewkube.com/usable-by=modelprovider/hosted
    ```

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

    The model to use: `gpt-4.1-mini`, or any chat model your key can use.

=== "DeepSeek"

    ```sh
    read -rs API_KEY && kubectl create secret generic hosted-key --from-literal=api-key="$API_KEY" && unset API_KEY
    kubectl annotate secret hosted-key crewkube.com/usable-by=modelprovider/hosted
    ```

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

    The model to use: `deepseek-chat`.

## Connect the provider

The annotation `crewkube.com/usable-by` lets the provider `hosted` use the Secret; without it, the provider is not ready (`SecretNotUsable`).

```sh
kubectl apply -f hosted.yaml
kubectl wait modelprovider/hosted --for=condition=Ready --timeout=2m
kubectl get modelproviders
# NAME     TYPE                URL                             GATEWAY   USED BY   READY   AGE
# hosted   openai                                              true      0         True    15s
# local    openai-compatible   http://ollama.models:11434/v1             1         True    9m
```

## Switch the agent

Only `model` changes; callers, interfaces, tools, and the contract stay the same. In `hello.yaml`:

```yaml
  model:
    provider: hosted        # changed: was local
    name: gpt-4.1-mini      # changed: was qwen3:0.6b; with DeepSeek: deepseek-chat
```

```sh
kubectl apply -f hello.yaml
kubectl wait agent/hello --for=condition=WorkloadReady --timeout=2m
echo '{"subject":"Login fails","body":"Since this morning no one in our team can log in."}' | \
  kubectl crewkube call hello summarize/v1 --caller demo-caller -f -
```

The same call as before, now answered by the hosted model. If the provider refuses, the error says why, for example a model name the key cannot use:

```text
error: the agent answered 503 Service Unavailable: {"title":"ModelUnavailable",...,
  "detail":"the model answered 404 Not Found: The model `gpt-x` does not exist or you do not have access to it."}
```

Anthropic, Gemini, and Azure OpenAI work the same way with `type: anthropic`, `gemini`, or `azure-openai`; see the [reference](../reference/modelprovider.md).
