# Server admission and node-service sessions

## Scope

Server authenticates Agent access, resolves management scope, and publishes
credential-bound Docker/Raw node-service observations. This development-stage
protocol does not provide workload execution, Kubernetes impersonation, NodeServer
services, SSH administration, or managed deployment for service nodes.

## Package map

| Files | Responsibility |
| --- | --- |
| `sign.go`, `https_server.go` | Issue scoped credentials and authorize HTTP requests |
| `agent.go`, `cluster_management.go` | Admit Kubernetes Agents before migration and namespace/RBAC effects |
| `node_service.go`, `node_scope.go` | Resolve scope, enroll Nodes, coordinate sessions, publish observations |
| `node_service_envtest_test.go` | Real management API, mTLS and multi-process protocol acceptance |

## Interactions and contracts

Server hosts [core snapshot queries and synchronous Job restoration](../archive/README.md) behind admin mTLS.
It runs a cancellation-aware worker that rediscovers Pending operations from core PostgreSQL after restart.

Registered bastion keys use [core security storage](../security/README.md) when PostgreSQL is configured.
Server exposes admin-mTLS-only key APIs; Gateway adds its existing authenticated-role policy. These APIs do
not implement individual-user key ownership or per-Pod authorization. Revocation writes require durable storage.
Configured certificate checks bypass negative-cache entries and deny on database failure; HTTP reports `503`
and SSH rejects authentication. Established connections are not forcibly closed by revocation.
An empty revocation subject key ID matches all subjects for that certificate type/serial; duplicate writes
retain the first revocation record. Existing stored empty-subject records have the same matching semantics.

Kubernetes Agents require effective `ClusterAgent` management mode. Missing mode
on legacy Clusters means `ClusterAgent`, not runtime inference. Reuse, migration
and concurrent-create paths validate mode before registration effects; Agent HTTP
requests also check it. This is not immediate teardown of established tunnels or
revocation of direct Kubernetes tokens after a mode change.

Node-service credentials bind logical Cluster ID, Node ID, Docker/Raw runtime and
tenant (default `default`). First controlled authenticated contact may create a
Cluster explicitly in `NodeOnly` mode; existing scopes are never converted.
Each request resolves the authoritative `spec.agentNamespace`, verifies
tenant and lifecycle state, and proves Node ownership by Cluster UID and Lease
ownership by Node UID. Ownerless or foreign objects are not adopted. Names and
compatibility labels are lookup hints, not authorization.

The wire types and paths live in `pkg/apis/node_service.go`. Operational setup is
documented in [node service access](../../docs/admin-guide/node-service-access.md),
and public resource fields in the [CRD reference](../../docs/reference/crd.md).

## Key mechanisms

Routine node-service requests locate the Cluster using a synchronized informer
index on `spec.agentNamespace`, then read the candidate directly from the API.
Current UID, placement, tenant, mode and lifecycle state remain authoritative;
cached objects are not mutated or used alone for authorization. An unready or
missing cache denies the request as unavailable without a full-List fallback.
Observed ambiguous scopes are denied. An unseen concurrent duplicate can remain
undetected until the watch catches up: this is not atomic scope uniqueness.
Enrollment uses paginated authoritative listing and rechecks after creation.
Startup waits for Cluster cache synchronization. The normal three-request loop
still performs point reads and Lease writes, and durable certificate revocation
still checks storage on every request, failing closed on storage errors. No
negative TTL authorization cache or protocol batching is introduced.

Registration competes for a Node-UID-owned Lease using resourceVersion CAS. A
fresh Lease cannot be shared by competing instance IDs. Heartbeats run about
every 10 seconds; the session lasts 60 seconds without renewal. Retry of an
uncertain registration retains the same random instance ID.

The Server-owned `status.nodeServiceSessionID` is a publication digest fence,
not a credential. Reports and cleanup test Node UID, resourceVersion and session
association, updating only owned subtrees. A session replacement clears health,
backend and label/annotation-application feedback; omitted observations retain
last-known metadata without claiming freshness. Explicit empty maps replace prior
observations. Annotation feedback validates current generation, desired revision,
state and Applied-map equality; it cannot mutate control-plane annotations or
Spec. Legacy reports without annotation fields leave observation absent or
last-known, without claiming application. The JSON channel is bounded to 256 KiB.
Server receipt time, rather than Agent time,
establishes observation age. Coordination across Lease and Node is recoverable,
not a cross-resource transaction or workload execution fence.

Certificate expiry and revocation are checked on every service request, including
reused TLS connections. Configured revocation-store checks bypass negative-cache
delay and fail closed on store errors. Without that store, revocation uses the
existing Server-local expiring cache and is neither durable nor multi-Server.

## Failure and recovery

- Observed ambiguous namespace claims, mode/tenant/runtime mismatch and UID recreation deny
  access without taking over old resources. Restoring compatible authoritative
  state allows re-enrollment, not implicit certificate rotation.
- A crashed instance can hold registration for up to 60 seconds plus retry;
  graceful shutdown ends only its current session.
- Stale instances cannot publish or release a successor's session. CAS conflicts
  require rereading current objects rather than replaying stale writes.
- This has real API/mTLS and isolated single-host acceptance, not true multi-host,
  complete HA, or deployed Kubernetes role-regression acceptance.

## Dependency direction

Server depends on typed management clients, authentication and shared API types;
it does not import Agent workload execution. Agent-side retry and persistence are
documented in [the Agent package](../agent/README.md); health aggregation is owned
by [the Cluster controller](../controllermanager/cluster/README.md).

## Adding or changing an implementation

From `apps/rlark`, run `go test -short ./pkg/server ./pkg/apis`, then the focused
race tests. With installed envtest assets, run the Server tests without `-short`;
`RLARK_AGENT_TEST_BINARY` enables the additional real Agent process checks.
Exercise authorization denial, uncertain writes, UID/session replacement,
revocation and recovery, not just successful registration.
