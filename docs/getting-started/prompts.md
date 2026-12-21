# Build with prompts

These prompts build the same agent as [Step by step](install.md), in the same order: a small model in the cluster first, then a hosted model for skills. Each prompt says what the assistant does and what to check; the link leads to the matching step by hand, with the complete YAML.

Give the prompts one at a time and check the result before the next. The assistant shows each command that changes your cluster and waits for your OK.

## 1–3. Install

```text
Install CrewKube on my current cluster and the kubectl crewkube plugin on this machine.
Then create the namespace demo and make it my default namespace.
```

The assistant checks your context, runs `helm install`, downloads the plugin for your OS, and creates the namespace. Check: `kubectl -n crewkube-system get pods` shows the operator running. By hand: [steps 1–3](install.md).

## 4. Run a model in the cluster

```text
Run Ollama with the model qwen3:0.6b in a namespace models, and connect it to the namespace demo
as a ModelProvider called local.
```

It writes `ollama.yaml` and `local.yaml`, pulls the model, and waits until the provider is ready. Check: `kubectl get modelproviders`. By hand: [step 4](first-agent.md#4-run-a-model-in-the-cluster).

## 5–6. First agent

```text
Create an agent hello that answers in one sentence with qwen3:0.6b from the provider local.
Only a new ServiceAccount demo-caller may call it. Then call it with the prompt "Say hello".
```

It writes `hello.yaml`, creates the ServiceAccount, waits for `Ready`, and calls `ask/v1` with the plugin. Check: the answer is `{"text": ...}`. By hand: [steps 5–6](first-agent.md#5-deploy-your-first-agent).

## 7. A typed interface

```text
Give hello a typed interface summarize/v1 for support tickets: input subject and body,
output a one-sentence summary and urgent as a boolean. Call it with a ticket where nobody can log in.
```

It replaces `callers` with the interface, writes the schemas, and calls it. Check: the answer has exactly `summary` and `urgent`. By hand: [step 7](interfaces.md#7-give-it-a-typed-interface).

## 8. A decision

```text
Add a decision interface route/v1 to hello that picks the team for a ticket:
billing, technical, or account, with a short reason.
```

It adds the interface next to `summarize` and leaves `summarize/v1` unchanged, because a deployed version is a contract. Check: the answer's `decision` is one of the three. By hand: [step 8](interfaces.md#8-let-it-decide).

## 9. A hosted model

```text
Connect OpenAI as a ModelProvider called hosted and switch hello to gpt-4.1-mini.
I create the key Secret myself.
```

It gives you the command that reads the key without showing it, then writes `hosted.yaml` and changes only `model` in `hello.yaml`. For DeepSeek, say "DeepSeek" and `deepseek-chat`. Check: `summarize/v1` answers as before. By hand: [step 9](hosted-model.md).

## 10. A skill

```text
Add a skill urgency-rules to hello: a ticket is urgent when many users cannot log in or work,
payments fail, data is lost or exposed, or the customer is on the Gold plan.
Then show me in the audit line whether the model loaded it.
```

It writes `skill.yaml` with a description that tells the model when to load it, references it in `hello.yaml`, sends a Gold ticket, and reads the gate's audit line. Check: `"skillsLoaded":["urgency-rules"]`. By hand: [step 10](skills.md).

## 11. Call from the cluster

```text
Call summarize/v1 of hello from a Pod in the cluster with curl, as demo-caller.
Also show me the agent's OpenAPI contract.
```

It writes `client.yaml` with a projected token for the audience `crewkube.com/demo` and runs `curl` in the Pod. By hand: [step 11](cluster-calls.md).

## 12. Limits, and when something goes wrong

```text
Limit hello to 30 seconds and 5 model calls per call, 8 calls at once, and run two replicas.
```

```text
hello is not ready. Find out why.
```

For the second, it reads the Agent's conditions, the ModelProvider and Skills it uses, and the gate's audit lines, and explains the reason. By hand: [step 12](operate.md).

## Your own agent

The skill is not tied to this guide. Describe the agent you need, for example:

```text
Create an agent in the namespace shop that reads a customer email and returns
the order number, the customer's intent (refund, delivery, change, other), and a reply draft.
Our service order-api calls it with its ServiceAccount.
```

The [Blueprints](../blueprints/index.md) are good starting points to name in a prompt, such as "like the pr-review blueprint, but for Terraform plans".
