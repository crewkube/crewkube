# Image URL to use all building/pushing image targets
# YEAR is the year in the generated files' header: the project's copyright year, fixed so the generated files do not change on New Year.
YEAR ?= 2026

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# Be aware that the target commands are only tested with Docker which is
# scaffolded by default. However, you might want to replace it to use other
# tools. (i.e. podman)
CONTAINER_TOOL ?= docker

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-15s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	"$(CONTROLLER_GEN)" rbac:roleName=manager-role crd:allowDangerousTypes=true webhook paths="./..." output:crd:artifacts:config=config/crd/bases
	"$(CONTROLLER_GEN)" crd:allowDangerousTypes=true paths="./..." output:crd:artifacts:config=charts/crewkube/crds
	cp config/rbac/role.yaml charts/crewkube/files/role.yaml
	go run ./hack/crdref

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	"$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt",year=$(YEAR) paths="./..."
	sh hack/assistant-reference.sh

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet setup-envtest ## Run tests.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test -race $$(go list ./... | grep -v /e2e) -coverprofile cover.out

# TODO(user): To use a different vendor for e2e tests, modify the setup under 'tests/e2e'.
# The default setup assumes Kind is pre-installed and builds/loads the Manager Docker image locally.
# kubectl kuberc is disabled by default for test isolation; enable with:
# - KUBECTL_KUBERC=true
# CertManager is installed by default; skip with:
# - CERT_MANAGER_INSTALL_SKIP=true
KIND_CLUSTER ?= crewkube-test-e2e
# E2E_LABELS is the Ginkgo label filter of make e2e: all specs except the opt-in smoke test.
E2E_LABELS ?= !smoke
KIND_DEV_CLUSTER ?= crewkube-dev

.PHONY: setup-test-e2e
setup-test-e2e: ## Set up a Kind cluster for e2e tests if it does not exist
	@command -v $(KIND) >/dev/null 2>&1 || { \
		echo "Kind is not installed. Please install Kind manually."; \
		exit 1; \
	}
	@case "$$($(KIND) get clusters)" in \
		*"$(KIND_CLUSTER)"*) \
			echo "Kind cluster '$(KIND_CLUSTER)' already exists. Skipping creation." ;; \
		*) \
			echo "Creating Kind cluster '$(KIND_CLUSTER)'..."; \
			$(KIND) create cluster --name $(KIND_CLUSTER) $(if $(KIND_CONFIG),--config $(KIND_CONFIG)) ;; \
	esac

.PHONY: test-e2e
test-e2e: manifests generate fmt vet test-e2e-group ## Run the e2e tests. Expected an isolated environment using Kind.

.PHONY: test-e2e-group
test-e2e-group: setup-test-e2e ## Run the e2e specs of E2E_LABELS in KIND_CLUSTER, without generating code first.
	@# The cluster goes away even when a test fails (recipes run with -e, so the failure is caught),
	@# and the next run never reuses a dirty one.
	@# E2E_LABELS selects specs by Ginkgo label, so CI runs the groups tools and blueprints in parallel;
	@# E2E_FOCUS narrows them to the specs whose names match, such as one blueprint's folder.
	@# The whole suite runs longer than Ginkgo's default hour, so its timeout is set explicitly.
	rc=0; KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) E2E_NODES=$(E2E_NODES) go test -tags=e2e -timeout 120m ./test/e2e/ -v -ginkgo.v -ginkgo.timeout=115m \
		-ginkgo.label-filter='$(E2E_LABELS)' $(if $(E2E_FOCUS),-ginkgo.focus='$(E2E_FOCUS)') || rc=$$?; $(MAKE) cleanup-test-e2e; exit $$rc

.PHONY: gateway-contract
gateway-contract: ## Run the gateway contract (0001 §5) against a model gateway: URL=<base, e.g. http://gw/v1> MODEL=<name>; key in GATEWAY_KEY.
	GATEWAY_URL=$(URL) GATEWAY_MODEL=$(MODEL) go test -count=1 -run TestGateway -v ./test/gatewaycontract/

