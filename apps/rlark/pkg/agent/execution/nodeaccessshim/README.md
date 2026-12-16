# Scoped node execution access

## Scope

Internal, session-bound adaptation from trusted distributed Store to `NodeAccess` and
`Authority`, with an explicitly mounted private HTTP handler/client. It is not node enrollment, a new session protocol or production
Agent registration. Production certificate/Lease and execution-policy adapters remain required;
tests inject a session resolver and an independent backend.

## Interactions and contracts

Trusted assembly supplies a pinned session ID, Tenant/Cluster/Node identities and Runtime
registration. The injected resolver validates the credential and current session against
authoritative state on every operation. A different session, Cluster UID, Node UID or Runtime
is rejected, not silently adopted. Session IDs are opaque identities here, not bearer tokens;
credentials stay in the resolver and must not enter assignment records.

List returns only this node incarnation's Runtime targets; Get and Publish independently
enforce the same ownership. The adapter revalidates sessions after reads. Read access does not
grant execution: Execute and Cleanup are independent current grants, default false. Check
validates the requested action against stopped intent; publication requires the corresponding
grant. Revoking Execute need not revoke Cleanup. Unschedulable policy is the resolver/placement
adapter's responsibility; this package does not infer it from node health or session validity.

Publish accepts observation data and preconditions only, never a replacement Assignment.
It re-reads current state, checks scope and session, compares store resourceVersion, assignment
UID and desired version, stamps server receive time and validates the observation before CAS.
Node-supplied timestamps are ignored. Duplicate/late publications with old tokens conflict.
Absence for a running target does not confirm cleanup.

## Failure and recovery

The private HTTP protocol uses `/v1/targets`, `/v1/target?key=...`, `/v1/check` and
`/v1/observation` beneath an assembly-selected prefix. An injected AccessFactory authenticates
every request and returns pinned access. The client implements NodeAccess and Authority using
an injected HTTP transport that owns TLS, credentials and timeouts. Target responses carry
opaque resourceVersion separately from assignment JSON; clients validate complete targets.
Write requests reject unknown fields and trailing JSON and are bounded to 1 MiB. Errors expose
only typed domain codes, not storage/credential/backend error messages. Canceled transport
requests retain their error chains. HTTP is allowed for isolated fixtures; deployment must
provide an authenticated protected transport. No production Server route or CLI flag enables
this protocol, and the fixture authenticator does not establish certificate/Lease acceptance.

Session replacement requires newly bound access. Node object recreation cannot inherit the
old object's targets; Cluster object recreation has a separate key space. No migration, record
adoption or permission fallback is implemented. Errors remain errors, never successful empty
reads. This adapter's cooperative checks are not a transaction with session state or backend
effects; production fencing and exclusion remain separate responsibilities.

## Dependency direction

Imports distributed contracts and neutral runtime/fault packages. The core imports no shim.
Store implementations and authenticated session resolvers are injected without constructor I/O.

## Adding or changing an implementation

From `apps/rlark`, run `go test -race ./pkg/agent/execution/...`. Cross-layer tests in
`kubernetesstoreshim` cover scoped access, same-name isolation, independent grants, session
replacement, observation-only publication and server time, including actual Host/Coordinator
execution through this adapter. They do not establish production authentication or real backend
support. Use existing node-service authentication/Lease semantics when implementing transport;
do not derive identity or grants from node-supplied fields.
