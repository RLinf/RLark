# Core SSH key storage

## Scope

Core owns registered bastion public keys. This package defines public-key and synchronous certificate contracts, strict legacy parsing,
and PostgreSQL persistence over the existing `ssh_user_keys` table. Resource snapshots and certificate
revocations remain in the same core database; this package does not move them to Gateway.

## Interactions and contracts

Server startup checks this table before core schema migration, using its own owner connection before serving.
An existing table is used unchanged and skips legacy Secret reads. A missing table is created and populated from
legacy data in one transaction. A transaction advisory lock serializes initialization and key creation.
Duplicate normalized keys, malformed timestamps, key options and certificates block import without modifying
source Secrets. Legacy multi-key users remain readable, but new usernames and key contents must be globally unique.

## Key mechanisms

SSH key rows use `db.SSHUserKeyModel`; table and index creation use `db.CreateSSHUserKeysSchema`,
shared with the initial core migration. Security initialization owns the missing-table check and transaction,
including legacy import; existing tables skip this helper and import.

Initialization uses the original public-key table fields and indexes. Failed imports roll back table creation
and inserted data. Repeated starts do not reload Secrets. Stable wire IDs are
`sk-<database row ID>`. The core HTTP resource API gets/deletes by stable ID and excludes legacy indices.
Gateway verifies its submitted username against the retrieved resource before deletion.
New keys and imported Secret keys retain their OpenSSH comments; only surrounding whitespace is trimmed.
Authentication parses stored keys and compares key content, so comments and textual formatting do not affect identity.
Duplicate detection also compares key content. Existing rows are not rewritten.
Public-key list count/page use a repeatable-read transaction; subject filtering refers to the existing SSH
principal, not a Gateway account or a Namespace. Fingerprints and algorithms are derived from normalized keys.
Typed certificate profiles allow only their matching payload. Issuance generates and returns credentials
synchronously without storing certificates, private keys or issuance operations. It has no query/catalog API;
retry can issue another certificate. Explicit exact/any revocation matching maps to the existing revocation
table; an empty stored subject ID represents any subject. Repeated writes retain first reason/time.

Certificate purposes are defined by `CertificateIssue` and its profile payloads;
Server initialization and the administration CLI consume these same types.
The signed purpose-specific v1 identity and grants are defined by the
[certificate package](../auth/cert/README.md#certificate-purpose-format), rather
than arbitrary issuance metadata. Revocation uses `CertificateRevocation`
directly; persistence normalization remains a Server concern.

## Failure and recovery

Database failures deny key authentication, without Secret fallback. Stop Secret-backed writers before migration;
keep backups and reconcile post-migration changes before rollback. The original Secret is retained but stale.
See the [upgrade guide](../../docs/admin-guide/upgrade.md) for operator steps. Existing SSH connections and
workload-injected authorized keys are not terminated or changed by deleting a bastion key.

## Dependency direction

Server consumes this service. Gateway uses Server HTTPS APIs, not this PostgreSQL implementation.

## Adding or changing an implementation

Run `go test ./apps/rlark/pkg/security ./apps/rlark/pkg/server -short -count=1`.
Set `RLARK_SECURITY_TEST_DB_DSN` to a disposable PostgreSQL endpoint for real import/concurrency tests.
Tests own unique schemas and only delete those schemas. Cover existing-table preservation, rollback, restart, stable deletion,
concurrent creation, malformed legacy data, and authentication denial/recovery.
