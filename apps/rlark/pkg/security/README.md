# Core SSH key storage

## Scope

Core owns registered bastion public keys. This package defines public-key and synchronous certificate contracts, strict legacy parsing,
and PostgreSQL persistence over the existing `ssh_user_keys` table. Resource snapshots and certificate
revocations remain in the same core database; this package does not move them to Gateway.

## Interactions and contracts

The admin-mTLS [Core API](../../docs/api/reference.md) serves tenant credentials through either a Kubernetes Secret or PostgreSQL. Gateway owns the personal device configuration. Core treats the manager JSON as opaque and uses the access policy for channel authorization. Other trusted managers can use the same API without Gateway.

## Key mechanisms

A stable record ID and tenant identify the credential. Parsed public key bytes select one credential for the requested login. Comments survive storage. A unique fingerprint per tenant prevents duplicate registration. PostgreSQL uses repeatable-read pagination and row locks for configuration changes. Secret writes retry with the current resource version. Both backends check the configuration version for replacement and deletion. An optional manager reference enforces scoped uniqueness.

A successful authentication advances a timestamp and IP together if the tenant, record ID and fingerprint match. Replays and older observations leave both fields unchanged. Replacement preserves the summary only for the same material. Configuration versions and update times are independent of observed use. The Secret catalog uses the `rlark.io/ssh-keys.v2` annotation and is subject to the Kubernetes annotation size limit. A write first validates the complete legacy catalog and converts it to that single representation.

Server startup serializes schema initialization and Secret import. A missing table imports the reserved
default Secret. An existing table assigns unscoped rows to `default` and retains their IDs and metadata.
The one-time scoped import discovers Secrets in the management namespace by `rlark.io/ssh-key-store=true`.
Each business Secret has the name `rlark-ssh-keys-<tenant-id>`, the matching `rlark.io/tenant-id`,
an Opaque type and no deletion timestamp. Historical `rlark-ssh-keys` can omit both labels.
The database records successful import in the same transaction as the registrations. Duplicate key
content within an imported tenant, malformed material, conflicting ownership or unavailable source data
rolls back the import. Restart retries an incomplete import and preserves later key deletions.
Tenant identity is independent of Namespace placement.

Typed certificate profiles allow only their matching payload. For managed `agent` and `node-service`
issuance, Server stores queryable public metadata before delivery. Unscoped bootstrap issuance creates
no record. Node-service private keys are delivered only in the issuance response. Gateway stores Agent
deployment bundles separately. Retrying can issue another certificate.
Explicit exact/any revocation matching maps to the existing revocation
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
See the [upgrade guide](../../docs/admin-guide/upgrade.md) for operator steps. Deletion denies new Pod channels on existing SSH connections. Open streams and workload keys remain unchanged.

## Dependency direction

Server consumes this service. Gateway uses Server HTTPS APIs or the shared Secret implementation. PostgreSQL access stays in Server.

## Adding or changing an implementation

Run `go test ./apps/rlark/pkg/security ./apps/rlark/pkg/server -short -count=1`.
Set `RLARK_SECURITY_TEST_DB_DSN` to a disposable PostgreSQL endpoint for real import/concurrency tests.
Tests own unique schemas and only delete those schemas. Cover existing-table preservation, rollback, restart, stable deletion,
concurrent creation, malformed legacy data, and authentication denial/recovery.
