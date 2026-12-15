# Kubernetes control-state storage shim

## Scope

Internal ConfigMap storage in an administrator-provided dedicated namespace. No public API,
production Agent assembly, authentication or namespace provisioning. Records must be non-secret;
credential material must never enter persisted manifests or observations.

## Interactions and contracts

Names use complete SHA-256 key digests; reads check key and format marker. Updates read current
state, compare resourceVersion and logical incarnation, preserve ConfigMap UID and perform an
optimistic API update. Lists paginate and fail entirely on corrupt records. The marker is
cooperative metadata, not protection from arbitrary authorized writers.

The private format is `v2`, requiring explicit scope and Node UID. Unscoped `v1` records have
no unambiguous identity and are rejected, not automatically adopted. List selects every record
carrying the store marker, including unsupported versions, so they cannot disappear as false
absence. There is no automatic migration; this format has no production registration.

Node/Task ownership is immutable. Stopped assignments cannot return to running under the same
UID; a successor requires an explicit operation receipt, predecessor cleanup and newer Task
generation. Store
CRUD must not be exposed to production nodes. The [node access shim](../nodeaccessshim/README.md)
provides scoped publication and stamps server receive time; authenticated transport and policy
integration remain required. The Node clock is not a source of trusted receive time.

## Failure and recovery

Records survive reconstruction. API errors retain their chains; retries must re-read current
state. Cleaned records support identity-preserving payload compaction; no record deletion or
count-bounded tombstone collection is implemented. Administrative deletion can
destroy cleanup evidence and is not supported recovery.

## Dependency direction

Storage imports distributed contracts and Kubernetes clients, not Host or Provider shims.
Cross-layer tests compose actual Host/Coordinator with independent test backend state.

## Adding or changing an implementation

From `apps/rlark`, run `go test -race ./pkg/agent/execution/...`. Real API CAS tests require
`KUBEBUILDER_ASSETS` via repository envtest setup. Fake CAS reactors do not prove production
permissions, multihost recovery or Docker/Raw support.
