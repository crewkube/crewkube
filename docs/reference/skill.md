# Skill

```yaml
apiVersion: crewkube.com/v1alpha1
kind: Skill
```

| Field | Type | Meaning |
|---|---|---|
| `spec.description` | string, required | What the skill is for and when to use it; all the model sees until it loads the skill. |
| `spec.instructions` | string, required | The steps the agent follows once it loads the skill. Together with the description it becomes `SKILL.md`. |
| `spec.files` | map of path to text | Other files by clean relative path, such as `references/api.md`. Files under `scripts/` are scripts. |
| `spec.requires.tools[]` | strings | Tools an Agent must declare to use the skill. Agents declare no tools in v0.1, so a skill with this field cannot be used yet. |
| `status.source`, `status.digest`, `status.files`, `status.scripts`, `status.usedBy` | | Where the skill comes from (`inline`), its content digest, its files, whether it has scripts, and how many Agents use it. |

The skill name has lowercase letters, digits, and single hyphens, at most 64 characters. An inline skill has at most 256 KiB.