.PHONY: contract
contract: ## Run the runtime contract tests (0002 §11) against nano; with IMAGE=<image> or COMMAND=<command> also against that runner.
	CONTRACT_IMAGE=$(IMAGE) CONTRACT_COMMAND='$(COMMAND)' CONTAINER_TOOL=$(CONTAINER_TOOL) go test -race -count=1 ./test/contract/...

# PostgreSQL with pgvector for the store tests of make test-postgres; the image is pinned like every image the tests run.
POSTGRES_IMAGE ?= pgvector/pgvector:0.8.1-pg17@sha256:3e8b3adfd27b5707128f60956f62a793c3c9326ea8cfaf0eab7adccb5d700b21
POSTGRES_PORT ?= 55432

.PHONY: test-postgres
test-postgres: ## Run the PostgreSQL store tests against a throwaway PostgreSQL container (make test skips them).
	@$(MAKE) --no-print-directory store-tests STORES=postgres \
		GO_TEST="go test -race -count=1 -run 'Postgres|Backends|TestAsyncRun|TestResume|TestErase' ./internal/..."

# Redis 8 with its Query Engine for the store tests of make test-redis, pinned like every image the tests run.
REDIS_IMAGE ?= redis:8.2-alpine@sha256:c2f846a0f0768d6b8049518442de3de14b71e07e12a1450fcb2573602ac0dcf3
REDIS_PORT ?= 56379

.PHONY: test-redis
test-redis: ## Run the Redis store tests (memory, the StateStore check) against a throwaway Redis container (make test skips them).
	@$(MAKE) --no-print-directory store-tests STORES=redis GO_TEST="go test -race -count=1 -run 'Redis|Backends' ./internal/..."

.PHONY: test-stores
test-stores: ## Run every gate test with both stores and report its coverage, then the operator's store tests; CI runs this.
	@$(MAKE) --no-print-directory store-tests STORES="postgres redis" \
		GO_TEST="go test -race -count=1 -cover ./internal/gate/ && go test -race -count=1 -run 'Postgres|Redis' ./internal/controller/"

# store-tests starts the STORES (postgres, redis) as throwaway containers, runs GO_TEST with their URLs, and removes them.
.PHONY: store-tests
store-tests:
	rc=0; \
	case " $(STORES) " in *" postgres "*) \
		$(CONTAINER_TOOL) rm -f crewkube-test-postgres >/dev/null 2>&1; \
		$(CONTAINER_TOOL) run -d --name crewkube-test-postgres -p 127.0.0.1:$(POSTGRES_PORT):5432 \
			-e POSTGRES_USER=crewkube -e POSTGRES_PASSWORD=test-only -e POSTGRES_DB=crewkube $(POSTGRES_IMAGE) >/dev/null; \
		for i in $$(seq 30); do $(CONTAINER_TOOL) exec crewkube-test-postgres pg_isready -U crewkube -d crewkube >/dev/null 2>&1 && break; sleep 1; done; \
		sleep 1; $(CONTAINER_TOOL) exec crewkube-test-postgres psql -U crewkube -d crewkube -qc 'CREATE EXTENSION vector' || rc=$$?; \
		export CREWKUBE_TEST_POSTGRES_URL=postgresql://crewkube:test-only@127.0.0.1:$(POSTGRES_PORT)/crewkube;; esac; \
	case " $(STORES) " in *" redis "*) \
		$(CONTAINER_TOOL) rm -f crewkube-test-redis >/dev/null 2>&1; \
		$(CONTAINER_TOOL) run -d --name crewkube-test-redis -p 127.0.0.1:$(REDIS_PORT):6379 $(REDIS_IMAGE) \
			redis-server --save '' --requirepass test-only >/dev/null; \
		for i in $$(seq 30); do $(CONTAINER_TOOL) exec crewkube-test-redis redis-cli -a test-only --no-auth-warning ping >/dev/null 2>&1 && break; sleep 1; done; \
		export CREWKUBE_TEST_REDIS_URL=redis://default:test-only@127.0.0.1:$(REDIS_PORT);; esac; \
	if [ $$rc = 0 ]; then $(GO_TEST) || rc=$$?; fi; \
	$(CONTAINER_TOOL) rm -f crewkube-test-postgres crewkube-test-redis >/dev/null 2>&1; exit $$rc

