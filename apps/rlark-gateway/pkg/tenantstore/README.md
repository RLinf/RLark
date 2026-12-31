# Tenancy schema store

## Scope

This package initializes the Gateway tenancy tables, indexes and built-in seed rows. It persists the value types declared by
[`pkg/tenant`](../tenant/README.md); it does not define the domain model, does not serve HTTP, and never reads
or writes core resource tables such as `jobs`, `tasks`, or `workflows`.

The tenancy tables live in the Gateway extension database, next to the application settings owned by
[`pkg/appdata`](../appdata). They are created here rather than by a core migration, so the core data plane and
its migration history stay free of user-platform concerns.

## Package map

| File | Contents |
| --- | --- |
| `schema.go` | Table DDL, index statements, the transaction that creates them under an advisory lock, and the seed rows for the default tenant and the two reserved accounts. |
| `models.go` | The eight `bun` row models that mirror the DDL. Read-only helpers only; no behavior. |
| `store.go` | `TenancyStore` implementing `tenant.TenantStore`, `MembershipStore`, `PreferenceStore`, and `UsageBindingStore`, plus the shared conversion and event helpers. |
| `users.go` | The user-directory entry points: `UserStore`, `CredentialStore`, `EventStore`, and `OverviewStore`. |
| `schema_test.go`, `store_test.go`, `users_test.go` | End-to-end assertions against a disposable PostgreSQL container started by the test. |

## Interactions and contracts

`Initialize(ctx, db)` delegates to `InitializeWithNodeReader(ctx, db, reader)` with an empty role.
A nonempty role receives SELECT on `rlark_node_scheduling_v1` in the schema transaction on every startup.

Job admission reads the current tenant’s schedulable Node names from the scheduling view in one query. An exclusive reservation by another tenant excludes the matching Node. The query bypasses the inventory cache and returns no names for an empty allocation.
A failed grant rolls back initialization. Retiring a role requires a separate revocation.
Every Gateway replica can run initialization at startup.

- It serializes on `pg_advisory_xact_lock(72757461726779)` — a key distinct from the application settings lock,
  so the two initializers never block each other.
- A new database seeds both reserved accounts and a single ordinary `Member` in the default tenant. Existing databases receive idempotent schema updates and remove the legacy `(default, u-admin, User)` membership. The account, its credential and the audit records are retained.
- All DDL and the seed run in one transaction, so a failure leaves no partially created schema.

`pkg/gateway` calls `InitializeWithNodeReader` from its application-data initializer, after the application settings schema
and the legacy import have succeeded and before the tenancy store is handed to the router:

- The connection pool is the one `pkg/appdata` already opened, obtained through `Store.DB()`, so tenancy and
  application settings share one pool and one `Close` in `Gateway.Run`. This package never opens a pool, reads
  the runtime database configuration, or closes a connection.
- When `--application-db-migration-config` is set, the DDL runs on that owner connection instead, because the
  runtime role may not hold DDL rights. The two configurations must name the same database or startup fails.
- Without a migration configuration the DDL runs on the runtime connection, which then has to own the schema.

`directoryschema` owns the `users` and `user_credentials` schema. Standalone initialization calls
`CreateStandalone` and `Seed` inside the settings transaction. Tenancy uses the same table
definitions and username index. A local account may be deleted only after all active user memberships
have been removed. Membership insertion locks the local user row and checks its status even when a
membership name is supplied. Deletion holds the same lock while checking memberships and removing
credentials. Transfers and removals retain their own role checks and transactional events.

The directory key `users.username` is globally unique. A password-enabled local membership has a `tenant_memberships.username` unique within its tenant. Provisioning prefers the requested name in the directory and allocates an unused `account_<16 hexadecimal digits>` on collision. Each membership keeps the supplied name. Qualified login resolves the active membership before looking up the credential by immutable subject ID. The home-tenant restriction on scoped accounts still applies. Unqualified lookups for legacy sessions and administrative writes require a global directory name. They reject names that match multiple subjects across the directory and memberships.

Schema initialization copies historical directory names to local memberships before deduplicating the directory. The unscoped account retains its name when present. Otherwise the earliest account retains it, ordered by creation time and ID. Other accounts in that group receive an available `account_<number>` directory name. IDs, credentials and the account-level `username_changed_at` cooldown are preserved. A membership with no local directory subject has no local password-login name. A conflicting alias inside one tenant prevents migration and rolls the transaction back.

The schema it produces is the contract the tenancy store relies on; changing a column or an index is a schema
change, not a refactor.

`NewTenancyStore(db bun.IDB)` is the store constructor and the four interface groups above are its published
contract. Every mutating method runs in one transaction, and the sentinel errors from `pkg/tenant`
(`ErrNotFound`, `ErrConflict`, `ErrLastOwner`, `ErrInvalidTransition`, `ErrInvalidArgument`) are the only
failure classes a caller has to branch on; driver errors stay wrapped in the chain.

A platform operator is identified by the reserved account ID or the directory platform role. The operator cannot be the target of a membership write. Membership reads, Owner lookup, administrator capacity and last-owner checks exclude these subjects in every tenant, including legacy rows.

The store enforces these write invariants:

- When supplied, the expected tenant revision is checked under a row lock. A mismatch returns `ErrConflict`.
- Membership creation preserves any existing membership and returns `ErrConflict` for a duplicate. Updates and
  deletions check the membership ID and revision used for authorization inside the write transaction. A
  conflicting revision returns `ErrConflict`. Removing or demoting the last active owner returns `ErrLastOwner`.
