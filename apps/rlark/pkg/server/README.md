# Server admission and node-service sessions

## Scope

Server authenticates Agent access, resolves management scope, and publishes
credential-bound Docker/Raw node-service observations. This development-stage
protocol provides scoped UniversalPod access for opt-in Docker execution preview,
not Engine effects, Kubernetes impersonation, NodeServer
services, SSH administration, or managed deployment for service nodes.

## Package map

| Files | Responsibility |
| --- | --- |
| `sign.go`, `https_server.go` | Issue scoped credentials and authorize HTTP requests |
| `agent.go`, `cluster_management.go` | Admit Kubernetes Agents before migration and namespace/RBAC effects |
| `node_service.go`, `node_scope.go` | Resolve scope, enroll Nodes, coordinate sessions, publish observations |
| `universalpod_execution.go` | Authorize node-bound intent reads and identity-fenced observation publication; never call Engine |
| `node_service_envtest_test.go` | Real management API, mTLS and multi-process protocol acceptance |

## Interactions and contracts

UniversalPod access uses the node certificate, current Lease/session and a fresh
execution-enabled Docker service report. List, Get and publication each prove
tenant, Cluster/Node incarnation and typed target ownership. Server stamps receipt
time; publication rejects stale generations/runs and protects terminal results.
Nodes receive no namespace-wide management CRUD rights. The non-atomic boundary
between authorization and Engine effects is described in [node execution](../execution/node/README.md).

Server hosts [core snapshot queries and synchronous Job restoration](../archive/README.md) behind admin mTLS.
It runs a cancellation-aware worker that rediscovers Pending operations from core PostgreSQL after restart.

Server accepts [key-management requests](../security/README.md) over admin mTLS. For a registered key, the login must contain one opaque login name and one tenant ID separated by `@`. Signature verification binds the exact registration, tenant and fingerprint. Authentication events are separate from channel authorization. Server makes up to three attempts within two seconds to persist a successful authentication. A failure is logged and leaves the authentication outcome unchanged.
The Server binds the authenticated tenant to the SSH session. Issued guest certificates select the default
tenant. Domain certificates authorize their existing Domain relay separately. Revocation writes require durable storage.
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

Kubernetes Node inventory, enrollment, metadata relay and Worker reads use a
separate HTTP connection pool for the cluster Agent tunnel. Worker reads include
GETs for individual Pods, their logs and namespaced events. A node Agent's
permissions do not cover Pod logs or listing and patching Nodes. If the cluster tunnel is unavailable
the proxy returns a gateway error. A subsequent request can use a reconnected
cluster Agent without reusing a fallback node Agent connection.

## Key mechanisms

The SSH guest menu shows running, UID-bound management Pod reports in the selected tenant. Each report must
refer to its current Task controller in the Agent's management namespace. The Task and report must agree on
tenant identity, and the native workload must be in the tenant's data-plane namespace. Selecting a menu entry
opens its namespaced terminal. Registered-key sessions re-read the credential and policy on each target selection and before opening a stream after an Agent wait. For Kubernetes Ray v1 Tasks with a current observed generation and one valid SSH v1 declaration, the declared port (default 22) and the menu use the login selector. Other ports on that workload use the forwarding selector. Unsupported or ambiguous declarations deny access. The reserved authorized-key label is computed from the verified parent Task and matched key, ignoring any Pod-supplied value. Exec also requires this exact key in the Task because it bypasses the Worker SSH handshake.

A ProxyJump channel requires an unambiguous native Pod name. Server forwards the stream through the Cluster Agent to the Kubernetes Pod port-forward
subresource. Arbitrary destinations and host-network Pods are unavailable. The Agent must have access to
read Pods and open `pods/exec` and `pods/portforward`. Server checks the native Pod UID and tenant before
opening either stream and again before releasing it to the SSH client. A changed or incomplete workload
identity makes the target unavailable until the Agent reports its current incarnation. SSH key registration grants
tenant-level bastion access. Injected keys are checked by the workload SSH service independently.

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

- Before opening WebTerminal or a bastion connection to a Worker, Server waits
  up to 10 seconds for the owning Cluster Agent session, subject to the caller's
  deadline. If the wait expires, WebTerminal closes with WebSocket code `1013`.
  Bastion connections use one session for both native Pod checks and the stream.
  Server never substitutes a Node Agent or replays a terminal or port-forward
  request after a disconnect.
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
