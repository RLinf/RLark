# Gateway HTTP adapter

## Scope

This package owns HTTP routes, errors, resource handlers, request-scoped role and tenant checks, stream
entry points, and handler-local caches. Startup and listener lifecycle belong to [gateway](../gateway/README.md).
Application-wide service and startup boundaries are owned by the [parent README](../README.md).

## Interactions and contracts

Core-backed reads and archived starts use Server's typed archive APIs. Caller tenant scope is resolved here and
delegated to the verified core service, not taken from submitted JSON. Snapshot transformation and TensorBoard
URL enrichment are application-level adapters. Gateway does not create restored Jobs or delete core snapshots.
Read handlers select core archive APIs or the active management API; there is no direct persistence backend.
Tests inject the same archive service boundary used by production handlers.

The [OpenAPI](../../../rlark/docs/api/swagger.yaml) and [API reference](../../../rlark/docs/api/reference.md)
are authoritative. `InitializeResources` and `SetServerTransport` bind startup dependencies
before requests are served; callers must not invoke them concurrently with handlers. Identity is supplied
through `access.UserProvider`, and common resource operations through typed `resources.Client` callbacks.
`SetApplicationSettings` binds the settings store at startup. Its migration and concurrency mechanisms belong
to [appdata](../appdata/README.md); the HTTP adapter preserves masking and maps storage outages to `503`.

## Key mechanisms

`RegisterRoutes` installs request-ID middleware and preserves the public route and authorization order.
OpenAPI consistency tests compare registered and documented operations in both directions. Only
`routesUndocumentedInSwagger` exempts undocumented routes; its baseline is shrink-only and obsolete entries
fail validation. Companion checks cover schema references, error-code enums, and response shapes.

## Failure and recovery

Handlers preserve the REST error envelope and the isolation limits documented in the API reference.
Proxy and stream authorization stays at the HTTP entry point. Storage or restore errors do not prove an
uncertain write had no effect; recovery follows the operation's authoritative contract.

## Dependency direction

This package consumes core contracts and Gateway services, not Gateway startup assembly or administration.

## Adding or changing an implementation

Run `go test ./apps/rlark-gateway/... -short -count=1` and `make -C apps/rlark-gateway lint`.
Keep failure-path and tenant-access tests with the HTTP handlers. New routes require schema updates rather
than another OpenAPI exemption; keep English and Chinese API references equivalent.
