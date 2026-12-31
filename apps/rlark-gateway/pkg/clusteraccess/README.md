# Cluster access

## Scope

`clusteraccess` selects a route for an authorized Cluster binding and implements restricted Kubernetes Pod log and terminal operations. Server-specific proxy routes remain in the Gateway.

## Interactions and contracts

`httpapi` resolves management objects, retains a per-request snapshot and supplies the revalidation callback. `appdata` implements `Store`; profile reads exclude credential bytes. For REST and SPDY the client pins the first matching explicit IP or, with `*`, the first eligible DNS answer. TLS verifies the original server name unless the kubeconfig explicitly skips verification. Direct terminal transfers use separate exec streams and a serialized browser writer.

## Key mechanisms

Each Gateway caches up to 128 clients for its immutable endpoint policy. Keys include Cluster UID, agent namespace, profile ID, mode and revision. Every credential replacement advances the profile revision. Concurrent builds share a slot and verify the snapshot before publication. Clients expire ten minutes after publication. Hits affect eviction order but do not extend the address pin. Expiry closes idle connections without replaying requests or interrupting active streams. Without a wildcard or an eligible explicit pin, endpoint validation fails before DNS lookup. No negative lookup or route outcome is cached.

The maintenance worker reconciles profile snapshots against a complete management Cluster list on startup and every 15 minutes. It records the first confirmed absence using database time. A later observation at least 24 hours after that mark removes only the matching instance, ID and revision. Reappearance clears the mark. Listing errors leave records intact. The application database commits the change audit row in the same transaction as each management mutation and automatic deletion.

## Failure and recovery

Only the initial profile lookup permits Relay on a storage outage. Missing instance evidence, stale snapshots and failed direct connections stop the selected operation. Editing a profile invalidates its revision. A successful Pod check is not an atomic precondition on a Kubernetes subresource.

Direct sessions revalidate every 15 seconds and before file operations. With tenancy enabled, `httpapi` reads the original tenant, account and active membership directly from storage and requires `resource.execute`. Explicit rejection ends the session. Only periodic checks retry a deadline, network operation error or Kubernetes 5xx once after 250 ms, with a five-second budget per attempt. Repeated failure closes the session. File operations and commands are never replayed. Rejected upload bytes are discarded through the end marker rather than forwarded to the shell.

## Adding or changing an implementation

Run `go test -race ./pkg/clusteraccess ./pkg/httpapi ./pkg/appdata` from the Gateway module. Set `RLARK_GATEWAY_TEST_DB_DSN` to a temporary PostgreSQL database for migration and concurrency tests. Verify log, terminal and file behavior against a real Kubernetes API before release.
