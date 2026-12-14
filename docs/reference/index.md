# Reference

!!! info "Coming with v0.1"
    The API reference will be generated from the CRD definitions once they are implemented.

| Reference | Status |
|---|---|
| `Agent` API (`crewkube.com/v1alpha1`) | In design |
| `Skill` API | In design |
| `ModelProvider` API | In design |
| `Flow` and `FlowRun` APIs | In design (v0.3) |
| `AgentPolicy` API | In design (v0.3) |
| `AgentMemory` API | In design (v0.4) |
| `AgentKnowledge` API | In design (v0.4) |
| `Application` API (`crewkube.com/v1alpha1`) | In design |
| Runtime contract | In design |

## API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases.
- **v1beta1**: follows the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/), with conversion between versions.
