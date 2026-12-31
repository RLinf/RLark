# Local Development and Debugging

## Prerequisites

- Go 1.26+
- Node.js 18+
- Docker and Docker Compose
- kind (for local Kubernetes clusters)
- jq (for JSON processing in scripts)

## Quick Start Environment

The one-click [Quick Start](../quickstart.md) script provides a complete development environment with Docker Compose (kcp + PostgreSQL) and two kind clusters. This is useful for integration testing but is not a production deployment.

```bash
bash apps/rlark/docs/examples/quickstart.sh
```

For repeatable tests against the project's long-running multi-cluster Kind
topology, see [End-to-end testing](e2e-testing.md). The E2E framework keeps
cluster paths, images, timeouts, and data-plane allowlists configurable.

## Building Go Components

Build all components:

```bash
make build
```

Individual components:

```bash
# Control plane
go build -o bin/rlark-server ./apps/rlark/cmd/server
go build -o bin/rlark-gateway ./apps/rlark-gateway/cmd/gateway
go build -o bin/rlark-controller-manager ./apps/rlark/cmd/controller-manager

# Data plane
go build -o bin/rlark-agent ./apps/rlark/cmd/agent
go build -o bin/rlark-network-sidecar ./apps/rlark/cmd/network-sidecar

# Tools
go build -o bin/rlarkadm ./apps/rlarkadm/cmd/rlarkadm
go build -o bin/rlarkctl ./apps/rlarkadm/cmd/rlarkctl
```

### Go dependency synchronization

Use the Go version declared by `go.work` and the module files. After changing Go
imports or dependencies, run from the repository root:

```bash
go work sync
make go-tidy
```

Review and commit all resulting `go.mod`, `go.sum`, `go.work`, and `go.work.sum`
changes. `make go-tidy` runs each workspace module with `GOWORK=off` and stops on
the first failure. Workspace builds can resolve dependencies supplied by another
module; application Docker builds do not copy `go.work`, so each application's
dependency files must also support independent builds. For example:

```bash
GOWORK=off CGO_ENABLED=0 go build -C apps/rlark-gateway -mod=readonly -o /tmp/rlark-gateway ./cmd/gateway
```

`make verify-go-modules` runs synchronization followed by tidy and compares the
dependency files with `HEAD`, including staged changes and new untracked files.
It modifies the local dependency files and fails if they differ from the commit
or either command fails. `make test-go-modules` tests the checks without downloads.

## Running Components Locally

Gateway and administration tools are separate Go modules. Build them directly
with `make -C apps/rlark-gateway build` and `make -C apps/rlarkadm build`;
outputs go to each app's `bin/`. The root `make build` and forwarding targets
`make -C apps/rlark gateway` / `rlarkadm` place release binaries under
`apps/rlark/bin/`. The upgrade worker can be built with
`make -C apps/rlark rlark-upgrade`. Image binaries use `/usr/local/bin/`.
For source ownership see [application boundaries](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/README.md).

`rlarkctl` is an operator tool in the administration app, not a platform-user
CLI. Build it with `make -C apps/rlarkadm rlarkctl`; the forwarding entry
`make -C apps/rlark rlarkctl` writes to `apps/rlark/bin/`. It is not added to
the default release archive or core image.

Image builds use the repository root as context. `make docker-build-rlark`
builds only core;
`make docker-build-rlark-gateway`, `make docker-build-rlarkadm`, and
`make docker-build-rlark-upgrade` build the corresponding application images; the upgrade target
is a compatibility alias for the administration image. Replace `build` with
`push` to publish. See [Deployment](../deployment.md) for image selection.

### Image and release builds

All image builds use the repository root as Docker context:

| Image | Dockerfile | Contents |
| --- | --- | --- |
| `rlark` | `apps/rlark/Dockerfile` | Server, Controller Manager, Agent, network sidecar, rlark-tools |
| `rlark-gateway` | `apps/rlark-gateway/Dockerfile` | Gateway |
| `rlarkadm` | `apps/rlarkadm/Dockerfile` | rlarkadm, rlarkctl, rlark-upgrade, kubectl |

