# Distributed execution core

## Scope

Internal node-bound assignment/observation contracts, node reconciliation and an explicitly
started node Runner. No production Runtime, authentication, Docker or Raw implementation is registered.
Task claims, Status and finalizers remain owned by the existing Host.

## Interactions and contracts

Task UID/generation, assignment UID/version, store resourceVersion and backend instance UID are
distinct. A stopped target's matching absence confirms cleanup; disconnection is not absence.
The Store is trusted, CAS-based and copy-isolating, not a public node API. Production nodes
require scoped authenticated adapters. Authority checks do not provide remote backend fencing.
Backends must prove ownership, exclude concurrent local instances and recover lost replies.

The shared control boundary carries explicit Tenant ID, Cluster business ID and Cluster UID,
independently of Task namespace placement. Assignment keys hash an unambiguous tuple of that
scope, Runtime registration and typed candidate name. Node business ID and Node object UID
bind placement but are not part of the key: changing placement conflicts instead of creating
a second execution. These values come from trusted assembly/placement, not node payloads.

Node reconciliation depends on `NodeAccess`, not Store CRUD. It can list/get targets and publish
an observation with assignment UID, desired version and the read store CAS token; it cannot
create targets or modify desired state. See [node access shim](../nodeaccessshim/README.md).

## Key mechanisms

Reconciliation re-reads under a keyed lock, checks authority, observes, rechecks target version
before effects, observes again and publishes through CAS. Ensure must not restart completed
one-shot executions implicitly. Cleanup authorization remains independent from new-start rights.

Both backend observations are validated before use. Contradictory absence, missing or duplicate
instance UIDs and conflicting supplied assignment, Task, Runtime or parent identities fail the
pass without publication. Invalid initial observations prevent effects, including skipping
deletion based on absence. A backend may omit the control-plane identity envelope; the node
projects matching local instances into that envelope on a copied slice. This projection is not
ownership proof: the backend must independently prove local ownership. Backend timestamps do
not establish freshness; the receiving access adapter assigns receive time with its server
clock. The Node does not own a freshness clock.

## Failure and recovery

The optional Runner owns startup and periodic full scans, bounded workers and per-key queue
serialization. NodeAccess.List errors enqueue no partial snapshot. Per-pass results use shared
`reconcile.Result`/RetryDirective: conflicts and transient errors retry with bounded exponential
backoff and up to 20% positive jitter, asynchronous cleanup polls, and rejected/denied targets
wait for the next resync. Periodic scans may enqueue earlier than an outstanding backoff; there
is no event/watch dependency. Scan failures have separate bounded backoff. Scans and passes
receive configured context deadlines. ObservationPublished describes a published node pass,
not semantic workload success; Task status remains the Host/Adapter's responsibility.

NewRunner performs no I/O and starts no goroutines. Run owns its workers and shuts down/joins
them on cancellation; callers own Run's context and must wait for it. Concurrent Run on one
Runner is rejected. Its optional diagnostic callback must be concurrency-safe and prompt.
Deadlines and exit depend on dependencies honoring context; blocked external effects cannot
be forcibly canceled. Keyed lock waits cannot be interrupted; context is checked after
acquisition. No migration or offline rebuild is provided.
Multiple Node instances require external exclusion. Records retain tombstones without bounded
garbage collection. Completed cleanup evidence is durable, unlike health freshness.
Stopped intent is irreversible within an assignment UID. Confirmed cleanup alone does not
authorize another execution. A trusted explicit new-run operation may replace the UID only
after matching cleanup, with predecessor identity/CAS, a receipt and a newer Task generation;
node scope and Task ownership remain fixed. See [lifecycle operations](../sharedcontrolshim/README.md).
Backend observations carry a separate Terminal fact, not a Runtime phase inference. Node skips
Ensure when backend or persisted current-run evidence is terminal, and retains terminal
evidence across reconstruction. Terminal targets cannot be updated into another execution;
cleanup and an explicit operation are required. Backends still need durable completion evidence
for a crash before the node publishes terminal state. Terminal status is not absence.

Cleaned records may be compacted to identity-only manifests by trusted control operations.
Compacted tombstones retain key, Task/node identity, current UID/version, cleanup observation
and operation receipt. They are immutable except for an authorized successor operation.
Full key deletion and bounded tombstone-count garbage collection are not implemented: deleting
the key would remove the replay barrier. Missing records are not recoverable ownership proof.

The same scheduling shell accepts a WorkSource for control-side Task scans and classified
Host passes. It does not implement Task admission or status itself. A concrete control source
lives in sharedcontrolshim; core packages do not import it.
Persisted desired objects use the same capability validation as Provider writes; unsupported
ownership policies, update modes, units, owned fields and profiles fail record validation.
Record validation also checks that the manifest's namespaced identity agrees with its
control reference and candidate key, and that persisted instance UIDs are unique.

## Dependency direction

Core imports neutral runtime types and reconcile locks, never shims. See
[Provider shim](../sharedcontrolshim/README.md) and [storage shim](../kubernetesstoreshim/README.md).

## Adding or changing an implementation

From `apps/rlark`, run `go test -race ./pkg/agent/execution/...`. Cross-layer tests use real
Host/Coordinator and independent backend state; API CAS tests require envtest assets. These
tests do not establish production authentication, multihost recovery or Docker/Raw support.
