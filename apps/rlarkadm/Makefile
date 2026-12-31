# Administration tools share the core version contract, not its command assembly.
GOOS       ?= linux
GOARCH     ?= amd64
OUTPUT_DIR ?= $(CURDIR)/bin
VERSION    ?= latest
COMMIT     ?= $(shell git rev-parse HEAD 2>/dev/null || echo "unknown")
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || echo "unknown")
LDFLAGS    := -s -w \
	-X github.com/rlinf/rlark/apps/rlark/pkg/version.Version=$(VERSION) \
	-X github.com/rlinf/rlark/apps/rlark/pkg/version.Commit=$(COMMIT) \
	-X github.com/rlinf/rlark/apps/rlark/pkg/version.BuildTime=$(BUILD_TIME)

.PHONY: all build rlarkadm rlarkctl rlark-upgrade lint fmt vet test
all: build
build: rlarkadm rlarkctl rlark-upgrade
rlarkadm rlarkctl rlark-upgrade:
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -ldflags="$(LDFLAGS)" -o $(OUTPUT_DIR)/$@ ./cmd/$@
lint:
	go mod download
	golangci-lint run
fmt:
	gofmt -l -w ./cmd ./pkg
vet:
	go vet ./...
test:
	go test -v -count=1 ./...

REGISTRY ?= rlinf
IMAGE_TAG ?= $(VERSION)
BUILDX_PLATFORMS ?= linux/amd64
GO_BASE_IMAGE ?= golang:1.26-alpine
RUNTIME_BASE_IMAGE ?= ubuntu:22.04
# Optional Go module overrides; empty leaves the Dockerfile defaults in effect.
GOPROXY ?=
GOSUMDB ?=
.PHONY: docker-build docker-push docker-upgrade-build docker-upgrade-push
docker-build docker-push docker-upgrade-build docker-upgrade-push:
	docker buildx build --platform $(BUILDX_PLATFORMS) \
		$(if $(filter docker-push docker-upgrade-push,$@),--push,--load) \
		--build-arg GO_BASE_IMAGE=$(GO_BASE_IMAGE) \
		--build-arg RUNTIME_BASE_IMAGE=$(RUNTIME_BASE_IMAGE) \
		$(if $(GOPROXY),--build-arg GOPROXY=$(GOPROXY)) \
		$(if $(GOSUMDB),--build-arg GOSUMDB=$(GOSUMDB)) \
		--build-arg VERSION=$(VERSION) \
		--build-arg COMMIT=$(COMMIT) \
		--build-arg BUILD_TIME=$(BUILD_TIME) \
		-t $(REGISTRY)/rlarkadm:$(IMAGE_TAG) \
		-f Dockerfile ../..
