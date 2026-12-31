# Agent Startup and Role Supervision

This directory contains the data-plane Agent entry point: typed startup configuration, role construction, tunnel supervision, and the local HTTP surface. The design contract that this implementation serves is documented in [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../docs/developer-guide/runtime-provider.md).

## Scope

The Agent resolves environment, file, and CLI inputs once into typed configuration, then builds the roles that the selected mode requires. It does not support hot Runtime switching or a Raw Driver. Docker node execution requires explicit preview opt-in.

Canonical `kubernetes` maps to the existing `Kubernetes` AgentType, Provider kind, and claimant scope. Persistent Runtime selectors are never lowercased. `cluster`+`external` and `cluster`+`embedded` build the same single Kubernetes Task assembly with injected trusted execution options. `node`-only has no Task assembly or assignment controller; embedded node services run independently of cluster leadership under a shared cancel/join boundary.

## Package map

| File / package | Responsibility | Must not do |
| --- | --- | --- |
| `config.go`, `config_load.go` | Resolve CLI, file, and environment inputs into one typed startup configuration | Re-read inputs per reconcile or treat enum recognition as capability |
| `startup.go` | Sequence local preflight, bootstrap registration, management preflight, and role Build/Setup | Start workers before every business role finishes Build/Setup |
| `agent.go`, `cluster_agent.go`, `node_agent.go` | Construct the role set for the selected mode | Gate one role on another role's leadership state |
| `tunnel.go` | Supervise the Server WebSocket/remotedialer tunnels | Rely on `Serve` observing context cancellation |
| `supervisor.go` | Cancel and join role supervisors on fatal errors | Replay cleanup commands or relinquish persistent workload ownership on exit |
| `local_http.go` | Serve node-local health and metrics endpoints | Serve as an authentication or authorization boundary |

## Interactions and contracts

### Startup field consumption

Each startup input group has exactly one consumer boundary:

| Input group | Current consumer / boundary |
| --- | --- |
| mode, node-startup, agent-type | Agent supervision and role selection; explicit typed mapping preserves eligibility/claimant Kind |
| Server endpoint, TLS credentials/trust | Common Server client, management API and role-specific tunnels; certificate namespace supplies management scope, not kube-namespace or node name |
| kubeconfig/master/in-cluster, QPS/burst/timeout | Shared local Kubernetes client configuration; cluster direct/cache clients and proxy, node event/pre-pull reads |
| image, tensorboard-image, sidecar-containers | Cluster's single typed Task assembly input; frozen at startup, never read from Task or per-reconcile environment. `--sidecar-containers` is resolved once into a typed capability, so the automatic mode queries the data-plane API Server version a single time instead of per reconcile |
| controller workers, Task resync, Pod sweep/TTL | Cluster controllers; historical shared flags are accepted but unused in node-only mode |
| node-name, NodeServer socket/drain, SSH/direct routes, kubelet directory | Node/embedded local services; the configured name is not authentication evidence |
| image-pull-enabled, containerd socket/namespace | Node/embedded pre-puller; does not enable a Docker workload Driver |
| metrics bind addresses | Cluster manager or standalone node; embedded node uses its separate address |
| leader-election, key, participant ID | Parsed configuration only. The current Agent manager wiring does not consume it and no election behavior is implemented; installer output is not proof of active election |

Embedded mode uses one local API and one certificate-derived scope for both roles. It retains the existing shared coordination behavior and does not establish a multi-node owner/fencing protocol.

## Key mechanisms

### Docker/Raw node-service composition

Linux Docker/Raw `node` mode builds the independent node-service loop instead of
Kubernetes roles, clients, NodeServer or workload assembly. Runtime selection does
not select Cluster topology: credentials must enroll into explicit `NodeOnly`.
The authenticated enrollment and publication contract is owned by
[Server](../server/README.md); operator setup is in
[node service access](../../docs/admin-guide/node-service-access.md).

With `--docker-execution-enabled=true`, `universalpod_execution.go` assembles
scoped Server access, the shared node Runner and local Docker Driver. This is not
a Task compiler or Assignment controller. The serial execution worker is
cancelled and joined before session replacement/release; Engine latency does
not share the heartbeat loop. The ownership token is persisted under the locked
private node state directory. See [node execution contracts](../execution/node/README.md).

`node_service.go` observes service health, applies labels/annotations and optionally probes
Docker's explicitly configured Unix socket with bounded read-only version calls.
Backend reachability does not imply execution. Management requests have a
five-second timeout. Successful passes wait a jittered 8–12 seconds; transient
session/request conflicts use exponential jittered backoff capped at 30 seconds,
reset on success. Permission denial and revoked/expired credentials stop the
process. Graceful shutdown releases only its own session; health-listener failure
terminates the process. The local listener exposes only `/livez`, `/readyz` and
`/metrics`, not drain, pprof or a Kubernetes proxy; it is not an auth boundary.

Private label/annotation state uses fsync and atomic rename, with a process flock protecting
the directory. The directory must be owned by the Agent's OS user with mode 0700;
lock/state files must be owned single-link regular files with mode 0600. Symlinks,
FIFOs and hard links are rejected. Reads/writes are bounded to 64 KiB; invalid or
excessive intent leaves prior metadata unchanged. Corrupt or foreign-identity state
blocks application rather than being overwritten. Recovery requires an operator
to investigate and explicitly move incompatible state aside. Labels do not alter
business containers or processes. No Docker/Raw workload Driver is constructed.

