# Changelog

All notable changes to RLark will be documented in this file.

This file is maintained by hand. The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.1.2] - 2026-12-31

RLark adds tenant-scoped workspaces, accounts and resource allocation. Operators upgrading from
0.1.1 should prepare the databases and node assignments before resuming tenant workloads.

### Added

- **Tenant administration.** Operators can create tenants, assign and reclaim nodes, and manage membership.
  Members can manage their account, password and personal SSH keys in the console.
- **Tenant networking and scheduling.** The controller can provision a default network domain for each
  tenant. Job placement uses the tenant’s assigned nodes when allocation-based scheduling is enabled.
- **Direct cluster access (preview).** A configured Gateway can reach Pod logs and WebTerminal directly
  on selected Kubernetes clusters. Relay remains the default.
- **Linux node execution (preview).** An explicitly bound UniversalPod task can run on an opted-in
  local Docker node. Kubernetes workload execution also remains in preview. Raw workload execution is planned.

### Fixed

- Improve job phase recovery and allow archived jobs to restart. Cloning a job uses the new submitter’s identity.
- Improve node allocation feedback and recovery of tenant resource ownership during upgrades.

### Upgrading from 0.1.1

1. Back up the existing databases, management resources and relevant Secrets. Preserve the core database
   name and endpoint. Configure the Gateway database and provision the scheduling reader and domain writer
   roles before enabling tenant node allocation or automatic domains.
2. Reserve non-overlapping platform and tenant network ranges. Check workloads and persistent volumes
   that use shared namespaces before moving them.
3. Upgrade cluster and node Agents first. Then upgrade Controller Manager, Gateway and the UI, and verify
   tenant node assignments and workload placement before resuming submissions.