.PHONY: smoke
smoke: setup-test-e2e ## Opt-in: the agent against a real small model (Ollama, Qwen3 0.6B); downloads about 4 GB.
	rc=0; KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) go test -tags=e2e ./test/e2e/ -v -ginkgo.v \
		-ginkgo.label-filter=smoke -timeout 40m || rc=$$?; $(MAKE) cleanup-test-e2e; exit $$rc

.PHONY: e2e-cluster
e2e-cluster: manifests generate fmt vet ## Before a release: the HA, network, and drain specs on a three-node kind cluster.
	$(MAKE) test-e2e-group KIND_CLUSTER=crewkube-e2e-nodes KIND_CONFIG=test/e2e/testdata/kind-nodes.yaml E2E_NODES=3 \
		E2E_FOCUS='Nodes|Model gateway|Egress|Lifecycle|Test cluster|Internal demo'

.PHONY: e2e-calico
e2e-calico: manifests generate fmt vet ## Before a release: the network and enforcement specs on Calico, a second NetworkPolicy engine.
	$(MAKE) setup-test-e2e KIND_CLUSTER=crewkube-e2e-calico KIND_CONFIG=test/e2e/testdata/kind-calico.yaml
	KIND=$(KIND) hack/install-calico.sh crewkube-e2e-calico || { $(MAKE) cleanup-test-e2e KIND_CLUSTER=crewkube-e2e-calico; exit 1; }
	$(MAKE) test-e2e-group KIND_CLUSTER=crewkube-e2e-calico E2E_FOCUS='Internal demo|Test cluster|Model gateway|Egress'

.PHONY: upgrade-test
upgrade-test: manifests generate fmt vet setup-test-e2e ## The upgrade from a published release FROM=<vX.Y.Z> to this tree, with the Upgrade guide's commands, in its own kind cluster.
	@test -n "$(FROM)" || { echo "FROM=<vX.Y.Z> names the published release to upgrade from"; exit 1; }
	rc=0; E2E_UPGRADE_FROM=$(FROM) KIND=$(KIND) KIND_CLUSTER=$(KIND_CLUSTER) go test -tags=e2e -timeout 60m ./test/e2e/ -v -ginkgo.v \
		-ginkgo.label-filter=upgrade || rc=$$?; $(MAKE) cleanup-test-e2e; exit $$rc

.PHONY: cleanup-test-e2e
cleanup-test-e2e: ## Tear down the Kind cluster used for e2e tests
	@$(KIND) delete cluster --name $(KIND_CLUSTER)

.PHONY: lint
lint: golangci-lint ## Run golangci-lint linter
	"$(GOLANGCI_LINT)" run

.PHONY: lint-chart
lint-chart: manifests ## Lint the Helm chart and check that it renders.
	$(HELM) lint --strict charts/crewkube
	$(HELM) template crewkube charts/crewkube --namespace crewkube-system > /dev/null
	$(HELM) template crewkube charts/crewkube --namespace crewkube-system \
		--set dashboards.enabled=true --set agents.podMonitor.enabled=true \
		--set operator.metrics.serviceMonitor.enabled=true > /dev/null

.PHONY: lint-fix
lint-fix: golangci-lint ## Run golangci-lint linter and perform fixes
	"$(GOLANGCI_LINT)" run --fix

.PHONY: lint-config
lint-config: golangci-lint ## Verify golangci-lint linter configuration
	"$(GOLANGCI_LINT)" config verify

##@ Checks

