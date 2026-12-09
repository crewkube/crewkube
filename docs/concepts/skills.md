# Skills

A **skill** is a folder with a `SKILL.md` (name, description, instructions) and optional reference files, in the open [Agent Skills format](https://agentskills.io/specification). An agent sees only each skill's name and description, and loads the full instructions when a task needs them. That keeps the context small.

<figure markdown="span" id="figure-5-1">
  ![The skill folder goes into a ConfigMap and is published as a Skill; an Agent names the skill, and its runner gets the files read-only and loads a skill when a task needs it](../assets/diagrams/skill-overview.svg)
  <figcaption>Figure 5.1 · From a skill folder to a runner that loads it on demand</figcaption>
</figure>

Skills describe the task, not the harness, so the same skill works with every runner.

## Define a skill

Put the skill's files in a ConfigMap, then publish it as a `Skill`:

```sh
kubectl create configmap incident-triage-skill --from-file=skills/incident-triage/
```

```yaml title="incident-triage-skill.yaml"
apiVersion: crewkube.com/v1alpha1
kind: Skill
metadata:
  name: incident-triage
spec:
  source:
    configMap:
      name: incident-triage-skill
```

Crewkube checks the `SKILL.md` and shows the result:

```sh
kubectl get skills
```

## Use it in an agent

```yaml
spec:
  skills:
    - name: incident-triage
```

The skill is mounted read-only into the agent's Pod. Several agents can use the same skill, and changing it rolls out only the agents that use it.

## What the built-in runner loads

The built-in runner loads a skill's instructions and reference files. It does not run scripts, because it has no code execution; the agent's status says so when a skill contains them. Runners with code execution can run skill scripts.

A skill never grants access by itself: an agent can only use the tools it declares.

## Coming later

- Skills as OCI artifacts, pinned by digest, for explicit and immutable updates.
- A shared skill catalog that agents in other namespaces can use.