Each Dockerfile builds its application module. There is no multi-application image bundle.
The administration image includes kubectl 1.33.1 for the target architecture.
It defaults to `rlarkadm`; upgrade Jobs explicitly run `/usr/local/bin/rlark-upgrade`.
Existing worker-image references are used unchanged when they provide that executable; new examples use `rlarkadm`.
Older Agents that rely on the image entrypoint need the [upgrade migration procedure](../admin-guide/upgrade.md#migrating-an-agent-that-relies-on-the-image-entrypoint)
before they can use the unified image.
The reusable `.github/workflows/docker-image.yml` owns image build/publish steps;
`docker-build.yml` and `release.yml` select these images plus UI and embodied-runtime.
Pull requests build without publishing; tag releases publish amd64/arm64 images to
`ghcr.io/<lowercase-repository-owner>/<image>:<tag>`, with image-scoped caches.
Stable releases also publish `latest`; prerelease tags containing a hyphen do not update it.
Core, Gateway, administration, and upgrade-worker Docker builds inject `VERSION`, `COMMIT`, and
`BUILD_TIME`; tag releases use the tag, commit SHA, and one shared release timestamp.
Local Docker builds pass the corresponding Makefile variables; direct Dockerfile defaults are
`dev`, `unknown`, and `unknown`. Image builds download Go modules through the `GOPROXY` and `GOSUMDB`
build arguments (`https://proxy.golang.org,direct` and `sum.golang.org` by default in the Dockerfiles);
the Gateway, core, and administration Makefiles forward `GOPROXY=... GOSUMDB=...` overrides to the build. GitHub releases retain existing hand-written titles, use the matching
`CHANGELOG.md` section with best-effort fallbacks, and attach only binary archives and checksums.
Binary releases build each application module and package
Server, Controller Manager, Gateway, Agent, network sidecar, rlarkadm, and rlark-tools
under the existing executable names. Go unit-test and lint matrices include both application modules.
Private CI pipelines also build core, Gateway, administration, UI, and embodied-runtime images.
Manual default-branch jobs use `DEV_VERSION`, tag jobs use `REL_VERSION`, and Go image builds pass the
tag (or development image version), commit SHA, and pipeline creation timestamp to the binaries.
Private shared templates supply registry and pipeline conventions; no separate worker image is built.

### Server

```bash
rlark-server \
  --auto-sign-tls-ca-cert \
  --db-config=apps/rlark/docs/examples/db-config.yaml \
  --kubeconfig=/tmp/rlark/admin.kubeconfig
```

### Gateway

```bash
rlark-gateway \
  --db-config=apps/rlark/docs/examples/db-config.yaml \
  --server-address=https://localhost:8443
```

### Controller Manager

```bash
rlark-controller-manager \
  --server-address=https://localhost:8443 \
  --db-config=apps/rlark/docs/examples/db-config.yaml \
  --leader-election=false \
  --metrics-bind-address=:0 \
  --health-probe-bind-address=:0
```

### Agent

```bash
rlark-agent \
  --mode=cluster --node-startup=embedded \
  --node-name=worker-01 \
  --server-address=https://localhost:8443 \
  --client-cert=/tmp/rlark/agent-certs/cert.pem \
  --client-key=/tmp/rlark/agent-certs/key.pem \
  --ca-cert=/tmp/rlark/agent-certs/ca-cert.pem \
  --image=rlark:latest
```

This example requires both roles' Kubernetes/node dependencies and socket permissions. For cluster-only development omit `--node-startup` and `--node-name`; external node deployment remains separate. Use `rlark-agent check-config` with the same configuration flags for effect-free local checks; see the [startup file contract](../reference/configuration.md#agent-startup-file-and-validation).

## Web UI Development

```bash
cd apps/rlark-ui
npm install
npm run dev
```

The UI runs on `http://localhost:5173` by default.

### Data Modes

The Web UI uses `VITE_DATA_MODE` to select its data source:

| Mode | Value | Description |
|------|-------|-------------|
| Mock | `mock` (default) | Uses mock data for UI development and screenshots |
| Backend | `backend` | Connects to the real Gateway API |

```bash
# Development with mock data
npm run dev

# Development with real backend
VITE_DATA_MODE=backend npm run dev
```

!!! warning "Mock data limitations"
    Mock data is only for UI development and documentation screenshots. It must not be treated as real resource state. Always use backend mode when validating clusters, nodes, Jobs, storage, or capacity.

## Testing

### Running Tests

```bash
# Run all tests
make test-go

# Run specific package tests
go test ./apps/rlark/pkg/... -v
go test ./apps/rlark-gateway/... ./apps/rlarkadm/... -v

# Run a single test
go test ./apps/rlark/pkg/... -run TestName -v

# Run with race detection
go test -race ./apps/rlark/pkg/...
```

### API-server tests (envtest)

`make -C apps/rlark setup-envtest` installs the pinned `setup-envtest` tool
(`release-0.24`) and downloads Kubernetes **1.34.1** binaries into
`apps/rlark/bin`. `make -C apps/rlark test-envtest` then runs tests without
`-short`, using installed assets without a second network lookup. This does not
install resources in your existing cluster.

Downloads are direct by default. A conventional network proxy can be configured
with `HTTPS_PROXY`. Alternatively, explicitly opt into a trusted GitHub
URL-prefix proxy (the proxy must support both GitHub raw and release URLs):

```bash
make -C apps/rlark setup-envtest ENVTEST_GH_PROXY=https://your-proxy.example
make -C apps/rlark test-envtest ENVTEST_GH_PROXY=https://your-proxy.example
```

`ENVTEST_GH_PROXY` is empty by default; no public proxy is built in and failure
never silently falls back to another origin. The wrapper prefixes both the index
and its release download URLs, retaining TLS and the tool's checksum verification.
The prefix must use HTTPS without credentials, query or fragment. The temporary
rewritten index is served only on loopback and removed when the wrapper exits;
cached assets need no proxy contact. This option does not proxy `go install`
(configure Go/network tooling separately if that download fails).
The proxied asset setup has a five-minute deadline (index requests: 60 seconds);
failure returns an error and can be retried without changing the default route.

Only use a proxy you trust: it sees the requested URLs and supplies both the index
checksums and archives. Checksums detect corruption, not malicious replacement of
both by the proxy. Do not disable TLS or checksum verification to bypass download
errors. You may instead supply independently downloaded binaries through
`KUBEBUILDER_ASSETS` when invoking focused `go test` commands.

### Linting

```bash
# Go linting
make lint-go

# Frontend linting
make lint-web

# All linting
make lint
```

## Debugging

### Structured Logging

All components emit structured JSON through the shared logger in `apps/rlark/pkg/log` (zap/zapr). Each process records its `component` once at startup. Increase verbosity with `LOG_LEVEL` (for example `LOG_LEVEL=debug`); `rlarkadm` also accepts `--log-level`.

The shared logger masks credential-bearing fields before encoding. A field whose key identifies a password, token, secret, API key, credential, authorization header, or cookie is written as `[REDACTED]`, including the same keys inside reflected maps and structs. The masking is key-based: never interpolate a secret into `msg` or into the value of an ordinary field.

The canonical field names for resources, errors, requests, and durations are defined in [Design Principles](design-principles.md) §17.1. Use those names instead of component-local synonyms.

### Kubernetes Events

Controller-manager and agent emit Kubernetes events for reconciliation. Check events:

```bash
kubectl get events --sort-by='.lastTimestamp'
```

### CR Status Transitions

Monitor CR status transitions to trace reconciliation flow:

```bash
kubectl get job <name> -o yaml | grep -A20 status
kubectl get task <name> -o yaml | grep -A20 status
```

### Common Issues

| Issue | Check |
|-------|-------|
| Agent not connecting | Verify TLS certificates, server address, and network connectivity |
| Tasks not created | Check controller-manager logs, verify Job namespace matches Node namespace |
| Cross-cluster network fails | Verify Domain CRD, NodeServer socket, and SSH tunnel configuration |
| UI shows no data | Confirm `VITE_DATA_MODE=backend` and Gateway is accessible |
| Database connection errors | Verify `db-config.yaml` credentials and PostgreSQL is running |

### Frontend Debugging

Language, theme, and sidebar state are stored in the browser. Lists and details use stable URLs for refresh, sharing, and back navigation.

```bash
# Clear browser state
localStorage.clear()
```

## Keeping Generated Code in Sync

After changing CRD types, regenerate the CRD manifests, Go clients, schema
reference, frontend TypeScript models, and the CRD copies bundled in the Helm
chart:

```bash
# Regenerate all CRD-derived artifacts
make generate

# Regenerate typed clients, informers, and listers
make -C api generate-clients
```

Always test user-facing changes in both the API and Web UI.

When registering a new resource kind, also update `expectedKinds` in
`apps/rlark-ui/scripts/generate-crd-models.mjs`. The generator checks this list
against its output; UniversalPod is included even though its runtime execution
is not implemented. Commit the generated frontend models and chart CRD copy
alongside the API artifacts.

`make verify-generated` runs the same generators and fails when the committed
CRD manifests, deepcopy functions, typed Go clients, frontend TypeScript models,
`apps/rlark/docs/reference/crd.md`, or the CRD copies bundled in
`charts/rlark-control-plane/files/crds` differ from the regenerated output, or
when generation produces untracked files.
CI runs it on every change, so run it locally before pushing API changes.

Frontend models are generated from the checked-in manifests in
`api/config/crd/bases` into `apps/rlark-ui/src/generated/rlark`. The generated
files are committed and must not be edited manually. Frontend code should import
CRD interfaces through `apps/rlark-ui/src/generated/rlark-types.ts`; keep page and
domain view models separate from these wire types. The generator follows the CRD
OpenAPI schema as emitted by `controller-gen`, including expanded Kubernetes
types such as `PodTemplateSpec`, `IntOrString`, and resource quantities.

The generator and its runtime packages are pinned in
`apps/rlark-ui/package.json` and require Node.js 22. The repository wrapper calls
the generator API directly and reads CRD files in sorted order:

```bash
npm ci --prefix apps/rlark-ui
npm run generate:crd-models --prefix apps/rlark-ui
```

### CRD generators and the pinned toolchain

`controller-gen` is pinned by `CONTROLLER_TOOLS_VERSION` in `api/Makefile` and
installed into the gitignored, repository-local `api/bin` under a
version-stamped file name. The client generators invoked by
`api/hack/generate-clients.sh` are pinned by `KUBE_CODEGEN_TAG` in that script
and installed into the same directory. Scripts that need the generator directly
run `make -C api controller-gen` to install it and
`make -s -C api print-controller-gen` to resolve its path.

Do not point `CONTROLLER_GEN` at a generator in a shared `GOPATH/bin`. That
directory is shared across jobs and projects in CI, so a file named
`controller-gen` there may be stale or not even executable while make still
treats the install as done and skips it, which fails mid-generation with exit
code 127. The install rule runs `controller-gen --version` after installing, so
an unusable binary fails at install time instead.

Bumping `CONTROLLER_TOOLS_VERSION` is a deliberate change: the version is
recorded in the header of every generated CRD manifest, so regenerate all
artifacts and commit them together with the pin.

### Protobuf stubs and the pinned toolchain

The gRPC stubs under `sdks/embodied-runtime-go/gen`, `sdks/embodied-runtime-python/embodied_runtime/gen`, and `sdks/execution-go/gen` are checked in, and every generated file records the generator version in its header. Generating with a different `protoc`, `protoc-gen-go`, `protoc-gen-go-grpc`, or `grpcio-tools` rewrites all of them, so the whole repository uses one pinned toolchain:

- `proto/toolchain.mk` is the single source of truth for `protoc`, `protoc-gen-go`, `protoc-gen-go-grpc`, and `buf`. Both proto trees (`proto/embodied-runtime` and `proto/execution`) include it.
- `sdks/embodied-runtime-python/requirements-dev.txt` pins `grpcio-tools` for the Python stubs.

Do not generate with whatever `protoc` happens to be on `PATH`. Install the pinned release into the gitignored `proto/bin` directory first; the Go plugins and `buf` are installed there automatically, with version-stamped file names:

```bash
# Download the pinned protoc release into proto/bin
make protoc-install

# Regenerate every stub tree
make proto

# Fail if the checked-in stubs do not match the .proto sources
make verify-proto-generated
```

`make proto` runs `protoc-check` first and fails when the resolved `protoc` does not report the pinned version, so a mismatched system install can never silently rewrite the stubs. `proto/bin/protoc` takes precedence over `PATH` once it exists.

If `python3` is not the interpreter that has the pinned `grpcio-tools` installed, point the Python generator at the right one instead of installing the pin globally:

```bash
python3 -m venv /tmp/rlark-protogen
/tmp/rlark-protogen/bin/pip install --requirement sdks/embodied-runtime-python/requirements-dev.txt
make proto PYTHON=/tmp/rlark-protogen/bin/python
```

!!! warning "For coding agents"
    Never regenerate protobuf stubs with an unpinned `protoc`, and never relax the pins in `proto/toolchain.mk` to match a locally installed version. Run `make protoc-install` to place the pinned release in the repository-local `proto/bin` directory, and use `PYTHON=<interpreter>` for the Python generator when needed. A diff that rewrites every generated file is a toolchain mismatch, not a real change. Bumping a pin is a deliberate change that must regenerate all stub trees in the same commit.

## IDE Setup

Recommended VS Code extensions:

- Go
- ESLint
- Prettier
- YAML
