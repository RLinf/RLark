# Core snapshots and Job restoration

## Scope

Core owns PostgreSQL snapshot queries and synchronous Job restoration. `archiveapi` owns the versioned
preview transport contract; saved resource payloads do not promise a stable business-object API.
`resourcequery` owns storage-neutral filters. Gateway depends on those contracts and its
`coreclient`, never on this package or core database implementations.

## Interactions and contracts

HTTP encoding and DTO boundaries are owned by [archiveapi](../archiveapi/README.md).

Server hosts admin-certificate-authenticated `/api/core/v1/snapshots/` endpoints. A verified privileged caller delegates
tenant scope in GET query parameters or restore POST bodies; ordinary client headers are not authorization. Gateway derives the scope from
its authenticated identity and ignores submitted scope. Core applies scope before lookup, pagination and tags.
This is privileged delegation, not independent validation of Gateway JWTs by core. Nodes retain the existing
infrastructure visibility policy. Empty delegated scopes deny access.

## Key mechanisms

`latest` uses existing `latest_*` rows; `instances` uses existing history rows. History retains the last saved
state per Kubernetes UID, not every change or an event log. No history rows are rewritten during initialization.
Collections are resource-specific; named resources use `resources/{name}/latest` and `instances/{uid}`.
Task/Node exact reads include Namespace; global collections allow cross-Namespace lookup without adopting
an ambiguous name. `resource` is a bounded observation view; `object` retains diagnostic saved CR data.
Snapshots identify kind/namespace/name/UID and a canonical JSON SHA-256 revision. Name-only latest lookup rejects
ambiguous names across namespaces. Count and page use one repeatable-read transaction; subsequent pages may drift
as observations change. Sorting appends namespace/name/UID tie breakers. Tags aggregate the full authorized set.
Only declared filter paths and order fields are supported; arbitrary JSON paths are not a stable API.

Explicit Job deletion marks the authorized latest row with `deleted_at` after checking its UID and
revision. The update compares the saved JSON again to prevent a concurrent write from changing the
target. Synchronization preserves the mark for that UID and clears it for a new instance. The
management API's `deletionTimestamp` also occurs during automatic archival and does not set this mark.
Instance history remains available. Active cleanup and snapshot deletion are separate writes. If the
second fails, the caller can refresh and delete the remaining snapshot without restoring the Job.

Restoration reads the latest Job in the delegated scope and matches its UID and content revision against the
caller's approved snapshot. Gateway owns creator authorization. The Job builder uses the creator annotations from that same in-memory observation. A stale approval returns
a conflict before the Kubernetes create. For a full Job PUT, Gateway checks the replacement spec against
the snapshot tenant’s scheduling grants and sends it as `replacementSpec` for creation. Start and PATCH
omit this field and use the saved spec for both authorization and creation.
Unknown saved desired fields and owner-referenced Jobs are rejected, not silently stripped/adopted. User custom
metadata, display-name/job-type and the creator annotations survive; runtime metadata, status, finalizers and internal resource IDs do not.
Task-template delivery names and Node Drain requests are cleared because they belong to the prior execution.
Management placement selectors use shared `nodemetadata` validation. Native Pod placement constraints
remain unchanged. Restore creates a suspended Job; Gateway checks current placement against the final
spec when resuming it. Final candidate resolution belongs to the Job controller. Internal metadata
includes reserved-domain subdomains and `skip-sync`; the public metadata contract is in the
[API reference](../../docs/api/reference.md).
The tenant comes from the source. The management API assigns a fresh target UID.

## Failure and recovery

Creation errors are returned directly; there is no operation storage or background retry. An occupied target is
not adopted, modified or deleted. After an uncertain response, callers inspect the active Job before retrying.
A successful response means Job creation completed, not that workloads run. Scheduling/readiness remain controller observations.

## Design choices

Job tag discovery expands saved `spec.tags` JSON and deduplicates values in PostgreSQL over the
entire matching authorized set. List limits/offsets do not bound the aggregation, and the tag
response has no value limit or pagination. Large Job/instance sets or high tag cardinality can
increase database CPU/memory use, query latency and response size; this is not a scalable tag catalog.
Tenant scope filters the input, but several allowed tenants produce one merged result without tenant
grouping. A future design should distinguish tenant-specific discovery from explicit cross-tenant
aggregation, support key-specific bounded queries, and evaluate an indexed tag projection maintained
by snapshot synchronization. Output pagination alone does not remove full-set JSON expansion and
deduplication costs. These are design considerations, not implemented capabilities.

The active-start route remains a Gateway resume operation. Archived restoration returns the created Job directly.
Old Server archive routes are not registered; Gateway translates its public transport into the core resource paths.

## Adding or changing an implementation

Run `go test ./apps/rlark/pkg/archive ./apps/rlark/pkg/server ./apps/rlark-gateway/... -short`.
Set `RLARK_ARCHIVE_TEST_DB_DSN` for real PostgreSQL tests using unique, disposable schemas. Cover scope,
scope enforcement, occupied targets, ambiguous identity, uncertain creates, cancellation and outage.
