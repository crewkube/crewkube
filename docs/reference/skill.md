# Skill

Concept: [Skills](../concepts/skills.md)

```yaml
apiVersion: crewkube.com/v1beta1
kind: Skill
```

A skill is inline (`description` and `instructions`) or comes from an OCI artifact (`source`), never both.

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string | What the skill is for and when to use it; all the model sees until it loads the skill. Required for an inline skill. |
| `spec.instructions` | string | The steps the agent follows once it loads the skill. Together with the description it becomes `SKILL.md`. Required for an inline skill. |
| `spec.files` | map of path to text | Other files by clean relative path, such as `references/api.md`. Files under `scripts/` are scripts. Inline only. |
| `spec.source.oci.reference` | string | An Agent Skills OCI artifact pinned by digest, `<registry>/<repository>@sha256:<digest>`. Tags are refused. |
| `spec.source.oci.pullSecretRef.name` | string | A Secret of type `kubernetes.io/dockerconfigjson` for a private registry. It must list `skill/<name>` in its `crewkube.com/usable-by` annotation; the admission webhook refuses a reference by a user who cannot read the Secret. |
| `spec.source.oci.plainHTTP` | bool | The registry speaks HTTP without TLS. |
| `spec.requires.tools[]` | strings | Tools an Agent must declare to use the skill (`SkillToolMissing`). |
| `status.source` | string | `inline` or `oci`. |
| `status.description`, `status.digest`, `status.files`, `status.scripts`, `status.usedBy` | | The description (from `SKILL.md` for OCI), the content or manifest digest, the files, whether it has scripts, and how many Agents use it. |

The skill name has lowercase letters, digits, and single hyphens, at most 64 characters. An inline skill has at most 256 KiB.

**OCI skills.** The artifact uses the Agent Skills OCI format (artifact type `application/vnd.agentskills.skill.v1`): one tar+gzip layer, at most 10 MiB, holding the skill folder or `SKILL.md` at its root. `SKILL.md` needs a `description` in its frontmatter; a `name` there must equal the Skill's. Agent Pods have no internet access, so the registry must run inside the cluster, such as a pull-through mirror at `registry.skills.svc:5000`; the egress gateway serves tool calls only. The operator checks the artifact once per digest; each agent Pod that uses it fetches it again in an init container, checks the digests, and gives the runner the files read-only. Only that init container sees the pull secret.

## All fields

Every field of the API, generated from the CRD and its Go doc comments.

--8<-- "docs/reference/fields/skill.md"
