# Gateway packages

## Scope

These packages own the Gateway HTTP application. They consume core APIs and contracts, not administration
execution. Runtime plugin loading and a general authorization extension API are not implemented.

## Package map

| Package | Responsibility |
| --- | --- |
| [gateway](gateway/README.md) | Startup clients, informers, optional stores, transport, and HTTP listener |
| [httpapi](httpapi/README.md) | Routes, HTTP errors, role/tenant checks, resource handlers, and streams |
| `access` | JWT signing/verification and Secret- or database-backed identity through `UserProvider` |
| [appdata](appdata/README.md) | Gateway-only settings and default accounts, with transactional legacy initialization |
| `resources` | Typed CRUD callbacks, decoding, Node write validation, resource-version propagation, and merge-patch options |
| `storage` | Storage provider operations |
| `restore` | Resource restore orchestration |
| `proxy` | Agent Kubernetes forwarding, certificate reads, and TensorBoard response rewriting |

## Interactions and contracts

Core snapshot/history access uses `coreclient` and storage-independent `archiveapi` contracts. Gateway has no
core database pool or restore executor. Latest list/detail adaptation remains here; snapshots expose
source instance/revision identities and Job restoration returns the synchronously created Job. See
[core archive](../../rlark/pkg/archive/README.md) for mechanisms and recovery boundaries.

`--core-security` switches key handlers from legacy Secret access to admin-mTLS Server APIs. Gateway does not
initialize core security stores; revocation always forwards to Server. The rollout and stable-ID compatibility
contracts live in the [API reference](../../rlark/docs/api/reference.md) and [upgrade guide](../../rlark/docs/admin-guide/upgrade.md).

The [OpenAPI](../../rlark/docs/api/swagger.yaml) and [API reference](../../rlark/docs/api/reference.md)
own HTTP contracts. HTTP adapters inject typed callbacks into resource services and explicit clients into
access and proxy services; those services do not consume an assembled `*Gateway`.

## Key mechanisms

Startup builds the management clients, initializes explicitly configured [application data](appdata/README.md), loads the JWT key, starts and synchronizes the Pod informer, initializes
resource accessors and image history, opens optional persistence, then loads the Server TLS transport before
listening. HTTP dependency binding is startup-only and must finish before serving concurrent requests.

## Design choices

Role and tenant checks remain in the HTTP adapter because they depend on request context. Placement validation
and orchestration also remain there. The resource service owns typed CRUD, Node label/annotation intent validation,
and registered node-only identity immutability. Node patches validate the complete merge result before forwarding;
invalid writes do not reach the management API. This validation does not add an atomic read/write transaction.
Storage caches and stream routing remain handler-owned. Component extraction does not imply a plugin API.

## Failure and recovery

Initialization stops at the first error with the existing error chain. Informers use the caller context.
Image-history loading and certificate reads retain background contexts. Listener shutdown waits up to ten
seconds for in-flight handlers, then closes remaining connections; its shutdown worker is joined before `Run`
closes application storage. Normal listener shutdown is not an error. This package does not add general retry
or core-database shutdown behavior. `Run` cancels its derived startup context on exit and closes the application
database pool even on partial-startup failure. REST and uncertain-write recovery contracts
remain in the [API reference](../../rlark/docs/api/reference.md).

## Dependency direction

`gateway` assembles `httpapi` and services. `httpapi` consumes services; services do not import `gateway` or
`httpapi`. No Gateway package imports administration, and core packages do not import Gateway.

## Adding or changing an implementation

Run `go test ./apps/rlark-gateway/... ./apps/rlark/pkg/testutil -short -count=1` and
`make -C apps/rlark-gateway lint` from the repository root. Preserve route order, authentication, configuration,
initialization ordering, and error semantics during structural changes. Update the authoritative HTTP source
and equivalent English/Chinese reference pages when the HTTP contract changes.