.PHONY: check
check: lint lint-chart test ## Everything that needs no cluster: format, vet, lint, unit and envtest tests. Run before every commit.

.PHONY: verify
verify: check vulncheck ## CI: check, known vulnerabilities, and generated files committed.
	go mod tidy
	cd blueprints/external-engines/temporal && go mod tidy && go vet .
	@git diff --exit-code -- . ':(exclude)cover.out' || { echo "Generated or formatted files differ: run 'make check' and commit the result."; exit 1; }

.PHONY: vulncheck
vulncheck: ## Report known vulnerabilities in dependencies and the standard library.
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...
	cd blueprints/external-engines/temporal && go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

.PHONY: release-eval
RELEASE_EVAL_CLUSTER ?= crewkube-release-eval
release-eval: manifests generate docker-build ## The release evaluation set (test/releaseeval) in its own kind cluster; RELEASE_EVAL_MODEL=local (Ollama) or hosted.
	export KUBECONFIG=/tmp/$(RELEASE_EVAL_CLUSTER).kubeconfig; rc=0; \
	$(KIND) delete cluster --name $(RELEASE_EVAL_CLUSTER) >/dev/null 2>&1 || true; \
	$(KIND) create cluster --name $(RELEASE_EVAL_CLUSTER) && \
	KIND=$(KIND) KIND_CLUSTER=$(RELEASE_EVAL_CLUSTER) go test -tags=releaseeval -timeout 4h -count=1 -v ./test/releaseeval/ || rc=$$?; \
	$(KIND) delete cluster --name $(RELEASE_EVAL_CLUSTER); exit $$rc

.PHONY: bench
BENCH_CLUSTER ?= crewkube-bench
bench: manifests generate docker-build ## Benchmarks in their own kind cluster (test/bench): 10 and 100 real agents, 1,000 on KWOK nodes; report in /tmp/crewkube-bench.md.
	@# Its own kubeconfig, so the current context of yours stays as it is.
	export KUBECONFIG=/tmp/$(BENCH_CLUSTER).kubeconfig; rc=0; \
	$(KIND) delete cluster --name $(BENCH_CLUSTER) >/dev/null 2>&1 || true; \
	$(KIND) create cluster --name $(BENCH_CLUSTER) --config test/bench/kind.yaml && \
	KIND=$(KIND) KIND_CLUSTER=$(BENCH_CLUSTER) go test -tags=bench -timeout 4h -count=1 -v ./test/bench/ || rc=$$?; \
	$(KIND) delete cluster --name $(BENCH_CLUSTER); exit $$rc

.PHONY: e2e
e2e: test-e2e ## Run all end-to-end tests in their own kind cluster.

.PHONY: e2e-parallel
e2e-parallel: manifests generate fmt vet docker-build ## Run all end-to-end tests in two kind clusters at once.
	@# Two halves of about the same length: blueprints and tools, and everything else. Each has its own
	@# cluster and kubeconfig, because kind sets the current context of a shared one. Logs go to
	@# /tmp/crewkube-e2e-{a,b}.log; memory and CPU are sampled every 30 s into /tmp/crewkube-e2e-usage.log.
	@(while sleep 30; do date +%T; free -m | sed -n 2p; docker stats --no-stream --format '{{.Name}} {{.CPUPerc}} {{.MemUsage}}'; done) \
		> /tmp/crewkube-e2e-usage.log 2>&1 & sampler=$$!; \
	group() { KUBECONFIG=/tmp/crewkube-e2e-$$1.kubeconfig $(MAKE) --no-print-directory test-e2e-group \
		KIND_CLUSTER=crewkube-e2e-$$1 E2E_LABELS="$$2" > /tmp/crewkube-e2e-$$1.log 2>&1; }; \
	group a 'blueprints || tools' & a=$$!; group b '!smoke && !tools && !blueprints' & b=$$!; \
	rc=0; wait $$a || rc=1; wait $$b || rc=1; kill $$sampler; \
	grep -a -h -E 'Ran [0-9]+ of|Passed|\[FAIL\]' /tmp/crewkube-e2e-a.log /tmp/crewkube-e2e-b.log; exit $$rc

