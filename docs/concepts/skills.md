# Skills

Built in · needs nothing more than the chart. OCI skills need a registry inside the cluster.
{ .ck-tier }

A **skill** is know-how an agent loads when a task needs it: a description, instructions, and optional reference files. An agent sees only each skill's name and description, and loads the full instructions on demand. That keeps the context small. Skills describe the task, not the harness, and runners declare which skill formats and capabilities they support.

<figure markdown="span" id="figure-6-1">
  ![A Skill holds its content inline or pins an OCI artifact; CrewKube validates it and checks it against every Agent that uses it; the runner gets it read-only and loads it on demand](../assets/diagrams/skill-overview.svg)
  <figcaption>Figure 6.1 · A Skill is validated once and checked against every Agent that uses it</figcaption>
</figure>

## Define a skill

A `Skill` holds the skill itself. One file, `kubectl apply`, done:

```yaml title="incident-triage.yaml"
apiVersion: crewkube.com/v1beta1
kind: Skill
metadata:
  name: incident-triage
spec:
  description: Triage an incident. Use when an alert or incident ID is given.
  instructions: |
    1. Get a log summary with summarizeLogs.
    2. Rate the severity with the scale in severity-scale.md.
    3. Recommend the next step.
  files:
    severity-scale.md: |
      critical: customer-facing outage or data loss
      high: degraded service, no workaround
      low: everything else
  requires:
    tools: [summarizeLogs]   # every Agent that uses this skill must declare it
```

| Field | Meaning |
|---|---|
| `description` | What the skill is for and when to use it. This is all the model sees until it loads the skill, so make it specific. |
| `instructions` | The steps the agent follows once it loads the skill. |
| `files` | Optional reference files, by name. Text only. |
| `requires.tools` | Tools the skill relies on. An agent that uses the skill must declare them. |

The fields follow the open [Agent Skills format](https://agentskills.io/specification): `description` and `instructions` are the frontmatter and body of a `SKILL.md`, and `files` are its reference files. A supported inline text skill can round-trip between a Skill resource and a folder.

See what is available:

```console
$ kubectl get skills
NAME              DESCRIPTION                                  SOURCE   USED BY   READY
incident-triage   Triage an incident. Use when an alert or …   inline   2         True
```

### Larger or shared skills

!!! note "Registries"
    OCI skills come from registries inside the cluster, such as a pull-through mirror. Agent Pods have no internet access, and the egress gateway serves tool calls only.

An inline skill is limited to 256 KiB, because Kubernetes objects must stay small. Package a larger skill, or one with binary files or scripts, as an OCI artifact and pin it by digest:

```yaml
spec:
  source:
    oci:
      reference: registry.skills.svc:5000/acme/incident-triage@sha256:4f2a…
```

CrewKube reads the `SKILL.md` from the artifact and shows its description like any other skill. A digest, not a tag, is required, so a skill changes only when you change the Skill. The artifact follows the [Agent Skills OCI format](https://github.com/agentskills/agentskills/discussions/292) (draft): one tar+gzip layer holding the skill folder, at most 10 MiB. For a private registry, name a pull Secret in `source.oci.pullSecretRef`; its annotation `crewkube.com/usable-by` must name the Skill (`skill/<name>`). Each agent Pod fetches the artifact in an init container that checks the digest; only that container sees the pull Secret, and the runner gets the files read-only.

## Use it in an agent

```yaml
spec:
  skills:
    - name: incident-triage
  tools:
    - name: summarizeLogs
      # …
```

Several agents can use the same skill. Changing it rolls out exactly the agents that use it, and every run records which version of the skill served it.

## Checked before it runs

- **Required tools.** If an agent uses a skill without declaring a tool the skill requires, the agent is not rolled out, and its status names the skill and the missing tool.
- **Scripts.** The built-in runner has no code execution, so it cannot run skill scripts. An agent on the built-in runner that uses a skill with scripts is not rolled out unless you accept loading only the instructions and files:

    ```yaml
    skills:
      - name: release-checklist
        ignoreScripts: true
    ```

    Runners with code execution can run skill scripts.

- **Format and size.** An invalid skill is not ready, and the agents that use it say why.

A skill never grants access by itself: an agent can only use the tools it declares. Skills are mounted read-only into the agent's Pod.

Reference: [Skill](../reference/skill.md).

[Next: Gate](gate.md){ .md-button .md-button--primary }
