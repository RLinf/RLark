# Gateway HTTP adapter

## Scope

This package owns HTTP routes, errors, resource handlers, request-scoped role and tenant checks, stream
entry points, and handler-local caches. Startup and listener lifecycle belong to [gateway](../gateway/README.md).
Application-wide service and startup boundaries are owned by the [parent README](../README.md).

## Interactions and contracts

Core-backed reads and archived starts use Server's typed archive APIs. Caller tenant scope is resolved here and
delegated to the verified core service, not taken from submitted JSON. Snapshot transformation and TensorBoard
URL enrichment are application-level adapters. Gateway authorizes the saved creator for restoration and deletion.
It delegates latest snapshot deletion to Core only after the matching active Job is absent or its conditional
delete is accepted. On a revision conflict after live deletion, it rechecks permissions once for the same UID.
Read handlers select core archive APIs or the active management API; there is no direct persistence backend.
Tests inject the same archive service boundary used by production handlers.

The [OpenAPI](../../../rlark/docs/api/swagger.yaml) and [API reference](../../../rlark/docs/api/reference.md)
are authoritative. `InitializeResources` and `SetServerTransport` bind startup dependencies
before requests are served; callers must not invoke them concurrently with handlers. Identity is supplied
through [`access.UserSystemProvider`](../../../rlark/docs/developer-guide/user-system.md), and common resource operations through typed `resources.Client` callbacks.
`SetApplicationSettings` binds the settings store at startup. Its migration and concurrency mechanisms belong
to [appdata](../appdata/README.md); the HTTP adapter preserves masking and maps storage outages to `503`.

## Key mechanisms

Personal SSH key reads pass the authenticated account login to Core on each page
and verify ownership again before returning records. Operator inventory, policy
sync and duplicate-material checks use the tenant scope. For an incompatible
Gateway configuration, the listing handler logs the tenant and key ID and
omits the record. A tenant mismatch invalidates the page.

With a tenancy store, SSH registration, selection and policy reconciliation
use the active tenant and membership in that store. The identity provider
supplies account state. Only standalone mode uses provider `TenantIDs` for
membership. A policy pass reuses each owner's lookup result within one tenant,
including failures that disable access. An update conflict forces a fresh check.
The next pass rereads membership even after an outage.

For tenant registry credentials, Gateway stores the selected distribution mode
as user intent and materializes explicit target agent namespaces from current
node allocations. The background sync also runs when tenant editing is
disabled. It re-evaluates existing declarations after restart or allocation
changes. A failed inventory lookup leaves the last valid selector intact until
the next successful pass. Resource versions protect concurrent credential edits
and registry deletion. Replication and Delivery controllers own the distributed
copies and their asynchronous cleanup.

`RegisterRoutes` installs request-ID middleware and preserves the public route and authorization order.
OpenAPI consistency tests compare registered and documented operations in both directions. Only
`routesUndocumentedInSwagger` exempts undocumented routes; its baseline is shrink-only and obsolete entries
fail validation. Companion checks cover schema references, error-code enums, and response shapes.

Cluster scope creation records the authenticated subject ID and the username at creation.
Node-service provisioning uses direct typed management API reads, not aggregate
cache state, for unique scope, tenant, UID, mode, lifecycle and existing Node owner
checks. Explicit scope creation never adopts or mutates an existing Cluster and
does not create Nodes or namespaces. `SetNodeServiceSigner` binds the small signing
interface; `SetServerTransport` supplies the default authenticated HTTPS adapter.
The adapter performs one context-bound, size-limited Server call with no redirects.
The handler verifies the returned key pair, CA chain and exact scoped certificate
metadata, then rechecks scope and Node-instance evidence before response delivery.

Only the current response contains the Server-generated node private key. Gateway
does not store a credential Secret or signing receipt and does not implement CSR
issuance, key retrieval or automatic retries. Kubernetes Agent signing remains a
separate compatibility path. Request IDs correlate attempts; they do not deduplicate.

### Tenant resolution

This package enforces tenant access on Gateway HTTP routes. `resolveTenantContext` derives the caller's
current tenant from the authenticated subject on each request. Each Gateway replica caches memberships
for two seconds and coalesces concurrent reads with `singleflight`. A successful membership write
invalidates the affected entries on the replica that handled it. Other replicas may serve cached roles
until their entries expire. The Gateway reads the tenant's current status on each request.
The `X-RLark-Tenant` header is advisory input
and the server decides whether to honor it; with no header, selection falls back to the user's default
tenant, then the last tenant used, then the single accessible tenant, then the first accessible tenant
ordered by `(created_at, id)`. The platform operator with no header stays in a cross-tenant read-only view
with no current tenant, which is why operator writes must address a tenant explicitly.

Resolution failures answer a uniform 404 carrying `details.reason` (`tenant_not_found`, `tenant_unavailable`,
`not_a_member`) so that header probing cannot enumerate tenants or distinguish a non-member from a
non-existent tenant. A malformed header is 400, an out-of-scope `?tenant=` filter is 403, and a named object
of another tenant is 404. `tenantAccess` authorizes path-addressed management routes against the path tenant
instead of the header. Suspension blocks requests gated by write and execute capabilities
with 403 `TENANT_SUSPENDED`. Reads and the suspend/resume capability remain available.
`PATCH /api/v1/users/me` applies account rules without a tenant write check.
Usage binding creation and release require both `tenant.read` and the platform operator role.
Neither route applies the suspension check for tenant writes.

Tenant PATCH, including settings changes, accepts an optional `If-Match` revision. Without it, a later
write to the same field can overwrite an earlier one. Member PATCH also accepts `If-Match`. On both
member PATCH and DELETE, the store checks the membership ID and revision used for authorization while
holding the tenant row lock. A changed membership or stale revision returns 409.

`rlark_tenant_membership_cache_total{result}` and `rlark_tenant_resolution_rejections_total{reason}` expose
cache behavior and rejection causes with bounded label values.

## Failure and recovery

Handlers preserve the REST error envelope and the isolation limits documented in the API reference.
Proxy and stream authorization stays at the HTTP entry point. Storage or restore errors do not prove an
uncertain write had no effect; recovery follows the operation's authoritative contract.

Scope creation and signing span non-atomic API boundaries. A create can succeed
before a conflicting scope is observed. A signer can succeed before cancellation,
response loss or post-sign validation failure; minted credentials are not rolled
back or automatically revoked. Responses distinguish explicit signer refusal from
unconfirmed results without retaining upstream error bodies or logging keys.

Tenancy has three distinct states and they are not interchangeable. Without a configured persistence
backend the package serves one built-in `default` tenant and refuses tenant writes with 501
`NOT_CONFIGURED`. In that state `GET /api/v1/users/me` still answers 200 for a built-in Secret identity,
reporting the `default` workspace for the ordinary member and an empty membership list for the platform
administrator. A database-only identity cannot be resolved by the Secret provider. With a
configured but unreachable backend it answers 503 `SERVICE_UNAVAILABLE` and never
falls back to the built-in tenant, because a stale single-tenant view would show one tenant the objects of
another. An object without a tenant label is read as belonging to `default` in memory only; the label is
not written back, so adoption of pre-tenancy objects cannot corrupt stored data.

## Dependency direction

This package consumes core contracts and Gateway services, not Gateway startup assembly or administration.

## Adding or changing an implementation

Run `go test ./apps/rlark-gateway/... -short -count=1` and `make -C apps/rlark-gateway lint`.
Keep failure-path and tenant-access tests with the HTTP handlers. New routes require schema updates rather
than another OpenAPI exemption; keep English and Chinese API references equivalent.
