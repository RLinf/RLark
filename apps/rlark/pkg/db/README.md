# Core PostgreSQL

## Scope

This package owns core PostgreSQL connection/pooling and migrations for resource snapshots, SSH public-key
rows, and certificate revocations. It does not own Gateway application tables. The Gateway user directory
(`users` and `user_credentials`) is created by Gateway startup in
[`appdata`](../../rlark-gateway/pkg/appdata/README.md); no core migration defines it. The authoritative deployment
contract is the [configuration reference](../../docs/reference/configuration.md#managed-control-plane-storage).

## Interactions and contracts

Core startup checks and initializes missing [security](../security/README.md) storage before applying migrations.
Existing public-key tables are not merged with legacy Secrets. Server and Controller Manager use a core
runtime account. Server startup uses a separate owner connection for automatic initialization and closes it before
serving. Controller Manager calls `VerifyMigrations` without DDL. Standalone startup may use one owner account.

## Key mechanisms

`SSHKeyModel` and `CreateSSHUserKeysSchema` define the SSH key table and indexes.
Bun maps the opaque `LoginName` to `ssh_user_keys."user"`. Only the migration interprets
legacy Gateway ownership fields. Core treats manager configuration as opaque at runtime.
The initial migration and Server initialization share that definition. The tenant-scope
migration assigns existing rows to `default` in place and indexes tenant/ID and tenant/subject.
The policy migration converts verified legacy owner columns to opaque manager JSON and leaves selectors absent. A policy downgrade requires an empty registry under an exclusive table lock. One-time Secret import belongs to the
[security package](../security/README.md).

`Migrate` serializes migration metadata initialization and pending migrations with a PostgreSQL session advisory
lock. A separate short-lived connection pool owns that lock so a one-connection migration pool can progress.
Cleanup attempts unlock with a bounded independent context and closes the lock pool, including cancellation/error
paths. The migrator marks a migration applied only after its up function succeeds. Initial table/index creation
is repeatable; it is not a transaction spanning later security/import/restore phases.

DSNs escape usernames/passwords and host/port correctly. `HealthCheck` pings the pool; HTTP readiness bounds its
context. It does not prove application schema version or external management API readiness.

## Failure and recovery

Missing migration metadata or pending migrations fail managed startup. Runtime accounts need DML on core tables
and sequence usage, not schema ownership or DDL. Owners/grants for existing databases require administrator review;
initialization does not relocate databases or transfer existing objects automatically. The
[upgrade guide](../../docs/admin-guide/upgrade.md#control-plane-storage-deployment-and-recovery) owns recovery,
credential rotation, backup and downgrade procedures. Rollback/reset helpers are explicit administrative mechanisms,
not automatic failure handling for the serving process.

## Dependency direction

Core services consume this package. It does not import Gateway or administration execution.

## Adding or changing an implementation

Run `go test ./apps/rlark/pkg/db ./apps/rlark/pkg/security ./apps/rlark/pkg/archive`.
`RLARK_DEPLOYMENT_TEST_DB_DSN` enables the real PostgreSQL bootstrap, concurrent migration and account-isolation
tests in `go test ./apps/rlarkadm/pkg/component`; use a disposable administrator database. Those tests create
unique databases/roles and remove only their own objects. Include `-race` when changing concurrency behavior.
