# Reference

!!! info "Coming with v0.1"
    The API reference will be generated from the CRD definitions once they are implemented.

| Reference | Status |
|---|---|
| `Agent` API (`crewkube.com/v1alpha1`) | Draft in [Proposal 0001](../proposals/0001-architecture.md#2-api-surface-and-ownership) |
| `Application` API (`crewkube.com/v1alpha1`) | Draft in [Proposal 0001](../proposals/0001-architecture.md#2-api-surface-and-ownership) |
| Runtime contract | Scope in [Proposal 0001 §4](../proposals/0001-architecture.md#4-runtime-contract); full specification planned as proposal 0002 |

## API versioning

- **v1alpha1**: no compatibility guarantee; fields may change between releases.
- **v1beta1**: follows the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/), with conversion between versions.