Annotation state is stored independently in `node-annotations.json`, bound to
version, Cluster ID, Tenant ID, Node ID and management Node UID. The same directory
lock and private-file reader protect both state files; neither update rewrites
the other file. Invalid annotation intent preserves the last observed map; failed
reads report no observation rather than an empty map. Successful release persists
an empty map. The shared annotation validator bounds the JSON map to 32 KiB,
leaving room for state identity within the 64 KiB file budget. Values may contain
structured text and newlines; they are never applied to Docker containers or
host processes. The node-service JSON channel is bounded to 256 KiB per request
or decoded response so combined intent and feedback have room. Application
feedback uses the desired generation and revision; values are not logged.

### Startup sequence

`startup.go` separates local preflight, bootstrap registration, and management preflight:

1. Local reads run before any connection is opened.
2. `runWithRegistration` supervises the first role tunnel and waits for a successful WebSocket upgrade. The Server registers the namespace, ServiceAccount, and RBAC before upgrading.
3. Management reads then retry propagation-related denial, missing-resource, and API-unavailability errors under a deadline.
4. `buildRoles` constructs the roles.

Local checks, registration waiting, and management checks each have a 30-second deadline. All business roles finish Build and Setup before workers start, and the bootstrap tunnel stays supervised for the whole execution.

Cluster Build installs controllers without starting managers. Node Build prepares scoped informer dependencies without starting watches or opening a runtime connection; Run registers handlers and synchronizes informers under another 30-second deadline.

### Ordinary Job container shutdown

The cluster role registers an independent local `pod-signal` controller only when
the resolved `NativeSidecarContainers` capability is false, configured for
`batch/v1 Job`. `SignalControllerConfig.Enabled` receives that decision; native
sidecar mode installs no signal controller. The same startup capability controls
Task lowering: `auto` discovers the API Server version, `disabled` forces lowering,
and the legacy `KUBERNETES_SUPPORT_SIDECAR_FEATURE=false` selects disabled only
while the mode remains auto. Explicit `enabled` overrides that legacy switch.
Existing ordinary-container Pods are not signalled while native mode is selected. It treats every non-main ordinary container as an auxiliary
that follows main; it does not coordinate independent work containers. Pod status
reporting does not gate this controller, and native init sidecars and persistent
StatefulSet/Deployment workloads are not signalled.

In `controllers/pod/signal.go`, target selection rejects Pods with incomplete RLark Task annotations before
any management query, and contains eligibility and container-state checks, separate
from workload/Task ownership verification. Owner reading and GVK/UID validation
reuse `ObservationProfile.OwningRoot` with `PartialObjectMetadata`; Pod, owner and management Task
identities must agree with the current Agent scope. The Task claim is checked
first; foreign Tasks are rejected without reading the local owner. Only non-deleting `Never` Pods
in private PID namespaces qualify. Main's current state must be terminated; only
running non-main containers declared in `spec.containers` are targets.

`controllers/pod/signal_exec.go` executes fixed `sh -c 'kill -TERM 1'` through
`pods/exec`, with a ten-second timeout and stderr captured without truncation. Images must provide
`sh` and `kill`; the Agent needs `pods/exec create`, local Pod/Job reads and
management Task reads. Each exec follows a fresh Pod UID/resourceVersion check; any update, including
unrelated metadata, defers remaining sends until a new pass revalidates the Pod.
Exec has no UID/resourceVersion precondition, so a residual race remains. Failed targets do
not prevent attempts on others; failed passes return only their aggregated error
for controller-runtime backoff, while error-free passes reobserve after two seconds. TERM handling and exit codes remain the programs'
responsibility: no automatic KILL, forced success or Pod/Job status mutation is
performed. Real low-version cluster completion still requires end-to-end validation.

### Cluster upgrade pull controller

The cluster role installs the `ClusterUpgradeJob` pull controller during Build, using the canonical API Runtime kind (`Kubernetes`) and the certificate-derived management scope. Management preflight includes this resource for `cluster`+`external` and `cluster`+`embedded`, but not for `node`-only. Server registration grants its read and status permissions before the bootstrap handshake succeeds. DeployConfig-based upgrades are a separate rollout mechanism and are not Agent startup-file reload or managed node composition.

## Failure and recovery

- Management preflight retries propagation-related denial, missing-resource, and API-unavailability errors under its deadline rather than failing on the first read.
- A preparation failure cancels and joins the bootstrap tunnel but does not roll back registration objects created during bootstrap.
- On a fatal role error the supervisor cancels and joins the role supervisors; exit does not replay cleanup commands or relinquish persistent workload ownership.
- Tunnel cancellation actively closes the WebSocket so that idle mux accepts and blocked transport I/O are interrupted. The per-connection cancellation worker is joined on every connection exit.

## Dependency direction

```text
CLI / file / environment inputs
        │
        ▼
 typed startup configuration ──► role construction (cluster / node / embedded)
        │                                   │
        ▼                                   ▼
 bootstrap tunnel supervision        Build ──► Setup ──► manager start
```

Startup configuration flows one way into role construction. Roles never read raw inputs again, and no role observes another role's leadership state.

## Adding or changing an implementation

Validate changes to this package from `apps/rlark`:

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/...
```
