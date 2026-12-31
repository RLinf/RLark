# Gateway application assembly

## Scope

This package owns startup dependency assembly and the HTTP listener lifecycle. It delegates route registration
to [httpapi](../httpapi/README.md). The application-wide package map and startup contract are documented in
the [parent package README](../README.md). It does not reconcile resources or execute administration operations.

## Package map

| Part | Responsibility |
| --- | --- |
| `gateway.go` | Effect-free construction, dependency initialization, route delegation, and listener lifecycle |
| `application_data.go` | Optional application database assembly, tenancy schema and store assembly, and read-only legacy Secret loader |

## Interactions and contracts

The authoritative HTTP contract is [swagger.yaml](../../../rlark/docs/api/swagger.yaml), with uncovered
contracts in the [API reference](../../../rlark/docs/api/reference.md). Do not maintain another route table here.
Requests to data-plane services are proxied through Server. Shared deployment defaults use
[deployment](../../../rlark/pkg/deployment/README.md), not administration execution.
Existing role and tenant checks have the limitations described in the reference; they do not guarantee
arbitrary user-level or cross-tenant isolation on every resource.

## Key mechanisms

`NewGateway` does not start clients, informers, or listeners. `Run` initializes dependencies before serving.
`RegisterRoutes` delegates to the HTTP adapter without changing route or middleware order.
Application storage initialization finishes before the listener starts; its import and recovery contract is
owned by [appdata](../appdata/README.md).

The tenancy schema and store are assembled here, after the application settings schema and the legacy import
succeed and before reserved credentials are seeded. Tenancy shares the pool `appdata` opened through
`Store.DB()`, and the DDL runs on the migration connection when `--application-db-migration-config` names one.
Schema and store contracts belong to [tenantstore](../tenantstore/README.md); the domain types belong to
[tenant](../tenant/README.md). The assembly owns constructing one pool-owning store and wiring it into the HTTP
adapter, so `cmd/gateway` carries no database configuration of its own.

## Failure and recovery

Handlers preserve the documented REST error envelope. Dependencies, tenant checks, proxy connections,
masked system configuration, and restore paths require failure tests. A storage or restore error is not
evidence that an uncertain write had no effect; use the operation's supported observation/recovery contract.

## Dependency direction

Gateway depends on `api/` and shared core packages; it must not import the administration application.
The core must not import Gateway. `httpapi` and lower-level services do not import this assembly package.
The command entry point belongs to `cmd/gateway/`.

## Adding or changing an implementation

Run `go test ./apps/rlark-gateway/... -short -count=1` and `make -C apps/rlark-gateway lint` from the repository root.
Update OpenAPI at its source and keep English/Chinese reference pages equivalent. The API specification stays
under core documentation; tests locate it relative to this module's source tree.
