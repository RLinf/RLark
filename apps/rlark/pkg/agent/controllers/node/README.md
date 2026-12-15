# Desired Node labels and annotations

## Scope

Discovery resolves the authenticated management namespace to one Cluster and
validates tenant, runtime, lifecycle and any Cluster owner reference before
publishing or updating Nodes. It maintains the Cluster ID index from this scope,
never from native labels. Agent registration grants read-only Cluster discovery
permission; existing installations need registration/RBAC reconciliation to use
this scope check. Ambiguous or unreadable scope blocks publication for retry.

This package applies durable management-Node `spec.nodeLabels` and
`spec.nodeAnnotations` to Kubernetes Nodes, independently of discovery and
administrator metadata. Docker/Raw private metadata persistence belongs to
[Agent](../../README.md). Public fields are
defined in the [CRD reference](../../../../docs/reference/crd.md).

## Interactions and contracts

The Gateway validates label names, values and reserved domains on writes; this
reconciler validates again because direct management API writes can bypass the
Gateway. Invalid intent produces application feedback without backend changes.
The single-edit relay's scope, reserved-key and ownership restrictions are defined
in the [API reference](../../../../docs/api/reference.md). Labels neither prove membership nor enable workload support.

Annotation intent uses qualified keys and annotation string values, not label
value syntax. The shared validator enforces reserved domains and an encoded-map
budget on write paths, including direct-API reconciliation. The public contract
is in the API reference. The separate `patch-annotations` proxy performs a one-shot
native edit without changing intent or invoking this reconciler. Gateway and
Agent validate both private owner records and reject edits to corresponding Spec
keys or keys pending release. The native API enforces UID/resourceVersion CAS and
the total annotation size limit; successful relay observations synchronize later.

Desired-input validation errors carry a private typed wrapper with the validator
cause preserved. Feedback classification uses that type, not error-message text,
to distinguish input rejection from invalid persisted ownership. Both can invoke
the same map validator, but only desired-input rejection uses the cross-runtime
invalid-intent reason defined in the API reference. Native API write rejection
remains a backend failure. Invalid intent leaves backend metadata untouched.

## Key mechanisms

Kubernetes ownership records contain the complete scope, management Node UID and
backend Node UID. Only proven-owned keys may be changed or deleted. Pre-existing
unowned keys, reserved system keys, corrupt/incomplete records and conflicting
owners are not adopted; foreign labels remain untouched. Reconciliation observes
the backend after writing before reporting applied revision. Observed labels,
desired intent and application feedback have separate roles.

Annotations have an independent `rlark.io/node-annotations-owner` JSON record
with version, namespace, management UID, backend UID and owned annotation values.
It is committed atomically with annotation changes using UID/resourceVersion
preconditions. Label ownership is untouched. Same-value foreign annotations are
not adopted; externally changed owned values block both application and release.
Missing owned keys are repaired. Native annotation-budget rejection is a backend
failure, not permission to remove foreign metadata. Backend reread confirms the
annotation set before application feedback is published with a management CAS.

Discovery publishes native annotations only in `status.observedNodeAnnotations`,
excluding the two private ownership records. It preserves every management
annotation except its own `rlark.io/stale-since` recovery marker. Initial creation
does not copy native annotations into metadata either. Legacy mixed metadata is
left intact because a shared prefix cannot prove ownership. Empty observations
explicitly remove old keys and remain observed-empty. Observations can expose
annotation content to authorized management readers; Node annotations are not a
secret store. Application errors do not include annotation values.

Native labels also stay in Status. Discovery maintains only the enabled query
projection and the Agent's configured runtime-type index in management labels,
using [shared key rules](../../../nodemetadata/README.md). It does not import native
tenant, cluster, description or arbitrary `rlark.io/*` labels. Other management
labels are preserved, including ambiguous legacy values. Metadata patches change
only discovery-owned keys and carry management UID/resourceVersion preconditions;
they do not replace Spec or another writer's map. Full label and annotation
observations explicitly remove disappeared keys and preserve observed-empty maps.

## Failure and recovery

Backend failures retry even when unchanged feedback is suppressed. Restart reads
persisted backend ownership rather than trusting the last status write. Conflicts
require explicit operator repair; UID replacement cannot inherit ownership from
a same-name Node. Cached objects are not mutated during normalization.

The Kubernetes pull pass attempts label application, annotation application,
Task drain/release and scheduling-label synchronization independently. Metadata
write or feedback-publication failures do not skip later steps. Each subsequent
step rereads the management and native Nodes rather than reusing failed working
copies; disappearance, changed object UIDs or context cancellation stop the pass.
Errors are aggregated with their chains intact for retry. An unavailable shared
API can still prevent dependent steps from reading current state. These steps
are not an atomic transaction; successful effects remain when another step fails.

Deletion of the management Node does not clean native labels/annotations. A
replacement management UID cannot take over the previous ownership record;
operators must investigate and explicitly repair incompatible backend records.
Annotation feedback and retries are independent of label ownership and do not
grant scheduling or execution support.

Offline cleanup sets and clears only its stale marker with UID/resourceVersion
preconditions. Deletion also carries those preconditions and keeps foreign
finalizers. A current native UID different from the reported UID blocks cleanup
until discovery resolves that instance. A conflict leaves state for a later sweep.
The native reread and management write are separate API operations: recovery after
the final native read remains a cross-API race, not an atomic transaction.

## Adding or changing an implementation

From the repository root, run `go test -short ./apps/rlark/pkg/agent/controllers/node ./apps/rlark-gateway/pkg/httpapi ./apps/rlark-gateway/pkg/resources` and
focused `-race` tests. Full package tests also need the envtest API-server binaries;
see [local test setup](../../../../docs/developer-guide/local-development.md).
Exercise deletion of owned keys, foreign-key preservation,
corrupt records, object recreation, uncertain backend writes and restart recovery.
