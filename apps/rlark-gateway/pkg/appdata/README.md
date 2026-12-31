# Gateway application data

## Scope

This package owns PostgreSQL leaf settings and cluster access data. It delegates account schema creation
and seeding to `directoryschema`. Core snapshots, revocations and SSH public keys
remain outside this package. Connection configuration and rollout
procedures are authoritative in the [configuration reference](../../../rlark/docs/reference/configuration.md)
and [upgrade guide](../../../rlark/docs/admin-guide/upgrade.md).

## Package map

| Part | Responsibility |
| --- | --- |
| `config.go` | Connection file loading, validation, and DSN escaping |
| `store.go` | Connection lifecycle, Gateway schema, transactional initialization, settings revisions, and credential reads |
| `cluster_access.go` | Cluster access profiles, credentials, change audit and orphan cleanup |

## Interactions and contracts

The assembly package supplies an initialization loader. It ensures the deployment auth Secret exists, then
reads `rlark-system-config` and `rlark-ui-auth`. Settings import includes only current typed fields in
recognized JSON categories and fills an absent SSH category from legacy flat keys. Log backend map imports
include only `endpoint`, `project`, `logstore`, `accessKeyId`, and `accessKeySecret`.
Unknown fields are ignored, remain in the unmodified source Secret, and are not guaranteed to survive category updates.
Existing database rows are not cleaned up during startup. Invalid JSON or recognized
field types block initialization. Absent settings import as `{}`; absent accounts or empty passwords block it.
Initialization seeds the platform roles and credentials for `admin` and `user`. Tenant membership is stored separately from the account directory.
Password whitespace follows the legacy provider's trimming semantics. Password settings contain versioned
bcrypt-SHA256 hashes rather than plaintext; SHA-256 is base64-encoded before bcrypt to preserve passwords
exceeding bcrypt's 72-byte limit. JWT signing keys remain in the deployment Secret and are not imported into
these tables.

## Key mechanisms

`Open` checks the connection; it does not migrate. `Initialize` takes a fixed PostgreSQL transaction advisory
lock and checks whether `rlark_gateway_settings` and the identity tables exist. An existing settings table is used
unchanged, including an empty table; legacy settings data is not read or merged. A missing settings table is created
and populated in the same transaction. There is no initialization marker or management endpoint binding.

The identity schema is created independently of the settings table so a deployment that predates the database user
system gains it on the next start. When the settings table already existed, the fixed-account rows are seeded from
the stored `auth.*.passwordHash` values instead of a legacy Secret read. An account with no stored hash is skipped
rather than making initialization fail: login then fails closed, but Gateway still starts. Both account providers share the directory schema. Restart preserves rotated credentials.

The settings table has `key text PRIMARY KEY`, `value jsonb NOT NULL`, and `revision bigint NOT NULL DEFAULT 1`.
Objects are flattened into dotted leaf keys such as `ssh.jumpHost` and `log.backend`. Arrays, null and empty
objects remain typed JSON values. Empty field names and literal dots in field names are rejected to prevent
ambiguous paths. `auth.admin.passwordHash` and `auth.user.passwordHash` hold the two password hashes.
The reserved `auth` namespace is excluded from public settings reads and rejected in ordinary settings writes.

Successful restarts do not call the loader. Each changed item advances its own revision; unchanged items are not
rewritten. The HTTP adapter receives a reconstructed JSON view and an opaque hash of its keys, values and revisions.
Settings updates serialize with the application advisory lock, compare this snapshot token and return
`ErrConflict` on stale writes. HTTP retries re-read settings and reapply the original request, including masked
credentials, so a conflict does not replay a stale secret. Unchanged categories and unknown top-level settings
are retained; replacing a category writes the fields accepted by its API. Log-query caches are instance-local.

Gateway startup calls `Initialize` through its own short-lived owner connection before serving through the runtime
connection. Existing tables skip legacy reads; absent data creates fresh defaults and fixed-account passwords. `VerifyInitialized` supports
DML-only validation without DDL. Standalone startup may use one account for both phases. `HealthCheck` pings
the database for readiness; database errors do not change the authority to Secrets. Missing or malformed password
settings fail startup/login without importing Secrets or granting default access. No user CRUD capability is provided.

## Design choices

The store uses its own SQL schema and connection configuration, not core database helpers or migrations.
Gateway may share a PostgreSQL instance with core; separate databases and accounts provide the intended access
boundary. Table prefixes alone do not enforce it. `debug` is accepted for legacy connection-file compatibility
but never enables query logging for application data.

`Store.DB()` exposes the pool so a package owning another schema in the same database reuses this pool instead of
opening a second one; `Store.Close()` releases it. Ownership does not transfer: each package owns its tables and the borrower leaves the connection pool open.

## Failure and recovery

Schema creation and import roll back together on errors. Concurrent startups serialize, and only the first
successful transaction calls the loader. Cancellation and a 30-second assembly initialization deadline bound
startup work. Original Secrets remain available for operator inspection, but database-backed handlers neither
dual-write them nor use them as an outage fallback. The application pool closes when `Run` exits, including
partial-startup failures. Restore of settings after an uncertain write uses a fresh read, not blind replay.

## Dependency direction

`appdata` depends on `directoryschema` initialization, `access` identity contracts, [clusteraccess](../clusteraccess/README.md) storage contracts and the PostgreSQL driver. It imports no core database,
persistence, controller, HTTP adapter, or administration package. Assembly binds it to the HTTP interfaces.

## Adding or changing an implementation

Run `go test ./apps/rlark-gateway/pkg/appdata ./apps/rlark-gateway/pkg/access ./apps/rlark-gateway/pkg/httpapi -count=1`.
Set `RLARK_GATEWAY_TEST_DB_DSN` to a disposable PostgreSQL connection to include real migration tests; without
it they skip. Tests create unique schemas and remove only those schemas. Include failed import, restart,
concurrent startup, existing empty tables, reserved credential protection, stale update, cancellation, and legacy-password compatibility checks.
