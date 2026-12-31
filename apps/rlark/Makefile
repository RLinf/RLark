# Variables

REGISTRY        ?= rlinf
VERSION         ?= latest
IMAGE_TAG       ?= $(VERSION)
BUILDX_PLATFORMS ?= linux/amd64
GO_BASE_IMAGE   ?= golang:1.26-alpine
RUNTIME_BASE_IMAGE ?= ubuntu:22.04
# Optional Go module overrides; empty leaves the Dockerfile defaults in effect.
GOPROXY         ?=
GOSUMDB         ?=
GOOS    ?= linux
GOARCH  ?= amd64

# Build-time version injection
VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
COMMIT     ?= $(shell git rev-parse HEAD 2>/dev/null || echo "unknown")
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo "unknown")
LDFLAGS    := -s -w \
	-X github.com/rlinf/rlark/apps/rlark/pkg/version.Version=$(VERSION) \
	-X github.com/rlinf/rlark/apps/rlark/pkg/version.Commit=$(COMMIT) \
	-X github.com/rlinf/rlark/apps/rlark/pkg/version.BuildTime=$(BUILD_TIME)

SERVER_BIN            := server
CONTROLLER_MANAGER_BIN := controller-manager
GATEWAY_BIN           := gateway
AGENT_BIN             := agent
NETWORK_SIDECAR_BIN   := network-sidecar
RLARKADM_BIN          := rlarkadm
RLARK_TOOLS_BIN       := rlark-tools

##@ Lint & format

.PHONY: lint fmt
lint: ## Lint Go (golangci-lint)
	@echo "Running golangci-lint (apps/rlark)..."
	@go mod download
	@golangci-lint run

fmt: ## Format Go (gofmt)
	@echo "Running gofmt (apps/rlark)..."
	@go mod download
	@gofmt -l -w ./cmd ./pkg

##@ Go targets

.PHONY: all build build-core
all: build ## Build all binaries (default)
build: $(SERVER_BIN) $(CONTROLLER_MANAGER_BIN) $(GATEWAY_BIN) $(AGENT_BIN) $(NETWORK_SIDECAR_BIN) $(RLARKADM_BIN) $(RLARK_TOOLS_BIN) ## Build all binaries
build-core: $(SERVER_BIN) $(CONTROLLER_MANAGER_BIN) $(AGENT_BIN) $(NETWORK_SIDECAR_BIN) $(RLARK_TOOLS_BIN) ## Build only core binaries

.PHONY: $(SERVER_BIN)
$(SERVER_BIN): ## Build server binary
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o bin/$@ ./cmd/$@/...

.PHONY: $(CONTROLLER_MANAGER_BIN)
$(CONTROLLER_MANAGER_BIN): ## Build controller-manager binary
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o bin/$@ ./cmd/$@/...

.PHONY: $(GATEWAY_BIN)
$(GATEWAY_BIN): ## Build gateway binary
	$(MAKE) -C ../rlark-gateway gateway OUTPUT_DIR=$(CURDIR)/bin GOOS=$(GOOS) GOARCH=$(GOARCH) VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_TIME=$(BUILD_TIME) LDFLAGS="$(LDFLAGS)"

.PHONY: $(AGENT_BIN)
$(AGENT_BIN): ## Build agent binary
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o bin/$@ ./cmd/$@/...

.PHONY: $(NETWORK_SIDECAR_BIN)
$(NETWORK_SIDECAR_BIN): ## Build network-sidecar binary
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o bin/$@ ./cmd/$@/...

.PHONY: $(RLARKADM_BIN)
$(RLARKADM_BIN): ## Build rlarkadm binary
	$(MAKE) -C ../rlarkadm rlarkadm OUTPUT_DIR=$(CURDIR)/bin GOOS=$(GOOS) GOARCH=$(GOARCH) VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_TIME=$(BUILD_TIME) LDFLAGS="$(LDFLAGS)"

.PHONY: rlark-upgrade
rlark-upgrade: ## Build the administration upgrade worker (compatibility entry point)
	$(MAKE) -C ../rlarkadm rlark-upgrade OUTPUT_DIR=$(CURDIR)/bin GOOS=$(GOOS) GOARCH=$(GOARCH) VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_TIME=$(BUILD_TIME) LDFLAGS="$(LDFLAGS)"

.PHONY: rlarkctl
rlarkctl: ## Build the administration Server CLI (compatibility entry point)
	$(MAKE) -C ../rlarkadm rlarkctl OUTPUT_DIR=$(CURDIR)/bin GOOS=$(GOOS) GOARCH=$(GOARCH) VERSION=$(VERSION) COMMIT=$(COMMIT) BUILD_TIME=$(BUILD_TIME) LDFLAGS="$(LDFLAGS)"

.PHONY: $(RLARK_TOOLS_BIN)
$(RLARK_TOOLS_BIN): ## Build rlark-tools binary
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o bin/$@ ./cmd/rlark-tools

