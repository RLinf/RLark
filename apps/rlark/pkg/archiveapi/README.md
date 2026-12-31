# Core snapshot transport contracts

## Scope

This package defines preview saved-resource and Job restore DTOs, resource collection paths,
strict HTTP decoding, and query validation. Active Kubernetes resources remain authoritative
in the management API. The public contract is in the [API reference](../../docs/api/reference.md).

## Package map

- `types.go`: delegated scope, resource references, saved observations and synchronous restore scope.
- `http.go`: resource collection paths and declared GET query encoding/decoding.
- `decode.go`: bounded, single-value JSON request decoding that rejects unknown fields.

## Interactions and contracts

Server verifies the privileged caller before accepting delegated scope. Scope in this package is
data, not an authorization grant. Gateway derives scope from its authenticated caller and adapts
its public API into these contracts. Namespace is resource placement, independent from Tenant.

Queries separate collection identity from predicates and pagination. Internal persistence ordering
`created_at` is encoded as `savedAt`; resource creation ordering is independent and reads saved
Kubernetes creation timestamps. Unsupported parameters, fields, operators and resource capabilities
are rejected. Exact namespaced reads cannot fall back to another Namespace.

Snapshot `object` is a diagnostic payload. The bounded `resource` observation is not active state,
and snapshot content hashes do not provide an immutable revision archive. Jobs support restore,
latest snapshot deletion and tag aggregation. See the [archive implementation](../archive/README.md).

## Key mechanisms

Job restore selects the latest saved state by resource name and returns the created Job directly.
There is no operation identifier, status query or persisted restore intent.

## Dependency direction

Contracts depend on shared query/tenant primitives and Kubernetes validation, not database drivers,
Server execution, Gateway application data or administration execution.

## Adding or changing an implementation

Update Server and every in-repository client together; old Server routes are not compatibility aliases.
Run `go test ./pkg/archiveapi/... ./pkg/archive/... ./pkg/server/...` from `apps/rlark` and
`go test ./pkg/coreclient/... ./pkg/httpapi/...` from `apps/rlark-gateway`. Set
`RLARK_ARCHIVE_TEST_DB_DSN` to exercise real PostgreSQL snapshot/restore and HTTP boundary tests.
Keep the English/Chinese API reference and resource capability descriptions synchronized.
