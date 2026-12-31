#!/usr/bin/env bash
# Installs Calico, pinned by version and checksum, into the kind cluster $1 (make e2e-calico). Its
# images are pulled on the host and loaded, one platform's archive: the kind node's own pulls of
# outside images have stalled for minutes.
set -euo pipefail
cluster="$1"
version=v3.33.1
sum=3368e62807b949438842e31f46c9b6df741731b4c755d0a622dd062b2cb20495
kind="${KIND:-kind}"
platform="linux/$(go env GOARCH)"
work="$(mktemp -d)"
trap 'rm -r "$work"' EXIT

curl -sSfLo "$work/calico.yaml" "https://raw.githubusercontent.com/projectcalico/calico/${version}/manifests/calico.yaml"
echo "${sum}  $work/calico.yaml" | sha256sum -c -
for image in calico node third-party-cni-plugins; do
  ref="quay.io/calico/${image}:${version}"
  docker pull -q --platform "$platform" "$ref"
  docker save --platform "$platform" -o "$work/image.tar" "$ref"
  "$kind" load image-archive "$work/image.tar" --name "$cluster"
done
kubectl apply --server-side -f "$work/calico.yaml"
kubectl -n kube-system rollout status daemonset/calico-node --timeout=5m
kubectl -n kube-system rollout status deployment/calico-kube-controllers --timeout=5m
kubectl wait node --all --for=condition=Ready --timeout=3m