See the [upgrade guide](https://github.com/RLinf/RLark/blob/v0.1.2/apps/rlark/docs/admin-guide/upgrade.md)
for configuration, rollout order and rollback, and the
[capability matrix](https://github.com/RLinf/RLark/blob/v0.1.2/apps/rlark/docs/overview/capabilities.md)
for supported runtime features.

### Installation

The release provides four binary archives. Each contains `server`, `controller-manager`, `gateway`,
`agent`, `network-sidecar`, `rlarkadm` and `rlark-tools`.

| Platform | Archive |
| --- | --- |
| Linux x86_64 | `rlark_linux_amd64.tar.gz` |
| Linux arm64 | `rlark_linux_arm64.tar.gz` |
| macOS x86_64 | `rlark_darwin_amd64.tar.gz` |
| macOS Apple silicon | `rlark_darwin_arm64.tar.gz` |

Download `checksums.txt` alongside the archives. Verify the complete set with
`sha256sum -c checksums.txt` on Linux or `shasum -a 256 -c checksums.txt` on macOS.

The release workflow publishes these images for `linux/amd64` and `linux/arm64`.

```text
ghcr.io/rlinf/rlark:v0.1.2
ghcr.io/rlinf/rlark-gateway:v0.1.2
ghcr.io/rlinf/rlarkadm:v0.1.2
ghcr.io/rlinf/rlark-ui:v0.1.2
ghcr.io/rlinf/embodied-runtime:v0.1.2
```

The control-plane and data-plane Helm charts are version `0.1.2` and are available in the
[tagged source tree](https://github.com/RLinf/RLark/tree/v0.1.2/charts).

## [0.1.1] - 2026-12-15

Maintenance release. Adds node-bound execution and shared execution control to the data plane, introduces a
Domain-dedicated CA, and separates the Gateway and administration applications into their own modules and
container images. Deployments built from the 0.1.0 single `rlark` image must switch to the per-component image
coordinates described under Installation.

### Added

- **Shared execution control and node-bound Pods** — Tasks now compile into node-bound `UniversalPod` objects
  reconciled by a shared execution control layer, replacing per-workload ad-hoc placement.
- **Batch Jobs** — a Job can run as a one-shot batch workload in addition to a long-running service; on
  Kubernetes versions without native sidecar support the runtime sends `SIGTERM` to batch containers instead
  of relying on init-container ordering.
- **Domain-dedicated CA** — a Domain can carry its own certificate authority with emergency revocation and
  normalized certificate usage.
- **Node labels and annotations management** — node metadata is managed in explicit layers, and Docker and Raw
  node services can attach through the same path.
- **Internal observability** — additional control-plane and agent instrumentation.

### Changed

- **Modular application split** — `rlark-gateway` and `rlarkadm` are now independent Go modules with their own
  `Dockerfile` and image. The `rlark` image is core-only and no longer contains the `gateway` or `rlarkadm`
  binaries. The Helm charts default `images.gateway` to `rlark-gateway`; the administration image is supplied
  per upgrade through the `image` field of an `UpgradeJob`.
- **Release matrix** — the release workflow publishes five images instead of three:
  `rlark`, `rlark-gateway`, `rlarkadm`, `rlark-ui`, and `embodied-runtime`. Binary archives still carry all
  seven binaries.
- **Chart versions** — `rlark-control-plane` and `rlark-data-plane` are `0.1.1`, `appVersion` `0.1.1`.

### Fixed

- Cluster name validation now rejects invalid names at creation time.
- Domain reconciliation respects ownership and boundary rules instead of mutating foreign resources.
- NodeServer publishes its socket through the expected path.
- Controller manager liveness and management endpoint behavior.
- Image pull progress no longer emits idle or repeated noise.
- FUSE mounts accept the `allow-other` option.
- `rlarkadm` DaemonSet no longer emits duplicate environment variables.
- Placement errors are surfaced with CRD validation instead of being silently ignored.
- Long Domain names no longer produce invalid label values.
- Chart-rendered server address is correct for in-cluster access.
- Pod log endpoints no longer apply a tenant check ahead of tenant support.

### Known limitations and supported scope

- **The API is pre-1.0.** `rlinf.io/v1alpha1` may change incompatibly in any release before 1.0, including
  field removals and changed status or condition semantics. Pin versions and review this file before
  upgrading.
- The Kubernetes workload runtime is preview maturity. Docker and Raw workload runtimes remain unimplemented;
  node services for those types are reachable but no workload path uses them.
- `--node-startup=managed` is not implemented.

### Installation

#### Binary archives

Each archive contains the seven `rlark` binaries: `server`, `controller-manager`, `gateway`, `agent`,
`network-sidecar`, `rlarkadm`, and `rlark-tools`.

| Archive                        | Platform      |
| ------------------------------ | ------------- |
| `rlark_linux_amd64.tar.gz`     | Linux x86_64  |
| `rlark_linux_arm64.tar.gz`     | Linux arm64   |
| `rlark_darwin_amd64.tar.gz`    | macOS x86_64  |
| `rlark_darwin_arm64.tar.gz`    | macOS arm64   |

#### Verifying downloads

The release includes a `checksums.txt` file. Download it next to the archives and verify them:

```bash
# Linux
sha256sum -c checksums.txt

# macOS
shasum -a 256 -c checksums.txt
```

#### Container images

```text
ghcr.io/rlinf/rlark:v0.1.1
ghcr.io/rlinf/rlark-gateway:v0.1.1
ghcr.io/rlinf/rlarkadm:v0.1.1
ghcr.io/rlinf/rlark-ui:v0.1.1
ghcr.io/rlinf/embodied-runtime:v0.1.0
```

Each image manifest includes `linux/amd64` and `linux/arm64`. `embodied-runtime` follows its own version line
and is not re-released with each `rlark` version.

#### Upgrading from 0.1.0

The `rlark` image no longer contains the `gateway` or `rlarkadm` binaries. Set the gateway and UI images
explicitly instead of relying on a single image:

```yaml
images:
  gateway: ghcr.io/rlinf/rlark-gateway:v0.1.1
  controllerManager: ghcr.io/rlinf/rlark:v0.1.1
  server: ghcr.io/rlinf/rlark:v0.1.1
  ui: ghcr.io/rlinf/rlark-ui:v0.1.1
```

An `UpgradeJob` runs `rlark-upgrade` from the `rlarkadm` image; set its `image` field to
`ghcr.io/rlinf/rlarkadm:v0.1.1`.

#### Not included in this release

- No separately published Helm chart artifact. Use `rlarkadm` with a deploy config, or the example manifests
  under `apps/rlark/docs/examples/`.
- No standalone binary archive for embodied-runtime. Consume it through the
  `ghcr.io/rlinf/embodied-runtime:v0.1.0` container image.

## [0.1.0] - 2026-11-25

First public release of RLark, a cross-cluster embodied intelligence cloud-native platform. RLark spans
cloud GPU training, cross-cluster collaboration, and edge device deployment through a single
Kubernetes-compatible management API.

### Added

#### Control plane

- **Server** — central hub for the control plane. Serves an HTTPS API, terminates data-plane Agent tunnels
  over WebSocket (remotedialer) and acts as a reverse proxy to Agent-local services, runs an SSH server with
  two-phase user authentication and `direct-tcpip` channel forwarding, proxies Kubernetes API requests to
  data-plane clusters through Agent tunnels, manages X.509 and SSH certificate issuance and revocation for
  certificate roles such as `agent`, `domain`, and `ssh-guest`, and maintains an Informer-backed in-memory
  Pod cache for SSH Pod lookup. Server-to-Server peer interconnection is included.
- **Gateway** — user-facing REST API gateway. Exposes CRD create/read/update/patch/delete operations under
  `/api/v1/rlinf.io/v1alpha1/{resource}`, together with endpoints including agent certificate issuance, SSH
  user key management, storage and cluster endpoints, Job/Pod log retrieval and streaming, and Prometheus
  metrics middleware.
- **Controller Manager** — runs the control-plane reconcilers, including Job (splits a Job into Tasks and
  drives the `Pending → Running → Succeeded/Failed` state machine), Task, Node, Domain (allocates virtual IP
  subnets and signs DomainPeer certificates), Workflow, and Cluster, together with cross-namespace
  replication, archive, and optional persistence synchronization. Leader election is supported.
- **Web UI** — React + TypeScript + Vite management interface for Domains, Nodes, Jobs, Tasks, Workflows,
  storage, and log viewing. Shipped as an Nginx image that serves the static bundle and proxies `/api/`
  to Gateway.

#### Data plane Agent

A single `agent` binary whose role is selected with `--mode`:

- **`cluster` mode** — reconciles control-plane Tasks into local Kubernetes workloads (Deployment and
  StatefulSet carriers are selected by the Task's workload declaration; DaemonSet delivery is used for
  Addon/delivery resources), with finalizer-protected, UID-fenced, idempotent apply/delete planning and
  recovery of claimed workloads across restarts. Synchronizes Addon and delivery resources, and pushes
  observed Pod, workload, and Node state (addresses, capacity, GPU count) back to the management plane.
- **`node` mode** — runs NodeServer for cross-cluster Pod traffic routing, node-level network support,
  image pre-pull into the node container runtime with event reporting, and health and metrics endpoints.

#### Cross-cluster Pod networking

- A privileged **network sidecar**, injected as a restartable init container into the Pod template authorized
  by the selected Workload Adapter, creates a TUN device and a gVisor netstack to intercept Pod outbound
  traffic, and exposes an inbound proxy listener on port `5700`. When
  `KUBERNETES_SUPPORT_SIDECAR_FEATURE` is `false`, restartable init containers are lowered to regular
  containers. Missing trusted image configuration or conflicting container/volume declarations fail closed
  before any runtime effect.
- **NodeServer** makes routing decisions from Domain and DomainPeer information: same-cluster targets use a
  direct TCP connection to the target Pod's sidecar proxy; cross-cluster targets are relayed through a
  multiplexed SSH connection to the control-plane Server and on to the target Agent's NodeServer.
- **SSH dialer manager** with one shared multiplexed transport per Domain, least-loaded channel placement,
  bounded handshakes, exponential reconnect backoff (1s → 30s), keepalive-aware draining, generation-based
  transport invalidation on credential or endpoint change, and background GC of idle connections.

#### Core API resources

Kubernetes-compatible management API in group/version `rlinf.io/v1alpha1`, with generated typed clients
(`api/kubeclients`) and CRD manifests. The main resources include **Addon**, **Cluster**, **Domain**,
**DomainPeer**, **Job**, **Node**, **Pod**, **Task**, and **Workflow**. This list is not the complete set of
registered types; treat `api/rlark.io/v1alpha1/groupversion_info.go` as the authoritative registered type
list.

#### embodied-runtime

- Node-level **Device Plugin** that registers the `rlinf.io/device` extended resource with kubelet, detects
  node-local robot and camera hardware, and injects Unix sockets and CLI binaries into Task Pods on Allocate.
- **Mutating webhook** that injects a `devinit` init container into Pods requesting `rlinf.io/device`, with
  CA and serving certificate management.
- **ros-controller** (ROS 1 `roscore` + `roslaunch`), **ros2-controller**, and **camera-controller**
  (V4L2 / RTSP / RealSense with ffmpeg transcoding), each exposing a gRPC API over a Unix socket and able to
  run as a local subprocess, a dedicated Pod, or stay disabled.
- **`rosctr`** and **`camctr`** CLI tools mounted into Task Pods for direct robot and camera control.

#### SDKs and protocol definitions

- **Go SDK** (`sdks/embodied-runtime-go`) — generated gRPC stubs for the embodied-runtime services.
- **Python SDK** (`sdks/embodied-runtime-python`) — `RobotClient` and `CameraClient` over the generated
  gRPC stubs.
- **Go execution SDK** (`sdks/execution-go`) — generated stubs for the versioned Runtime Provider and
  Workload Adapter contracts.
- Protobuf definitions under `proto/` with a pinned generator toolchain so checked-in stubs stay reproducible.

#### Deployment tooling

- **`rlarkadm`** installs and removes the control plane and the data plane from a declarative deploy config:

  ```bash
  rlarkadm install -f apps/rlark/docs/examples/deploy-control-plane.yaml
  rlarkadm install -f apps/rlark/docs/examples/deploy-data-plane.yaml
  rlarkadm uninstall -f <deploy-config>
  ```

- A quickstart script (`apps/rlark/docs/examples/quickstart.sh`) brings up a Docker Compose control plane,
  two kind data-plane clusters, and a cross-cluster network check.

#### Documentation

- English and Chinese documentation covering overview, core concepts, technical architecture, quickstart,
  deployment, user and admin guides, developer guide, storage API, and generated CRD API reference.

### Known limitations and supported scope

Please read this section before planning a production deployment. Capabilities not listed here as available
must not be assumed to be supported.

- **The Kubernetes workload runtime is at preview maturity.** It is the only implemented production workload
  path. Treat its lifecycle, failure, and recovery semantics as subject to change and validate them against
  your own workloads.
- **The Docker and Raw workload runtimes are not implemented.** An `--agent-type` flag that names the
  Kubernetes, Docker, and Raw types, a deliberately unconstrained `Task.spec.runtime.kind` string, and
  deployment scaffolding all exist, but no Docker or Raw runtime path is implemented. Do not infer support
  from the presence of a type, a flag, or a deployment option. The Agent rejects unknown or unsupported
  runtime kinds before producing any external effect.
- **Versioned Runtime Provider and Workload Adapter gRPC contracts are not a supported extension point
  yet.** They exist for future external implementations, but the default Task controller does not select
  remote implementations; only the in-process Kubernetes implementation is used.
- **Agent modes.** `--mode` selects the `cluster` or the `node` role. There is no `managed` mode.
- **`pvcStorageMap` and `pvcSizeGbMap` are not part of the canonical Task schema.** For Kubernetes Tasks, use
  the Pod template together with Kubernetes-native volume APIs such as
  `ephemeral.volumeClaimTemplate`. Resources that depend on those removed fields must be replaced during a
  breaking upgrade; they must not be used in new APIs or new examples.
- **The cross-cluster SSH relay exists to avoid requiring direct inbound reachability between data-plane
  clusters.** It is not a general-purpose NAT traversal mechanism, and it must not be assumed to be available
  for every runtime or every workload.
- **Domain is a logical grouping and addressing boundary.** Pods in the same Domain share a virtual address
  space and a cross-cluster forwarding scope. A Domain does not by itself constitute a complete security
  isolation boundary, and it does not isolate the underlying clusters, nodes, runtimes, storage, or ordinary
  Kubernetes networking. Use your infrastructure's network policies and security controls where isolation is
  required.
- **Authorization and tenancy are incomplete.** Per-Pod authorization for the `ssh-guest` certificate role is
  not implemented, and Gateway-side certificate revocation for the `admin` role is not implemented. More
  complete account, role, and permission management is planned.
- **The API is pre-1.0.** `rlinf.io/v1alpha1` may change incompatibly in any release before 1.0, including
  field removals and changed status or condition semantics. Pin versions and review this file before
  upgrading.

### Installation

#### Binary archives

Each archive contains the seven `rlark` binaries: `server`, `controller-manager`, `gateway`, `agent`,
`network-sidecar`, `rlarkadm`, and `rlark-tools`.

| Archive                        | Platform      |
| ------------------------------ | ------------- |
| `rlark_linux_amd64.tar.gz`     | Linux x86_64  |
| `rlark_linux_arm64.tar.gz`     | Linux arm64   |
| `rlark_darwin_amd64.tar.gz`    | macOS x86_64  |
| `rlark_darwin_arm64.tar.gz`    | macOS arm64   |

#### Verifying downloads

The release includes a `checksums.txt` file. Download it next to the archives and verify them:

```bash
# Linux
sha256sum -c checksums.txt

# macOS
shasum -a 256 -c checksums.txt
```

#### Container images

```text
ghcr.io/rlinf/rlark:v0.1.0
ghcr.io/rlinf/rlark-ui:v0.1.0
ghcr.io/rlinf/embodied-runtime:v0.1.0
```

Each image manifest includes `linux/amd64` and `linux/arm64`.

#### Not included in this release

- No separately published Helm chart artifact. Use `rlarkadm` with a deploy config, or the example manifests
  under `apps/rlark/docs/examples/`.
- No standalone binary archive for embodied-runtime. Consume it through the
  `ghcr.io/rlinf/embodied-runtime:v0.1.0` container image.
