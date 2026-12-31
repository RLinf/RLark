# Core-only image. Build with the repository root as context.
ARG GO_BASE_IMAGE=golang:1.26-alpine
ARG RUNTIME_BASE_IMAGE=ubuntu:22.04
FROM ${GO_BASE_IMAGE} AS builder
# Go module resolution settings. Override GOPROXY/GOSUMDB for restricted networks.
ARG GOPROXY=https://proxy.golang.org,direct
ARG GOSUMDB=sum.golang.org
ENV GOPROXY=${GOPROXY} GOSUMDB=${GOSUMDB}
WORKDIR /src
COPY api/go.mod api/go.sum ./api/
COPY sdks/execution-go/go.mod sdks/execution-go/go.sum ./sdks/execution-go/
COPY apps/embodied-runtime/charts/go.mod ./apps/embodied-runtime/charts/
COPY apps/rlark/go.mod apps/rlark/go.sum ./apps/rlark/
RUN --mount=type=cache,target=/go/pkg/mod go mod download -C apps/rlark
COPY api/ ./api/
COPY sdks/execution-go/ ./sdks/execution-go/
COPY apps/embodied-runtime/charts/ ./apps/embodied-runtime/charts/
COPY apps/rlark/ ./apps/rlark/

# -- Version injection -----------------------------------------------------
# Keep the defaults aligned with pkg/version so an image built without these
# arguments still reports the same placeholders as a plain `go build`.
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown

RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    cd apps/rlark && \
    LDFLAGS="-s -w \
      -X github.com/rlinf/rlark/apps/rlark/pkg/version.Version=${VERSION} \
      -X github.com/rlinf/rlark/apps/rlark/pkg/version.Commit=${COMMIT} \
      -X github.com/rlinf/rlark/apps/rlark/pkg/version.BuildTime=${BUILD_TIME}" && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="$LDFLAGS" -o /server             ./cmd/server/... && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="$LDFLAGS" -o /controller-manager ./cmd/controller-manager/... && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="$LDFLAGS" -o /agent              ./cmd/agent/... && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="$LDFLAGS" -o /network-sidecar    ./cmd/network-sidecar/... && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="$LDFLAGS" -o /rlark-tools        ./cmd/rlark-tools

# -- Runtime stage ---------------------------------------------------------
FROM ${RUNTIME_BASE_IMAGE}
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=builder /server /usr/local/bin/server
COPY --from=builder /controller-manager /usr/local/bin/controller-manager
COPY --from=builder /agent /usr/local/bin/agent
COPY --from=builder /network-sidecar /usr/local/bin/network-sidecar
COPY --from=builder /rlark-tools /usr/local/bin/rlark-tools
