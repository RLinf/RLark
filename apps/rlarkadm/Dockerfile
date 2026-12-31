# Operator tools image. Build with the repository root as context.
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
COPY apps/rlarkadm/go.mod apps/rlarkadm/go.sum ./apps/rlarkadm/
RUN --mount=type=cache,target=/go/pkg/mod go mod download -C apps/rlarkadm
COPY api/ ./api/
COPY sdks/execution-go/ ./sdks/execution-go/
COPY apps/embodied-runtime/charts/ ./apps/embodied-runtime/charts/
COPY apps/rlark/ ./apps/rlark/
COPY apps/rlarkadm/ ./apps/rlarkadm/
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_TIME=unknown
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    cd apps/rlarkadm && \
    LDFLAGS="-s -w -X github.com/rlinf/rlark/apps/rlark/pkg/version.Version=${VERSION} -X github.com/rlinf/rlark/apps/rlark/pkg/version.Commit=${COMMIT} -X github.com/rlinf/rlark/apps/rlark/pkg/version.BuildTime=${BUILD_TIME}" && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="$LDFLAGS" -o /rlarkadm ./cmd/rlarkadm && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="$LDFLAGS" -o /rlarkctl ./cmd/rlarkctl && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags="$LDFLAGS" -o /rlark-upgrade ./cmd/rlark-upgrade
FROM ${RUNTIME_BASE_IMAGE}
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl && rm -rf /var/lib/apt/lists/*
ARG TARGETARCH
ARG KUBECTL_VERSION=1.33.1
RUN curl -fsSL -o /usr/local/bin/kubectl \
      "https://dl.k8s.io/release/v${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl" \
    && chmod +x /usr/local/bin/kubectl
COPY --from=builder /rlarkadm /usr/local/bin/rlarkadm
COPY --from=builder /rlarkctl /usr/local/bin/rlarkctl
COPY --from=builder /rlark-upgrade /usr/local/bin/rlark-upgrade
ENTRYPOINT ["/usr/local/bin/rlarkadm"]
