# Shared control Runtime shim

## Scope

Internal adaptation of existing Runtime Provider and exact inventory to persistent node-bound
control objects, not production Runtime registration or a Docker/Raw driver.

## Interactions and contracts

Each Provider is bound to a trusted Tenant/Cluster scope. Placement returns a complete scoped
Node identity including Node UID, not a display name. Cross-scope placement is denied. Keys
include the scope and Runtime registration; Get/Delete/instance queries check scope even when
given an exact reference. Cluster recreation uses another key space; Node recreation conflicts
with the old placement instead of inheriting its execution. Scope is not inferred from Task
namespace. See [distributed identities](../distributed/README.md).

Apply persists targets, not execution success. Delete persists a stopped target, not completed
cleanup. Inventory retains objects until matching absence confirms cleanup. Instance queries
fail atomically for unavailable, stale or mismatched observations.

Only canonical Task-incarnation ownership, DeleteOnTaskCleanup, exact inventory and in-place
updates are implemented. Shared fields, adoption, profiles and units are rejected. Placement
is explicit and immutable; no scheduling or migration. A stopped assignment cannot be restarted
through Apply, including after confirmed cleanup, with a different idempotency key or at a newer
Task generation. Cleanup evidence is not new-run authorization. Another Task UID cannot adopt
the tombstone. Deleting records would remove the replay barrier and is not supported recovery.

### Lifecycle operations and continuous control

`StartNewRun` is an internal trusted control operation, separate from Provider Apply and node
access. Callers authorize current Task intent before invoking it; no public endpoint or automatic
Host restart integration enables it. It requires an operation ID, exact predecessor UID and CAS
token, confirmed cleanup, newer Task generation and unchanged node placement. The successor UID,
target and operation receipt commit in one CAS update. Retrying the current receipt with the same
request returns its reference, including after it has stopped; this is acceptance, not running
success. Reuse with a different request conflicts. A late predecessor operation cannot act on
another successor. Only the current receipt is retained; there is no unbounded operation history.

Terminal execution evidence blocks target changes until cleanup; unchanged Apply remains
idempotent. Backend completion must be durable across crashes before observation publication.

`NewControlRunner` adapts the actual Host to the shared Runner, scanning explicitly supplied Task
namespaces and applying Host eligibility/claim/status contracts on fresh reads. Namespace selection
is not Tenant identity. With a node Runner, it supports continuous target dispatch, asynchronous
observation and finalizer cleanup without manual pass invocation or watch delivery. It does not
wire production Agent startup, implement scheduling or automatically request new runs.

`CompactCleaned` discards manifest payload only after cleanup, retaining identity, tombstone and
operation evidence. CAS protects compaction races; repeated compaction is idempotent. A successor
operation can restore full desired payload. `RecoverControlState` validates a complete scoped
snapshot after reconstruction; it does not adopt backend objects, repair ambiguous records or
infer missing records as cleanup. Full deletion/count-bounded reclamation is not supported.

The supported desired-object boundary is checked on both creation and update, and on persisted
record reads: canonical ownership, ApplyInPlace, a named logical object and a matching typed
manifest with nonempty version/kind are required. Adoption policies, units, owned fields and
profiles are rejected. Instance query Options are unsupported and rejected, including empty
option envelopes. Repeated identical workload references yield each assignment's instances once.
Candidate and instance queries require a valid Task UID, generation and logical identity.
The entire candidate query is validated before storage reads: candidates require a namespaced
exact name, version/kind, canonical Task ownership and DeleteOnTaskCleanup. Invalid candidates
fail the query even if no record exists; invalid input is not successful absence.

## Dependency direction

The shim advertises independent target intent. Missing or stale instance observations remain
errors, but do not prevent Coordinator from persisting a changed target after complete object
inventory and diff. See the [execution contract](../README.md). No backend effect occurs in Apply.

Imports distributed and neutral runtime/fault contracts. Host/Coordinator never import this
shim. Trusted placement, production authorization and assembly remain external.

## Adding or changing an implementation

Run `go test -race ./pkg/agent/execution/...` from `apps/rlark`. Cross-layer tests live in
`kubernetesstoreshim`, including Host finalizer and lost-response recovery coverage.
