# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub: open the repository's **Security** tab and choose **Report a vulnerability**. Do not open a public issue.

Include what you found, how to reproduce it, and the affected version or commit. We confirm receipt within three working days and keep you informed until a fix is released. We credit reporters in the release notes unless you ask us not to.

## Supported versions

Security fixes go into the latest minor release only.

| Version | Supported |
|---|---|
| Latest minor release | Yes |
| Older releases | No |

## Scope

In scope: the operator, the flow engine, the CrewKube gate (including the model gateway and the egress gateway), the built-in runner nano (image `runner-nano`), the Helm chart, the kubectl plugin, and the release images and chart published under `ghcr.io/crewkube`.

Release images are signed with Sigstore cosign (keyless) and come with an SBOM; verify them before you run them in production. A release is built only when govulncheck finds no reachable vulnerability and an image scan finds no known high or critical vulnerability that has a fix.

Out of scope: vulnerabilities in model providers, in custom runner images, and in workloads that CrewKube does not ship. The example runner images `runner-pydantic-ai` and `runner-codex` are published, signed, and scanned with each release so you can try them, but they are examples to copy: this policy does not promise fixes for them. The same holds for the test images `fakemodel` and `fakemcp`, which are for tests only.
