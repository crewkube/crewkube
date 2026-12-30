# API versioning

CrewKube has three version numbers, each with its own promise.

| Version | Example | What it promises |
|---|---|---|
| **Release** | `v0.6.0`, chart `0.6.0` | The images, the chart, and the plugin, built and tested together. |
| **API version** | `crewkube.com/v1beta1` | The fields of every CrewKube kind. Independent of the release number: several releases serve the same API version. |
| **Runtime contract** | `1.0` | The HTTP contract between the gate and a runner ([Custom runners](custom-runners.md)). |

## API version

The resources are served as `crewkube.com/v1beta1`. CrewKube follows the [Kubernetes API deprecation policy](https://kubernetes.io/docs/reference/using-api/deprecation-policy/) for it:

- Within `v1beta1`, releases only add fields, kinds, and allowed values. A resource that is valid stays valid, and a field keeps its meaning.
- A field or kind is removed only in a new API version. The release that brings it serves both versions and converts between them, so you can move your resources over before the old version goes away.
- A later `crewkube.com/v1` is the stable API, with the same promise for longer.

`kubectl explain agent.spec` shows the fields the installed CRDs serve. The `kubectl crewkube` plugin of a release speaks that release's API version and refuses a cluster that serves another one, naming both.

## Runtime contract

A gate runs runners of its own contract version and of the minor version before it, so a runner keeps working across one release. Minor versions only add, and each addition is a capability a runner declares; a new major version is a breaking change, announced in the release notes.

## Interface versions

The versions of your agents' interfaces, such as `summarize/v1`, are yours: the operator refuses a change that would break a deployed version's callers (`IncompatibleInterfaceChange`). See [Interfaces](../concepts/interfaces.md).