.PHONY: vet test test-tenancy clean
vet: ## Run go vet
	go vet ./...

test: ## Run tests
	go test -v -count=1 ./...

test-tenancy: ## Run tenancy-focused tests against a real PostgreSQL container (requires Docker); omits -short
	go test -v -count=1 ./pkg/db/... ./pkg/tenant/...

##@ envtest

# setup-envtest is pinned to the controller-runtime release branch that matches
# the controller-runtime version in go.mod, so the downloaded control-plane
# binaries stay compatible with pkg/envtest.
# The control-plane archive is fetched from GitHub releases; set HTTPS_PROXY if
# that host is unreachable from the build environment, or explicitly opt into
# a trusted GitHub URL-prefix proxy with ENVTEST_GH_PROXY (empty by default).
SETUP_ENVTEST_VERSION ?= release-0.24
ENVTEST_K8S_VERSION   ?= 1.34.1
ENVTEST_GH_PROXY      ?=
LOCALBIN              := $(CURDIR)/bin
SETUP_ENVTEST         := $(LOCALBIN)/setup-envtest

ifeq ($(strip $(ENVTEST_GH_PROXY)),)
ENVTEST_USE = "$(SETUP_ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path
else
ENVTEST_USE = go run ./cmd/envtest-proxy --proxy "$(ENVTEST_GH_PROXY)" --tool "$(SETUP_ENVTEST)" --version "$(ENVTEST_K8S_VERSION)" --bin-dir "$(LOCALBIN)"
endif

.PHONY: setup-envtest test-envtest
setup-envtest: ## Install setup-envtest and download envtest control-plane binaries into bin/
	@mkdir -p $(LOCALBIN)
	@test -x $(SETUP_ENVTEST) || \
		GOBIN=$(LOCALBIN) go install sigs.k8s.io/controller-runtime/tools/setup-envtest@$(SETUP_ENVTEST_VERSION)
	@$(ENVTEST_USE) >/dev/null

test-envtest: setup-envtest ## Run tests against a real API server (envtest); omits -short
	@assets="$$($(SETUP_ENVTEST) use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -i -p path)" || exit $$?; \
		KUBEBUILDER_ASSETS="$$assets" go test -v -count=1 ./...

clean: ## Clean Go cache and bin/
	go clean -cache
	rm -rf bin/

##@ Docker

.PHONY: docker-build docker-push
docker-build docker-push: ## Build the core-only rlark image (load or push)
	docker buildx build --platform $(BUILDX_PLATFORMS) \
		$(if $(filter docker-push,$@),--push,--load) \
		--build-arg GO_BASE_IMAGE=$(GO_BASE_IMAGE) \
		--build-arg RUNTIME_BASE_IMAGE=$(RUNTIME_BASE_IMAGE) \
		$(if $(GOPROXY),--build-arg GOPROXY=$(GOPROXY)) \
		$(if $(GOSUMDB),--build-arg GOSUMDB=$(GOSUMDB)) \
		--build-arg VERSION=$(VERSION) \
		--build-arg COMMIT=$(COMMIT) \
		--build-arg BUILD_TIME=$(BUILD_TIME) \
		-t $(REGISTRY)/rlark:$(IMAGE_TAG) -f Dockerfile ../..

.PHONY: docker-upgrade-push
docker-upgrade-push: ## Build unified rlarkadm image and push (compatibility target)
	$(MAKE) -C ../rlarkadm docker-upgrade-push REGISTRY=$(REGISTRY) IMAGE_TAG=$(IMAGE_TAG) BUILDX_PLATFORMS=$(BUILDX_PLATFORMS) GO_BASE_IMAGE=$(GO_BASE_IMAGE) RUNTIME_BASE_IMAGE=$(RUNTIME_BASE_IMAGE) GOPROXY=$(GOPROXY) GOSUMDB=$(GOSUMDB)


##@ Help

.PHONY: help
help: ## Show this help
	@awk 'BEGIN {FS = ":.*##"; printf "Usage: make \033[36m<target>\033[0m\n\n"} \
		/^[a-zA-Z_-]+:.*##/ { printf "  \033[36m%-30s\033[0m %s\n", $$1, $$2 } \
		/^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) }' $(MAKEFILE_LIST)
	@echo ""
	@echo "  \033[1mVariables:\033[0m"
	@echo "  REGISTRY             Container registry (default: rlinf)"
	@echo "  IMAGE_TAG            Image tag (default: latest; also: VERSION)"
	@echo "  BUILDX_PLATFORMS     Multi-arch targets (default: linux/amd64)"
	@echo "  GO_BASE_IMAGE        Go builder image (default: golang:1.26-alpine)"
	@echo "  RUNTIME_BASE_IMAGE   Runtime base image (default: ubuntu:22.04)"
	@echo "  GOPROXY              Go module proxy for image builds (default: Dockerfile value)"
	@echo "  GOSUMDB              Go checksum database for image builds (default: Dockerfile value)"
