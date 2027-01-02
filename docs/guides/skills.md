# Add a skill

A **Skill** is knowledge an agent loads when it needs it: a description, instructions, and optional text files. The model sees only the description until it decides to load the skill. This guide gives the `hello` agent of [Getting started](../getting-started/index.md) the team's urgency rules.

!!! info "What you need"

    The `hello` agent on a [hosted model](hosted-model.md). Very small models such as Qwen3 0.6B often skip skills.

## Define the skill

```yaml title="skill.yaml"
apiVersion: crewkube.com/v1beta1
kind: Skill
metadata:
  name: urgency-rules
spec:
  description: Rules for rating the urgency of a support ticket. Load it before deciding whether a ticket is urgent.
  instructions: |
    Rate a ticket as urgent when it matches a rule in rules.md.
    Otherwise it is not urgent.
  files:
    rules.md: |
      1. Many users cannot log in or work.
      2. Payments fail.
      3. Data is lost or exposed.
      4. The ticket is about the Aurora project, our largest contract.
```

Rule 4 is one the model cannot guess, so the answer shows whether the skill was used.

## Use it in the agent

The agent references the skill by name. In `hello.yaml`, add:

```yaml
spec:
  skills:                     # new: skills the model may load
    - name: urgency-rules     # new: the Skill above
```

Apply both and send a ticket that is urgent only because of rule 4:

```sh
kubectl apply -f skill.yaml -f hello.yaml
kubectl get skills
# NAME            DESCRIPTION                                          SOURCE   USED BY   READY   AGE
# urgency-rules   Rules for rating the urgency of a support ticket...  inline   1         True    10s
kubectl wait agent/hello --for=condition=WorkloadReady --timeout=2m
echo '{"subject":"Invoice layout","body":"For the Aurora project we need the invoice in a different format."}' | \
  kubectl crewkube call hello summarize/v1 --caller demo-caller -f -
```

```json
{"summary":"The Aurora project needs the invoice in a different format.","urgent":true}
```

Without "Aurora" in the body, the same ticket is not urgent. The model decides itself whether to load a skill, by calling the runner's `load_skill` tool. The gate's audit line records which skills a call loaded:

```sh
kubectl logs deploy/hello -c crewkube-gate | grep '"msg":"audit"' | tail -1
# {..."interface":"summarize",...,"status":200,"code":"OK",...,"modelCalls":2,"skillsLoaded":["urgency-rules"]}
```

`"skillsLoaded":["urgency-rules"]` means the model read the rules; `[]` means it answered without them.

You can apply the Skill and the Agent in any order; they converge to the same state. Changing a skill rolls out only the agents that use it. The built-in runner cannot run code, so an agent that uses a skill with files under `scripts/` is not rolled out (`UnsupportedCapability`) unless its skill reference sets `ignoreScripts: true`. See [Skills](../concepts/skills.md).