- In Tenant MVP the role transaction rechecks the acting account, target revision and one-to-five administrator bound under the tenant lock. Only active memberships of active local user accounts qualify. When the last eligible internal owner is demoted, the earliest remaining active administrator (membership creation time, then ID) assumes internal ownership. Both revisions and their audit events commit together. The store returns all affected subject IDs for cache invalidation. Repeating the desired role has no side effects. Gateway replicas read current memberships for MVP authorization and profile requests.
- Creating an exclusive Node binding and releasing any Node binding take the exclusive transaction advisory lock on `hashtext('rlark.node-scheduling.v1')` until commit. Allocation-backed Job dispatch holds the matching shared lock from its allocation read through Task creation. A new exclusive assignment waits for dispatches already using the old allocation. Subsequent dispatches read the committed assignment.
- Ownership transfer serializes changes to the tenant's memberships under the tenant row lock. The new owner
  and the demoted owners become visible together when the transaction commits.
- Suspension commits the policy, reason, lifecycle transition and audit event together. A rejected transition
  leaves the tenant, its revision and the audit history unchanged.

`TenantOverview` reads membership statistics and recent audit events from this database. Gateway supplies a
`WorkloadCounter` to count Job and Workflow objects through the management API. A missing counter or a failed
count makes the overview unavailable. Only successful results can be cached.

The partial indexes encode invariants that would otherwise need read-check-write in the store:

- `idx_memberships_owner` backs the last-owner guard: counting active `TenantOwner` rows is a hot path on every
  member mutation.
- `idx_usage_bindings_exclusive` allows at most one exclusive binding per resource, enforced by PostgreSQL.
- `idx_memberships_tenant_subject` and `idx_usage_bindings_resource_tenant` make `(tenant, subject)` and
  `(resource, tenant)` unique.

## Key mechanisms

**DDL is written out rather than generated from models.** The statements are plain `CREATE TABLE IF NOT EXISTS`
text, so the schema this package creates is exactly the text a reviewer reads; no ORM model shadows it and no
generated migration can drift from it. Column types match the PostgreSQL types the domain relies on
(`VARCHAR[]` for role and operation lists, `jsonb` for settings and event payloads, `BIGSERIAL` for the event
identifier).

**Ordering is explicit.** The schema creates the tenant table before the tables that carry a foreign key to `tenants(id)`, so
`ON DELETE CASCADE` from a tenant to its memberships and quotas is valid. `tenant_events` and
`resource_usage_bindings` intentionally carry no foreign key, so audit records and binding history survive
tenant deletion handling in the store layer.

**Models mirror the DDL without owning it.** `models.go` describes only the column-to-field mapping; the SQL
stays in `schema.go`, and no row model carries constraint logic. The DDL text remains the authoritative schema.

## Design choices

The package owns SQL and the domain package owns types: `schema.go` imports `pkg/tenant` for identifiers,
reserved user IDs, role names, and status strings, and `pkg/tenant` never imports this package. That keeps the
domain testable without a database and keeps every SQL literal in one file.

Workload counts are injected through an interface rather than queried across databases. The tenant extension
does not own the core resource tables; reading `jobs` or `workflows` from this package would cross the ownership
boundary and assume an implicit transaction across two databases. Supplying a `WorkloadCounter` from the
assembly respects the extension contract.

Gateway initializes its own schema. The `tenant_data_migrations` table records successful one-time data imports. For historical node grants, one transaction claims the migration key, loads the inventory as of the default tenant seed time, and inserts only nodes with no existing binding. The transaction acquires the dispatch protocol's exclusive advisory lock and a table-level write lock so allocations in flight on other replicas are accounted for. A rolled-back import leaves the key available for another startup. Restart after a committed import skips inventory discovery, including when the inventory was empty.

## Failure and recovery

`Initialize` returns a wrapped error naming the failing step (`create tenancy schema`, `create tenancy index`,
`seed ...`). Because everything runs in one transaction, a partial failure rolls back and the next startup
retries from a clean state.

Cancellation is honored: the transaction uses the caller's context, and a rollback that finds the transaction
already finished (`sql.ErrTxDone`) is not reported as a second error.

Store read and write errors stay in the chain. Callers branch with `errors.Is` on the sentinel errors; an
optimistic-lock or last-owner rejection rolls the transaction back without partial writes, so a retry re-reads the
latest revision.

## Dependency direction

This package imports `database/sql`, the standard library, `bun` and `pgdriver` (the store driver and the test
connection), and `pkg/tenant`. It does not import the Gateway router or handlers, and nothing in `apps/rlark`
imports it, so the dependency runs strictly from the Gateway module to the core module.

## Adding or changing an implementation

A new column belongs in the matching `CREATE TABLE` statement, in the `models.go` row model, and in the tenancy
store's scan targets together. A new invariant that PostgreSQL can enforce belongs in `indexStatements()` with a
test in `schema_test.go` that proves the constraint rejects the violating row; a validator that the schema cannot
express belongs in the store layer.

Run `make -C apps/rlark-gateway test-tenancy` (requires Docker), or
`go test ./pkg/tenantstore/... -count=1` from `apps/rlark-gateway`. Keep `README.zh-CN.md` beside this page
consistent with it.
