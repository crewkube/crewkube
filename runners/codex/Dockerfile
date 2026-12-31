# The Codex runner example: the wrapper (Go, this module) and OpenAI's Codex CLI release binary.
# Build from the repository root: docker build -f runners/codex/Dockerfile -t runner-codex . (or make docker-build-examples)
ARG BASE_IMAGE=golang:1.27
FROM --platform=$BUILDPLATFORM ${BASE_IMAGE} AS builder
ARG TARGETOS
ARG TARGETARCH
WORKDIR /workspace
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -trimpath -o runner ./runners/codex

# The Codex CLI, pinned by version and checksum (static musl builds, Apache-2.0).
FROM --platform=$BUILDPLATFORM debian:trixie-slim AS codex
ARG TARGETARCH
ARG CODEX_VERSION=0.180.0
ARG CODEX_SHA256_AMD64=5e71d014a798f154f0bf569f7b3b580b6506ddc3981fadbe8c7947c9bb8ea008
ARG CODEX_SHA256_ARM64=4ed8e88d543f90fb5d695303f739f3ec50a515cf1d8cf04f6c24e3d5c9b7409c
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/*
RUN set -eu; \
    case "$TARGETARCH" in \
      amd64) triple=x86_64-unknown-linux-musl; sum=$CODEX_SHA256_AMD64 ;; \
      arm64) triple=aarch64-unknown-linux-musl; sum=$CODEX_SHA256_ARM64 ;; \
      *) echo "no Codex build for $TARGETARCH" >&2; exit 1 ;; \
    esac; \
    curl -fsSL -o /codex.tgz "https://github.com/openai/codex/releases/download/rust-v${CODEX_VERSION}/codex-${triple}.tar.gz"; \
    echo "$sum  /codex.tgz" | sha256sum -c -; \
    tar -xzf /codex.tgz -C /; mv "/codex-${triple}" /codex
# The CLI's LICENSE and NOTICE (Apache-2.0 asks for both with the binary), from the same release tag.
ARG CODEX_LICENSE_SHA256=d17f227e4df5da1600391338865ce0f3055211760a36688f816941d58232d8dc
ARG CODEX_NOTICE_SHA256=9d71575ecfd9a843fc1677b0efb08053c6ba9fd686a0de1a6f5382fd3c220915
RUN set -eu; mkdir /licenses; \
    for f in LICENSE NOTICE; do \
      curl -fsSL -o "/licenses/$f" "https://raw.githubusercontent.com/openai/codex/rust-v${CODEX_VERSION}/$f"; \
    done; \
    echo "$CODEX_LICENSE_SHA256  /licenses/LICENSE" | sha256sum -c -; \
    echo "$CODEX_NOTICE_SHA256  /licenses/NOTICE" | sha256sum -c -

# A shell and git for the coding agent's commands; the Pod (and its RuntimeClass) is the sandbox.
FROM debian:trixie-slim
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git && rm -rf /var/lib/apt/lists/*
COPY --from=codex /codex /usr/local/bin/codex
COPY --from=codex /licenses /usr/share/doc/codex
COPY --from=builder /workspace/runner /runner
USER 65532:65532
ENTRYPOINT ["/runner"]