.PHONY: kind-up
kind-up: ## Create a local kind cluster for manual testing.
	@$(KIND) get clusters | grep -qx "$(KIND_DEV_CLUSTER)" || $(KIND) create cluster --name $(KIND_DEV_CLUSTER)

.PHONY: kind-down
kind-down: ## Delete the local kind cluster.
	$(KIND) delete cluster --name $(KIND_DEV_CLUSTER)

##@ Build

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -o bin/manager cmd/controller/main.go

.PHONY: build-plugin
build-plugin: ## Build the kubectl plugin as bin/kubectl-crewkube; put bin on your PATH to use kubectl crewkube.
	go build -o bin/kubectl-crewkube ./cmd/kubectl-crewkube

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/controller

REGISTRY ?= ghcr.io/crewkube
TAG ?= dev
# name=package of every image CrewKube builds; one Dockerfile, the package as build argument.
IMAGES := operator=./cmd/controller gate=./cmd/gate runner-nano=./runners/nano fakemodel=./test/fakemodel/cmd/fakemodel fakemcp=./test/fakemcp/cmd/fakemcp checkpointrunner=./test/checkpointrunner/cmd

# Override BASE_IMAGE to build from another registry, e.g. make docker-build BASE_IMAGE=docker.io/library/golang:1.27
.PHONY: docker-build
docker-build: ## Build the operator, gate, runner-nano, and test fake images as $(REGISTRY)/<name>:$(TAG).
	@set -e; for i in $(IMAGES); do \
		$(CONTAINER_TOOL) build $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) \
			--build-arg PKG=$${i#*=} -t $(REGISTRY)/$${i%%=*}:$(TAG) . ; \
	done

# The example runners (runners/README.md): published with each release, built from their own Dockerfiles.
EXAMPLE_RUNNERS := runner-pydantic-ai=runners/pydantic-ai/Dockerfile:runners/pydantic-ai runner-codex=runners/codex/Dockerfile:.
# Every image a release publishes.
RELEASE_IMAGES := operator gate runner-nano runner-pydantic-ai runner-codex fakemodel fakemcp

.PHONY: docker-build-examples
docker-build-examples: ## Build the example runner images as $(REGISTRY)/runner-pydantic-ai:$(TAG) and $(REGISTRY)/runner-codex:$(TAG).
	@set -e; for i in $(EXAMPLE_RUNNERS); do \
		spec=$${i#*=}; $(CONTAINER_TOOL) build -f $${spec%%:*} -t $(REGISTRY)/$${i%%=*}:$(TAG) $${spec#*:} ; \
	done

.PHONY: image-scan
image-scan: ## Fail on a known high or critical vulnerability with a fix in the released images $(REGISTRY)/<name>:$(TAG) (needs trivy).
	@set -e; for name in $(RELEASE_IMAGES); do \
		trivy image --quiet --exit-code 1 --severity HIGH,CRITICAL --ignore-unfixed $(REGISTRY)/$$name:$(TAG); \
	done

.PHONY: kind-load
kind-load: docker-build ## Build the images and load them into the kind cluster $(KIND_DEV_CLUSTER).
	@set -e; for i in $(IMAGES); do $(KIND) load docker-image --name $(KIND_DEV_CLUSTER) $(REGISTRY)/$${i%%=*}:$(TAG); done

##@ Deployment

HELM ?= helm
RELEASE_NAMESPACE ?= crewkube-system

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install only the CRDs (for make run).
	"$(KUSTOMIZE)" build config/crd | "$(KUBECTL)" apply --server-side -f -

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall the CRDs. Call with ignore-not-found=true to ignore missing objects.
	"$(KUSTOMIZE)" build config/crd | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -

.PHONY: deploy
# DEPLOY_ARGS adds Helm flags, such as --set-json for userIssuers.
deploy: manifests ## Install or upgrade the Helm chart (operator, CRDs, RBAC) with the images tagged $(TAG).
	$(HELM) upgrade --install crewkube charts/crewkube --namespace $(RELEASE_NAMESPACE) --create-namespace \
		--set images.registry=$(REGISTRY) --set images.tag=$(TAG) --wait --timeout 3m $(DEPLOY_ARGS)

.PHONY: undeploy
undeploy: ## Uninstall the Helm chart; CRDs stay (Helm never deletes them), make uninstall removes them.
	$(HELM) uninstall crewkube --namespace $(RELEASE_NAMESPACE) --ignore-not-found --wait

DEMO_NS ?= crewkube-demo
MODEL ?= fake

.PHONY: demo
demo: kind-up ## Demo on kind: the chart, a model (MODEL=fake or ollama), and the sample Agent in hack/demo.
	"$(KUBECTL)" config use-context kind-$(KIND_DEV_CLUSTER)
	$(MAKE) kind-load deploy
	@# The admission webhook's Service may need a moment after the operator is ready before it routes.
	@for i in 1 2 3 4 5 6 7 8 9 10; do "$(KUBECTL)" apply -f hack/demo/agent.yaml && exit 0; sleep 3; done; exit 1
	@if [ "$(MODEL)" = ollama ]; then \
		set -e; "$(KUBECTL)" apply -n $(DEMO_NS) -f hack/demo/ollama.yaml; \
		"$(KUBECTL)" -n $(DEMO_NS) rollout status deployment/ollama --timeout=15m; \
		"$(KUBECTL)" -n $(DEMO_NS) exec deployment/ollama -- ollama pull qwen3:0.6b; \
		"$(KUBECTL)" -n $(DEMO_NS) patch modelprovider local --type=merge -p '{"spec":{"url":"http://ollama:11434/v1"}}'; \
	fi
	"$(KUBECTL)" -n $(DEMO_NS) wait agent/hello --for=condition=Ready --timeout=4m
	@echo; echo "The agent is ready. Call it with: make demo-call PROMPT='Say hello'"

PROMPT ?= Say hello

.PHONY: demo-call
demo-call: ## Call the demo agent as its allowed caller through a port-forward and print the answer.
	@set -e; token=$$("$(KUBECTL)" -n $(DEMO_NS) create token caller --audience crewkube.com/$(DEMO_NS)); \
	"$(KUBECTL)" -n $(DEMO_NS) port-forward service/hello 18080:80 >/dev/null & pf=$$!; \
	trap 'kill $$pf' EXIT; sleep 2; \
	curl -sS -X POST http://127.0.0.1:18080/v1/interfaces/ask/v1 -H "Authorization: Bearer $$token" \
		-H 'Content-Type: application/json' -d '{"prompt":"$(PROMPT)"}'; echo

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/bin
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

## Tool Binaries
KUBECTL ?= kubectl
KIND ?= kind
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint

## Tool Versions
KUSTOMIZE_VERSION ?= v5.8.1
CONTROLLER_TOOLS_VERSION ?= v0.22.0

#ENVTEST_VERSION is the controller-runtime version to use for setup-envtest, derived from go.mod
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually (controller-runtime replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v")

#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

GOLANGCI_LINT_VERSION ?= v2.16.0
GOVULNCHECK_VERSION ?= v1.11.0
.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary.
$(KUSTOMIZE): $(LOCALBIN)
	$(call go-install-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))
	@test -f .custom-gcl.yml && { \
		echo "Building custom golangci-lint with plugins..." && \
		$(GOLANGCI_LINT) custom --destination $(LOCALBIN) --name golangci-lint-custom && \
		mv -f $(LOCALBIN)/golangci-lint-custom $(GOLANGCI_LINT); \
	} || true

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f "$(1)" ;\
GOBIN="$(LOCALBIN)" go install $${package} ;\
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)" ;\
} ;\
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef

define gomodver
$(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' $(1) 2>/dev/null)
endef
