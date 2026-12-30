<!-- Generated from the Skill CRD (v1beta1) by hack/crdref; do not edit. -->

| Field | Type | Description |
|---|---|---|
| `spec` | object | SkillSpec is the skill itself, in the Agent Skills format: description and instructions are the frontmatter description and the body of SKILL.md, files its other files. Or the skill is an OCI artifact, and all of that comes from the artifact. |
| `spec.description` | string | Description says what the skill is for and when to use it; it is all the model sees until it loads the skill. Required for inline skills. At most 1024. |
| `spec.files` | map of string | Files are the skill's other files by relative path, such as severity-scale.md or references/api.md. Text only. Files under scripts/ are scripts. |
| `spec.instructions` | string | Instructions are the steps the agent follows once it loads the skill. Required for inline skills. At most 131072. |
| `spec.requires` | object | Requires lists what an Agent must declare to use the skill. |
| `spec.requires.tools` | list of string | Tools the skill relies on. At most 64. |
| `spec.source` | object | Source is where an OCI skill comes from, instead of the inline fields. |
| `spec.source.oci` | object | OCI is an Agent Skills folder packaged as an OCI artifact. Required. |
| `spec.source.oci.plainHTTP` | boolean | PlainHTTP talks to the registry without TLS, as many in-cluster registries serve. |
| `spec.source.oci.pullSecretRef` | object | PullSecretRef names a Secret of type kubernetes.io/dockerconfigjson in the namespace whose crewkube.com/usable-by annotation lists the referring object, such as skill/&lt;name&gt;. |
| `spec.source.oci.pullSecretRef.name` | string | Name of the referent. This field is effectively required, but due to backwards compatibility is allowed to be empty. Instances of this type with an empty value here are almost certainly wrong. More info: https://kubernetes.io/docs/concepts/overview/working-with-objects/names/#names Default ``. |
| `spec.source.oci.reference` | string | Reference is &lt;registry&gt;/&lt;repository&gt;@sha256:&lt;digest&gt;, such as registry.skills.svc:5000/team/incident-triage@sha256:0f3a... Required. At most 512. |
| `status` | object | SkillStatus is what the reconciler found. |
| `status.conditions` | list of object | Conditions: Ready. |
| `status.conditions[].lastTransitionTime` | string | lastTransitionTime is the last time the condition transitioned from one status to another. This should be when the underlying condition changed. If that is not known, then using the time when the API field changed is acceptable. Required. |
| `status.conditions[].message` | string | message is a human readable message indicating details about the transition. This may be an empty string. Required. At most 32768. |
| `status.conditions[].observedGeneration` | integer | observedGeneration represents the .metadata.generation that the condition was set based upon. For instance, if .metadata.generation is currently 12, but the .status.conditions[x].observedGeneration is 9, the condition is out of date with respect to the current state of the instance. Minimum 0. |
| `status.conditions[].reason` | string | reason contains a programmatic identifier indicating the reason for the condition's last transition. Producers of specific condition types may define expected values and meanings for this field, and whether the values are considered a guaranteed API. The value should be a CamelCase string. This field may not be empty. Required. At most 1024. |
| `status.conditions[].status` | string | status of the condition, one of True, False, Unknown. Required. One of `True`, `False`, `Unknown`. |
| `status.conditions[].type` | string | type of condition in CamelCase or in foo.example.com/CamelCase. Required. At most 316. |
| `status.description` | string | Description of the skill: the spec's, or the one in an OCI skill's SKILL.md. |
| `status.digest` | string | Digest identifies the skill's content; for an OCI skill, the artifact's manifest digest. |
| `status.files` | list of string | Files lists the skill's files, SKILL.md included. |
| `status.observedGeneration` | integer |  |
| `status.scripts` | boolean | Scripts is true when the skill has files under scripts/. |
| `status.source` | string | Source is inline or oci. |
| `status.usedBy` | integer | UsedBy is the number of Agents in the namespace that use the skill. |
