# Cluster health reconciliation

## Scope

The Cluster controller reconciles namespace membership, aggregate health and
durable lifecycle intent. Management topology comes from `spec.managementMode`,
not Node runtime or heartbeat absence. Public field semantics live in the
[CRD reference](../../../docs/reference/crd.md); console usage is documented in
[Clusters and Nodes](../../../docs/user-guide/clusters-nodes.md).

## Package map

| Files | Responsibility |
| --- | --- |
| `cluster_controller.go` | Unified-management observation, lifecycle and watches |
| `node_only.go` | Independent-node session and management-health aggregation |
| `node_only_test.go` | Mixed-runtime, ownership, expiry and recovery tests |

## Interactions and contracts

Only Nodes in the authoritative `spec.agentNamespace` contribute to counts.
Duplicate active Cluster claims report an ownership conflict. Legacy omitted
management mode means `ClusterAgent`; the controller never converts mode from
runtime evidence. Unified management observes the Cluster Agent heartbeat and
Worker readiness. NodeOnly needs no Cluster Agent or fabricated heartbeat.

## Key mechanisms

NodeOnly aggregates session Leases and service reports independently of execution.
A healthy service must have the same logical tenant, a matching Cluster owner UID,
a Lease owned by the current Node UID, and a nonempty holder matching the Node's
publication fence. Deleted resources and future renewal timestamps cannot prove
connectivity. Service reports must match the current session and have Server
receipt time at most 30 seconds old, not in the future.

Connected services lacking a fresh healthy report are degraded. All / some / no
healthy services yield Online / Downgraded / Offline; zero registered Nodes yields
`NoNodesRegistered`, not healthy. Cordoned and Delisted take phase precedence.
`AccessReady` expresses management access; `Ready=False` and `readyNodes=0` do not
grant workload placement. Cluster Agent connectivity is Unknown with reason
`ClusterAgentNotApplicable`. Job placement separately excludes NodeOnly even if
status is stale or directly written to Online.

Direct API drain intent is validated as unsupported without mutating Tasks;
removal restores `Validated` for the current generation. NodeOnly does not run
the Kubernetes workload drain/recovery path.

## Failure and recovery

Node, Task and heartbeat watches trigger current-state reconciliation. Node
heartbeat watches target NodeOnly scopes, and a 10-second periodic retry repairs
expiry and lost events. Status uses optimistic-lock merge patches, preserving
error chains on failed reads and writes. A repeat pass repairs deleted members,
expired reports and mode changes without depending on another controller running
first. Ownership conflicts clear aggregate health rather than retaining success.

## Dependency direction

This package reads typed management resources and shared heartbeat/condition
primitives. It does not call Docker, supervise Agents or execute workloads.
Session admission is owned by [Server](../../server/README.md).

## Adding or changing an implementation

From `apps/rlark`, run
`go test -short ./pkg/controllermanager/cluster ./pkg/controllermanager/job`,
the same packages with `-race`, and Cluster envtest
tests without `-short` when assets are available. Cover empty scopes, mixed
runtimes, ownership and session replacement, future/stale observations, duplicate
events, write conflicts and validation recovery.
