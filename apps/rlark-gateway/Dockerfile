# Gateway-only image. Build with the repository root as context.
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
COPY apps/rlark-gateway/go.mod apps/rlark-gateway/go.sum ./apps/rlark-gateway/
RUN --mount=type=cache,target=/go/pkg/mod go mod download -C apps/rlark-gateway
COPY api/ ./api/
COPY sdks/execution-go/ ./sdks/execution-go/
COPY apps/embodied-runtime/charts/ ./apps/embodied-runtime/charts/
COPY apps/rlark/ ./apps/rlark/
COPY apps/rlark-gateway/ ./apps/rlark-gateway/
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -C apps/rlark-gateway \
      -ldflags="-s -w -X github.com/rlinf/rlark/apps/rlark/pkg/version.Version=${VERSION} -X github.com/rlinf/rlark/apps/rlark/pkg/version.Commit=${COMMIT} -X github.com/rlinf/rlark/apps/rlark/pkg/version.BuildTime=${BUILD_TIME}" \
      -o /gateway ./cmd/gateway
FROM ${RUNTIME_BASE_IMAGE}
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates && rm -rf /var/lib/apt/lists/*
COPY --from=builder /gateway /usr/local/bin/gateway
ENTRYPOINT ["/usr/local/bin/gateway"]
