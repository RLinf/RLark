# API Reference

## Cluster access (preview)

The administrator routes under `/api/v1/clusters/{cluster_id}/access` manage one profile per Cluster UID. On first save use `expectedProfileID: null` and `expectedRevision: 0`. Read the latest metadata after a conflict. Saving does not enable Direct. Manual testing does not run a command or change the mode.

New Pod log and terminal requests use Relay on missing configuration or initial lookup failure. After Direct is selected, failures are reported without replay. Agent offline status alone does not block verified targets. Log retrieval allows 1,000 tail lines, 4 MiB per Pod and 32 MiB in aggregate. See [deployment](../deployment.md).

Direct terminal downloads require absolute paths. Uploads also accept `./filename` in the container's default working directory, where the single filename matches `[A-Za-z0-9._-]+` and is neither `.` nor `..`. The limit is 16 MiB per file. Send `file-upload-end` after the binary frames even for a rejected upload. Ordinary transfer failures return `file-transfer-done` with `success: false` without closing the shell. Failed authorization or target revalidation and loss of framing can close the session.

The authoritative contract for the Gateway HTTP API is the OpenAPI document [`swagger.yaml`](swagger.yaml). This page is a grouped guide to that document: it explains what each resource group is responsible for, points to the authoritative schema, and keeps the contracts that OpenAPI cannot express. For copyable requests, see [API Examples](examples.md). For the CRD field schemas served by the management API, see the generated [CRD API Reference](../reference/crd.md).

## Why swagger.yaml is authoritative

Gateway's OpenAPI consistency checks validate documented operations against registered routes in both directions. Undocumented routes are restricted to a shrink-only exemption baseline; obsolete exemptions fail validation. Schema references and the error-code enum are checked as well. See the [Gateway package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/README.md) for the implementation and validation procedure.

The baseline is not empty. Groups marked **OpenAPI** below have their parameters, request bodies, responses, and error codes verified against the router. Groups marked **Exempt** are not described by the document; their supported contract is recorded on this page, with implementation details in the [Gateway package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/README.md).

## Authentication and authorization

Except for `POST /api/v1/auth/login` and `/metrics`, Gateway routes require the login JWT. HTTP clients send `Authorization: Bearer <token>`. The Pod terminal also supports browser authentication during the WebSocket handshake. Tokens expire after 8 hours by default; configure the lifetime with `--jwt-token-ttl`. A missing or invalid token returns `401`; an authenticated `user` calling an admin-only route returns `403`.

Admin-only operations are Node and Domain mutations, Node and Cluster lifecycle actions, data-plane node management, upgrade jobs, all certificate and Addon routes, and system configuration updates. Both roles can read system configuration. Personal SSH key operations also check tenant and account scope.

For Job, Workflow, Task, and Pod routes, the platform administrator has read-only access to workload records, including across tenants. Workload mutations, Job start, the Pod terminal, and the Task TensorBoard proxy return `403 FORBIDDEN` for that account. This also applies when the operator selects a tenant or Gateway runs without an application database.

For tenant members, an out-of-scope `?tenant=` filter or create body returns `403`, and a named workload outside their scope returns `404`. See [Tenant scope enforcement](../developer-guide/api-conventions.md#51-tenant-scope-enforcement) for capability and ownership checks. StorageClass declarations and bucket operations use the authorization rules in [Storage](#storage). Image registries and SSH keys are scoped to the selected tenant.

Path parameters are written as `{name}`; Gin uses the equivalent `:name` syntax in the router. Namespaced CRD routes require the `namespace` query parameter.

## Resource groups

| Group | Responsibility | Contract |
|-------|----------------|----------|
| Jobs | Job CRUD, start, log queries, and log label values. `/jobs/tags` is exempt. | **OpenAPI** |
| Tasks | Task CRUD. The TensorBoard reverse proxy is exempt. | **OpenAPI** |
| Nodes | Node CRUD plus `drain`, `undrain`, `uncordon`, `recover`, and `patch-annotations`. `patch-labels` is exempt. | **OpenAPI** |
| Clusters | Cluster summaries, explicit NodeOnly scope creation, plus `cordon`, `uncordon`, `drain`, `undrain`, `delist`, `delete`, and `restore`. | **OpenAPI** |
| Data-plane nodes | Admin-only inventory of data-plane Kubernetes nodes, including unmanaged ones, and per-node `manage`/`unmanage`. | **OpenAPI** |
| Upgrade jobs | Admin-only UpgradeJob listing, creation, read, and deletion. | **OpenAPI** |
| Images | Image catalog listing under `/api/v1/images`. | **OpenAPI** |
| Gateway metrics | `GET /metrics` in Prometheus text format, served by the metrics listener rather than `RegisterRoutes`. | **OpenAPI** |
| Workflows, Pods, Domains | CRD routes shaped like the Kubernetes representation of the resource. Pods add `events` and a WebSocket `terminal`. | **Exempt** |
| Authentication and identity | `POST /api/v1/auth/login`, plus the read-only `/api/v1/users` and `/api/v1/tenants` routes the console uses to resolve the caller, and the administrator user creation and deletion routes under `/api/v1/users`. | **Exempt** |
| SSH keys | Personal SSH key list, create, rename and delete under `/api/v1/ssh-user-keys`. The `/directory` collection lists the caller’s selectable personal keys. | **OpenAPI** |
| Certificates | Admin-only agent certificate listing, read, and signing. | **Exempt** |
| Node-service certificates | Admin-only single-response credential issuance for one Docker/Raw node in an existing NodeOnly scope. | **OpenAPI** |
| Image registries and system configuration | Registry credential records and the `ssh`, `log`, and `deployment` configuration categories. See [below](#image-registries-and-system-configuration). | **Exempt** |
| Storage | StorageClass declarations, the provider catalog, and bucket file operations. See [below](#storage). | **Exempt** |
| Addons | Addon catalog reads and per-cluster Addon installation under `/api/v1/addons`, `/api/v1/installed-addons`, and `/api/v1/clusters/{cluster_id}/addons`. | **Exempt** |
| API reference metadata | `GET /api/v1/api-reference` returns localized section titles, endpoint methods and paths, descriptions, and response examples. The Web UI uses it instead of maintaining its own endpoint list. | **Exempt** |

## Contracts outside the OpenAPI schema

In Tenant MVP, `GET /api/v1/users/me` includes `peerAdminManagement: true` when the membership store supports transactional administrator role changes. Check the active tenant's `member.write_admin` capability to determine whether the signed-in account may use them. An absent flag means the client cannot assume peer management is available. The role request, eligible member projection and conflict reasons are defined in the [membership API](swagger.yaml).

If a node release returns `409` with `details.reason=node_in_use`, stop the tasks occupying or reserving the node and retry once their workloads have cleared. The node stays assigned until release succeeds.

When tenant creation returns HTTP 409 with `details.reason=tenant_name_taken`, choose another tenant name. Name matching for this conflict ignores case.

The global directory identifies each account with an immutable `id` and a unique `username`. A membership uses `subjectId` for that same account ID and its own `id` for role changes. A membership’s `username` is its tenant-local login and display name. A member or administrator can share that name with someone in another tenant. Signing in as `name@tenant` selects the membership before the password is verified. Password changes and workload ownership use the account ID.

A tenant-bound session omits `defaultTenantId` and does not read account preferences. An unbound profile includes the saved default only for an active membership in a tenant that is neither deleting nor deleted.

A tenant-bound profile exposes the local name as `tenantUsername`. The entries in `GET /api/v1/users/me`’s `tenants` array carry the corresponding membership names as `username`. An account rename applies to the bound or explicitly selected membership. An unbound request without a tenant selection changes the global directory name. The seven-day interval between changes applies to the account.

Only active directory accounts can receive a password reset. Missing, disabled and deleted accounts return HTTP 404. The platform operator can reset an account using `POST /api/v1/users/by-id/{userId}/reset-password` with the member’s `subjectId`. The legacy name-based route requires a global directory username. A name matching only a single membership alias returns HTTP 404. The route returns HTTP 409 with `details.reason=ambiguous_username` when directory and membership names identify more than one account.

### Domain identity

Creating a business Domain through the Gateway assigns an immutable `dm-<16 lowercase hexadecimal digits>` ID to both `spec.id` and `metadata.name`. The optional name submitted on creation becomes the `rlark.io/display-name` annotation. To rename the network for users, patch that annotation using the returned ID. The Kubernetes name, Job references and existing DomainPeers retain their identities. A recreated Domain has a different Kubernetes UID and cannot claim peers owned by the previous instance.

Gateway deletion of the platform `default` Domain or a tenant default Domain returns `409`. This guard applies to Gateway requests. Set management API permissions separately for principals with direct Kubernetes access. See [default network provisioning and legacy migration](../admin-guide/network-security.md).

### Server Domain credential policy

The Server's administrator-only `POST /api/core/v1/certificates/domain-policy`
accepts `domainID` and `clusterID`; success returns `publicKeys`, `deniedKeys` and
`disabled`. This is a Server API, not a Gateway route. Invalid requests return
`400`, non-administrators `403`. Configuration failures return `422` with
`{"error":"Domain credential policy configuration requires correction","reason":"..."}`.
Reasons are `InvalidCA`, `CAConflict`, `InvalidFingerprint`, `ClusterAmbiguous`,
`ClusterUnresolved`, `PeerOwnershipUnproven`, `InvalidPeerCredential` and
`DomainUnavailable`. Backend/API failures return `503` with
`{"error":"Domain credential policy unavailable","reason":"PolicyUnavailable"}`.
Responses do not expose internal error strings or key material. Recovery procedures
are in [operations](../admin-guide/operations.md#domain-ssh-credentials-and-emergency-denial).

### Domain credential-policy condition

Domain `status.conditions` includes `CredentialPolicyReady`, describing the last
peer-policy maintenance pass, not network connectivity or immediate session
revocation. `True` / `PolicyApplied` means the pass completed, including any
required credential renewal and stale-peer cleanup. A disabled peer retaining a
denied credential is an expected policy result, not proof of usable credentials.

`False` with a policy configuration reason means input requires correction;
`False` / `PolicyReconcileFailed` means a transient policy, signing, validation or
peer-write/cleanup failure. A failed pass can have published policy successfully
to some peers; the condition is not an all-or-nothing publication indicator.
Configuration-only failures receive periodic rechecks, while transient or mixed
failures use error backoff. Successful maintenance restores `True`.

`False` / `PodIdentityConflict` means multiple routable Pod reports claim the
same local identity. Allocations and routes remain unchanged; policy/credential
maintenance for existing peers is still attempted. This blocking reason takes
precedence if that maintenance also fails; controller errors retain both failures.
The condition records the current generation and returns to `True` after the
conflict is resolved and maintenance completes. Conflict retries use error backoff.

Consumers must compare this condition's own `observedGeneration` to Domain
`metadata.generation` to detect stale results; do not substitute the top-level
`status.observedGeneration` or the `Validated` condition. `Validated` describes
CIDR validation independently. Operational recovery is described in
[operations](../admin-guide/operations.md#domain-reconciliation-and-address-changes).

### General contracts

These hold regardless of group and are not expressible as OpenAPI operations or schemas:

- When creating a Job, the Gateway stores the submitted `metadata.name` as its display name and returns a generated `jo-<16 hexadecimal characters>` resource ID in `metadata.name`. Use the returned ID for subsequent Job API requests.
- The Gateway router does not expose CRD status subresource routes. Status is returned as part of the normal resource representation.
- Certificate revocation requires core PostgreSQL; see [security contracts](#image-registries-and-system-configuration).
- `GET /api/v1/rlinf.io/v1alpha1/pods/{name}/terminal` upgrades to a WebSocket. A browser can send its selected tenant ID in the `tenant` query parameter. An explicit `X-RLark-Tenant` header takes precedence. The Gateway checks tenant access, execute capability and Worker creator ownership before upgrading.
  - The console sends `auth=tab` and offers `Sec-WebSocket-Protocol: rlark.terminal.v1, rlark.bearer.<JWT>` in that order. Gateway selects only `rlark.terminal.v1`. Keep the token out of URLs and treat the protocol request header as a credential.
  - A missing offer with `auth=tab`, an invalid offer, or an offer combined with `Authorization` returns `401`, even with a valid cookie. Clients without the marker or a protocol offer can use an explicit bearer header or, in its absence, the login cookie.
- `/api/v1/rlinf.io/v1alpha1/tasks/{name}/tensorboard/{path}` is an opaque reverse proxy to the TensorBoard sidecar and accepts every HTTP method.
- `patch-labels` and `patch-annotations` relay directly to the data-plane Kubernetes Node through the Server proxy; neither mutates a management CR. The annotation request and response contract is in [`swagger.yaml`](swagger.yaml).

## Cluster management

The summary fields and their semantics are defined by `ClusterInfo` in
[`swagger.yaml`](swagger.yaml); management resource fields are defined by the
[CRD reference](../reference/crd.md). Server enforces management-mode compatibility
before Agent registration effects and on subsequent authenticated HTTP requests.
NodeOnly excludes Kubernetes placement and drain/recovery even if a direct API
writer sets Phase Online. Only the opt-in UniversalPod Docker preview accepts
explicit node placement. `/certificates/agent` issues unified Kubernetes Agent
credentials; `/certificates/node-service` issues scoped Docker/Raw credentials.
For provisioning procedures, see [node service access](../admin-guide/node-service-access.md).

### Node-service provisioning

`POST /api/v1/clusters` creates an empty ClusterAgent or NodeOnly scope without
credential, Secret, Node, Namespace or deployment effects. Mode is explicit and
creation does not depend on signing configuration. Its typed request and failure
contract are in the Swagger artifact; the NodeOnly-specific route remains compatible.

The request and response fields for `POST /api/v1/clusters/node-service` and
`POST /api/v1/certificates/node-service` are defined in [`swagger.yaml`](swagger.yaml).
Both require an administrator JWT.
Node-service signing validates the returned client certificate against the Server
client CA. The response `ca_cert` is the Server TLS CA used by the Agent to verify
outbound HTTPS; it need not be the client certificate's signing CA. Both CA Secrets
must be readable and contain valid certificates before Gateway calls the signer.

Administrators have global tenant access, but
the explicit credential tenant must match the authoritative Cluster and existing
Node. Tenant identity is not inferred from the namespace. Cluster summaries expose
the current UID and tenant for clients to select an instance, not to grant authority.
Summary `id` is the Cluster CR name used for cluster routes. `clientId` is the
logical signing `client_id` whose canonical scope is `rlark-<client_id>`; Gateway
returns it only when the validated canonical `agentNamespace` yields a valid ID and
no `agentNamespaceConflict` is present. Clients use `clientId` for signing and
stored Agent material and must not assume a relationship between it and the Cluster
CR name; when an older Gateway omits it, only a controlled parse of a canonical
`rlark-<client_id>` `agentNamespace` is acceptable, never deriving it from `id`.

Scope creation does not adopt an existing Cluster, convert its mode, create a Node
or deploy an Agent. Signing requires an existing unique scope and checks its UID,
tenant, mode and lifecycle before and after the Server call, together with existing
Node identity and ownership. These reads are not an atomic transaction, reservation
or permanent Cluster-UID binding in the certificate. Server still validates access
at first contact and subsequent requests; a signed credential is not enrollment.

Private keys are Server-generated and delivered only in the successful response.
Gateway does not store them, provide a retrieval route or transparently retry signing.
The response is `no-store`; clients must protect downloaded material and use HTTPS.
The request ID is correlation, not deduplication. Repeating a POST can issue another
credential and does not revoke the old one. After an uncertain signing result,
check current state and make an explicit decision before issuing a new credential.
There is no signing receipt or CSR API in this workflow. Known Server refusal is
distinguished from unconfirmed issuance in `details.signingResult`; sensitive
upstream error bodies are not returned. Existing Kubernetes Agent signing remains separate.

For registered service nodes, Gateway rejects identity/runtime mutations and
unsupported workload operations. Direct management API writes cannot grant
credential-bound authorization or execution. The single-edit relays are not
durable intent; their write boundaries are defined below. Mechanisms are documented in the
[label reconciler](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/node/README.md).

## Node metadata write boundaries

### Effective descriptions and placement

For city/region, reads check management annotations, legacy management labels,
then observed labels by **key presence**. GPU/device model reads check those same
sources for the dedicated key before the generic `rlark.io/model` fallback.
An empty string stops fallback; deleting the annotation restores legacy reads.
Backend label/annotation displays remain Status-only. These effective-description
rules apply to Gateway aggregation and Job matching; console grouping limitations
are documented in [Clusters and Nodes](../user-guide/clusters-nodes.md#node-categories-and-visibility).

| Management annotation key | Value |
| --- | --- |
| `rlark.io/city`, `rlark.io/region` | Text description |
| `rlark.io/gpu-model`, `rlark.io/device-model` | Dedicated hardware model description |
| `rlark.io/node-category-cloud`, `rlark.io/node-category-edge`, `rlark.io/node-category-robot` | `true` or `false` |
| `rlark.io/model` | Legacy generic model fallback; use dedicated keys for new configuration |
| `rlark.io/node-category` | Legacy comma-separated `cloud`, `edge`, `robot` values; use boolean keys for new configuration |

Any canonical cloud/edge/robot boolean annotation selects that complete group:
`true` selects, `false` deselects, absent members are unselected. Otherwise the
first map containing category keys is used (annotations, labels, observed labels);
legacy enum and boolean forms are combined only within that map. Invalid values
are reported, not replaced by another source. To save an explicit complete category
selection through the API, write all three boolean annotations together. The
Gateway validates individual submitted values; it does not fill absent members.
The legacy value `other` is not a supported category in this resolver. An unchanged
legacy value may remain stored, but category resolution reports invalid input.

Job placement reads only registered descriptions with these compatibility rules;
other keys match observed native labels, not arbitrary annotations or desired Spec.
Comma alternatives are trimmed, deduplicated and ORed within a key; keys are ANDed.
Empty entries in multi-value sets are invalid. A missing key does not match `""`.
Native Pod selectors and required affinity keep native semantics.

The Job controller restricts generated Pod templates to matching native Node names
using required affinity `metadata.name`, conjoined with every existing affinity
branch. Names are not hostname values or UID fences. Direct Tasks must use native
placement; unresolved management descriptions are rejected by Agent compilation.
Running Tasks retain resolved placement on description/health changes; pending
dispatch and explicit restart/resume reevaluate candidates. No candidates blocks
dispatch rather than dropping restrictions. Taints, capacity and inter-Pod affinity
remain Kubernetes scheduler decisions; same-name native replacement still requires
fresh discovery and cannot be fenced by Pod name affinity alone.

### Writes and enrollment

Node keeps the existing metadata, desired Spec and observed Status label/annotation
maps. Kubernetes discovery writes native values only to the observed maps, except
for the management `rlark.io/enabled` query projection and the configured
`rlark.io/agent-type` index. It does not copy native tenant, cluster or description
keys into management metadata. Ambiguous legacy management values remain intact.

Gateway Node create/update/merge-patch operations enforce these key rules:

- Authenticated creation stamps `rlark.io/tenant-id` and `rlark.io/created-by`.
  Other system metadata cannot be initialized through ordinary resource creation.
- Ordinary edits cannot change or delete reserved-domain metadata keys or
  `skip-sync`, including by replacing a map. Unchanged legacy values are accepted.
- Management annotations permit city, region, GPU/device model, legacy model and
  the existing category keys. New boolean category values must be `true` or `false`;
  enum values must be supported categories. These edits do not configure the backend.
- Nonempty caller-supplied Node UID/resourceVersion must match the current object;
  a stale value returns HTTP 409, rather than being replaced with a fresh version.
  Gateway binds merge patches to the UID/version it validates. Callers that omit
  preconditions do not get protection against changes before that Gateway read.
- Controller status cannot be supplied at creation or altered through ordinary
  Node writes. Direct management API access still requires separately configured
  authorization/admission; Gateway validation is not that API's security boundary.

The `patch-annotations` request, limits, validation and responses are authoritative
in [`swagger.yaml`](swagger.yaml). The exempt `patch-labels` endpoint is
`PATCH /api/v1/rlinf.io/v1alpha1/nodes/{name}/patch-labels?namespace=<ns>`;
its body contains only a nonempty `labels` map with string values or null deletion
markers. Success returns `success`, `agentId` and `nodeName`, not an updated
management Node. It patches native labels once, not Spec, under these restrictions:

- Set and null-delete operations reject reserved domains (`rlark.io`,
  `kubernetes.io`, `k8s.io` and subdomains), invalid keys, non-string values and
  `skip-sync` with HTTP 400. A forbidden entry rejects the entire request.
- Keys in current Spec or a valid persisted native ownership record return HTTP
  409, including keys awaiting release after removal from Spec. Corrupt, incomplete
  or foreign ownership records also block the relay; it does not delete them.
- The owning Cluster is the unique object whose `spec.agentNamespace` equals the
  management Node namespace, not a Cluster with the same name. Tenant, management
  mode and deletion/delisting state must permit Kubernetes editing.
- A missing or different observed native UID returns HTTP 409. Gateway reads the
  native Node, rechecks management state and scope, then sends native UID and
  resourceVersion with the patch. Native patch errors are returned to the caller.
  These checks do not make the two APIs atomic: a new management intent can still
  race after the final check, and an uncertain native write needs a fresh read.

The UI label editor retains this single-edit path. Spec label/annotation editing
and application feedback controls are not exposed in the current UI.

## Node annotations

The authoritative annotation fields, validation budget and application feedback
are defined by `NodeSpec`, `NodeStatus` and `NodeAnnotationsStatus` in
[`swagger.yaml`](swagger.yaml) and the [CRD reference](../reference/crd.md).
Control-plane `metadata.annotations` is independent of backend intent and
observations. Kubernetes discovery does not import backend annotations into that
metadata, including on first registration. Ambiguous legacy metadata is retained,
not automatically adopted or removed. `patch-annotations` performs a one-shot
native edit; continuous maintenance uses Spec. See the [annotation procedures](../admin-guide/nodes.md#continuously-maintained-backend-annotations).

Annotation feedback distinguishes invalid desired input from persisted ownership
conflicts and backend failures. The `NodeAnnotationsStatus.reason` descriptions in
[`swagger.yaml`](swagger.yaml) define these classifications; invalid input calls
for correcting Spec, not taking over backend ownership.

## Image registries and system configuration

### Snapshot and restoration services

These opt-in endpoints are preview contracts. Saved `object` payloads are typed-resource observations for
compatibility and diagnostics, not a stable business-object API or database-row contract.

`--core-archive` selects core snapshot reads. Legacy nonempty Gateway `--db-config` also selects this service;
Gateway does not open or read that database file. Unavailable core returns `503`, not active-state fallback.
Existing list/detail routes adapt the `latest` snapshot view. `POST /api/v1/snapshots/query` takes `kind`, `view`
(`latest` or `instances`) and `filters` (`limit` 1–500, nonnegative `offset`, optional `namespace`, `fields`,
`labels`, `tags`, `order`). Field entries use `path/op/value`, labels `key/op/value`, tags `key/value`.
Supported fields are `status.phase`, `metadata.name`, `metadata.uid`, `spec.domain`; fields support `=`/`!=`.
Order supports `name`, `namespace`, `created_at`, `uid`, `status.phase` with `asc`/`desc`.
Labels support `=`/`!=`/`in`; tags support Job key/value pairs (OR within one key, AND between keys).
Unknown fields/order are rejected with `400`. Count and page share a consistent read; separate pages may drift.
Responses include `ref` (kind/namespace/name/uid), `tenant`, `revision` and saved `object` per item. Snapshots
are not active state; instance history contains the last saved state per UID, not every change.

Core restore synchronously creates a **suspended** Job under the same name with a new UID and returns
it with `200`. Scope is server-derived. Owner-referenced Jobs and unsupported saved desired fields
are rejected. Existing targets are not adopted or overwritten. Creation failures are returned directly;
there is no persisted restore operation, status query or background retry. After an uncertain response, inspect
the active Job before retrying. Creation success does not mean workloads are running.
Task management placement selectors in the spec being restored must satisfy the [Node selector contract](#effective-descriptions-and-placement).
With the tenant store enabled, Gateway checks the **final** placement against current scheduling grants for the Job tenant before restoration and start. Automatic placement without an authorized candidate and explicit selectors matching unauthorized or ambiguous Nodes return `403`. A stop-only patch on an active Job needs no Node grant. It checks Cluster ownership and availability,
Node scheduling and capabilities, and native Pod constraints. No eligible
candidate returns `409` without starting the Job; failure to read Clusters or Nodes during this check returns `503`. Tasks without management selectors retain controller-time placement.
This preflight is not a capacity reservation or a guarantee of scheduling. Restore preserves native Pod placement
constraints and leaves final candidate resolution to the Job controller.
Internal metadata, including reserved-domain subdomains and `skip-sync`, is not replayed; user custom
metadata, display-name/job-type fields and the saved creator annotations are retained.

`POST /jobs/{name}/start` resumes an active Job, restoring it first if archived. `200` returns the result of the start write.
If a controller updates status, finalizers or managed fields during startup, Gateway can retry the write on the same Job UID
up to four times. Each retry reads the latest version and repeats ownership, scheduling and placement checks.
Gateway restores at most once per request. A concurrent spec or user metadata edit, a replacement Job or
a persistent version conflict returns `409`. Refresh the Job and check its configuration before starting it again.

With Job archive reads enabled, `DELETE /jobs/{name}` checks the latest snapshot and any active Job against the caller's scope and creator permissions. Gateway requests deletion of the matching live instance first. A successful response means the latest snapshot is hidden from lists, counts, tags, detail and restoration. Worker cleanup can continue asynchronously. If the active Job is absent, deletion proceeds directly against the authorized snapshot. A missing snapshot returns `404`. On conflict or unavailability, refresh before retrying because the live deletion may already have started.

With Job archive reads enabled, `PUT` and `PATCH` restore a missing Job before applying the requested write. Editing only tags or the display name leaves it suspended. A failed write does not roll back restoration.

With a tenant domain pool configured, Gateway selects the tenant’s ready default network when a Job creation or console edit supplies or retains no network. This includes single-role Jobs and Jobs explicitly assigned to tenant `default`. Gateway checks the canonical domain ID, `DefaultDomainReady=True` and live Domain ownership. Unlabelled legacy Jobs retain their network settings. Explicit references and edits retaining a stored network still undergo the usual domain and scheduling checks.

If the default network is not ready, a Job with two or more Ray Task templates (including legacy templates without a workload kind) receives `409 RESOURCE_CONFLICT` with `details.reason=tenant_domain_not_ready` before creation, update or restoration. Retry after provisioning. Other Jobs can proceed without a network. A failed lookup of tenant or Domain state returns `503`.

By default, Job `PUT` replaces the spec, user labels and annotations. The console uses `?mergeMetadata=true` to preserve unedited metadata keys. With tenancy enabled, an edit that leaves both `spec.domainId` and `spec.domain` empty retains the live or archived network. If neither is stored, Gateway applies the same tenant network rules as on creation. Scheduling checks apply to the resulting network before restoration and before writing the Job. Other spec fields are replaced.
A supplied `metadata.uid` or `metadata.resourceVersion` must match the active Job, or the visible snapshot if the Job is missing. After restoration the write is bound to the new instance. No visible snapshot returns `404`; stale identity or an occupied target returns `409`.
Server core endpoints require a verified admin client certificate. Delegated tenant scope is trusted only from this caller.
Job tag discovery merges values across the authorized tenant scope without tenant grouping or
result pagination. Large matching sets can make this query expensive; list pagination does not
limit tag aggregation. See the implementation contract below for limitations and design considerations.
See the [implementation contract](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/archive/README.md).

The SSH key collection returns personal keys in the current tenant. Only the owner receives the time and source IP of the last successful bastion authentication, when available. An operator selecting one tenant sees fingerprints and key types. The personal `/directory` omits status and notes. A confirmed duplicate key on creation returns 409 with `details.reason=ssh_public_key_registered`. Personal writes derive the stable owner ID from the authenticated tenant user. The compatibility field `user` is a device label. Names are unique per owner in a tenant. Key material is unique per tenant. Gateway checks ownership before conditional rename and deletion. The list and directory omit records whose Gateway configuration cannot be validated. Renaming or deleting such a record returns `409`. A storage outage returns `503`.

The Gateway checks SSH keys submitted in Job and Task specifications and Workflow templates against the authenticated member’s personal keys in the target tenant. Editing an existing workload can retain an existing key in its original template. A new workload or a key added to another template requires a current directory entry.

Gateway `POST /api/v1/certificates/revoke` translates `cert_type`, `serial_number`, optional `subject_key_id`
and `reason` into the core's explicit subject match. Empty subject IDs select `any`; nonempty IDs select `exact`.
Successful durable revocation returns `{"ok":true}`; missing storage returns `503` and invalid input `400`.
Repeating the same revocation preserves its first stored reason/time.

### Server core resource interfaces

These preview interfaces describe saved resources, not a second active management API. No legacy
`/api/archive/v1/*`, `/api/security/ssh-user-keys`, `/api/sign` or `/api/revoke` routes are registered.

| Method | Path |
| --- | --- |
| GET | `/api/core/v1/snapshots/jobs` |
| GET, DELETE | `/api/core/v1/snapshots/jobs/resources/{name}/latest` |
| GET | `/api/core/v1/snapshots/jobs/resources/{name}/instances` |
| GET | `/api/core/v1/snapshots/jobs/resources/{name}/instances/{uid}` |
| GET | `/api/core/v1/snapshots/jobs/tag-values` |
| POST | `/api/core/v1/snapshots/jobs/resources/{name}/restore` |
| GET | `/api/core/v1/snapshots/workflows` |
| GET | `/api/core/v1/snapshots/workflows/resources/{name}/latest` |
| GET | `/api/core/v1/snapshots/workflows/resources/{name}/instances` |
| GET | `/api/core/v1/snapshots/workflows/resources/{name}/instances/{uid}` |
| GET | `/api/core/v1/snapshots/tasks` |
| GET | `/api/core/v1/snapshots/nodes` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/tasks` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/tasks/resources/{name}/latest` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/tasks/resources/{name}/instances` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/tasks/resources/{name}/instances/{uid}` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/nodes` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/nodes/resources/{name}/latest` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/nodes/resources/{name}/instances` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/nodes/resources/{name}/instances/{uid}` |
| GET, POST | `/api/core/v1/tenants/{tenantId}/ssh-public-keys` |
| GET, PATCH, DELETE | `/api/core/v1/tenants/{tenantId}/ssh-public-keys/{id}` |
| GET, POST | `/api/core/v1/ssh-public-keys` |
| GET, PATCH, DELETE | `/api/core/v1/ssh-public-keys/{id}` |
| POST | `/api/core/v1/certificates/issue` |
| POST | `/api/core/v1/certificates/access` |
| POST | `/api/core/v1/certificates/access/{id}/revoke` |
| POST | `/api/core/v1/certificates/revocations` |

Snapshot collections accept `view=latest|instances` (default `latest`), `limit` (default 100, maximum 500),
`offset`, `name`, `uid`, and JSON-encoded `fields`, `labels`, `tags`. Repeated `order` values support
`name`, `namespace`, `uid`, `status.phase`, `savedAt` and `resourceCreatedAt`, with optional `asc`/`desc`.
`savedAt` uses the existing persistence timestamp; it is not resource creation time or an event timeline.
`resourceCreatedAt` uses the saved resource's creation timestamp. `spec.domain` filtering is supported only
for Jobs and Nodes; tag filters only for Jobs. Other field/operator rules match snapshot query above.
Namespaced collection paths fix Namespace; a conflicting `namespace` query is rejected. Global Task/Node
collections support Namespace filtering and return all matching names, never choose an ambiguous name.
Named instance collections fix `view=instances` and the resource name. Exact snapshot GETs accept
only JSON-encoded `scope`; collections also accept that privileged delegation parameter. Namespace placement
is independent from Tenant identity. Responses retain `object` as a diagnostic saved Kubernetes payload and
provide `resource` with labels, phase, resource creation time and Domain where applicable. Neither is active state.

Latest Job snapshot DELETE requires a JSON body with `scope`, `sourceUID` and `sourceRevision`. Core returns `204` after marking that latest snapshot deleted. Existing instance history is retained. Missing source fields return `400`, an absent or out-of-scope snapshot returns `404`, and changed identity or revision returns `409`. Deploy Server and the synchronization controller before enabling this operation in Gateway.

Restore POST requires `scope`, `sourceUID` and `sourceRevision`. Use `ref.uid` and `revision` from the latest
snapshot of the named Job. For a full `PUT`, Gateway checks the submitted spec against the snapshot tenant’s
scheduling grants and sends it as `replacementSpec`. Core creates the suspended Job with that spec, so an old
Node or Domain need not still exist. For `/start` and `PATCH`, Gateway checks the saved spec and omits
`replacementSpec`. In both cases Core requires a matching snapshot. A different UID or revision returns `409`; read the latest snapshot
and repeat admission before retrying. Missing source fields return `400`. Gateway and Server must both
support the source fields for archived start to succeed. With tenant accounts enabled, Gateway checks the caller against the snapshot creator. Gateway returns `403` on a mismatch before sending a restore request. Core restores the creator annotations from the snapshot identified by the supplied UID and revision.
It returns the created Job directly with `200`; an occupied target returns `409`. Only Job restoration is supported.

The public-key route selects the tenant by path. The unscoped compatibility path selects only `default`. Get and delete return `404` for IDs outside that tenant.
Managers authenticated with admin mTLS can use Core without Gateway. Lists accept `subject` (exact login name), `limit` (1–500) and `offset`. POST and full replacement PATCH accept `loginName`, `publicKey`, optional `managedBy`, optional `managerRef` (unique within the tenant, manager and login when present), optional `managerConfig` (opaque JSON up to 16 KiB, no secrets), and `accessPolicy`. Manager metadata confers no privileges. Several keys may share a login. Use `<loginName>@<tenantID>` with two nonempty parts and exactly one `@`. Login names contain no whitespace or control characters and occupy at most 256 bytes.

The independent Kubernetes label selectors `loginPodSelector` and `forwardPodSelector` match verified Pod reports in that tenant. Missing or null denies the operation. Explicit `{}` selects every eligible target. Unknown policy fields or invalid requirements return `400`. Core derives `ssh.rlark.io/authorized-key=true` solely from the authenticated key and the owning Task’s SSH declaration. Personal Gateway policy requires that match for login and denies ordinary forwarding. Other labels used for identity decisions require trusted writers.

Responses include read-only `tenantID`, `id`, `version`, UTC `createdAt` and `updatedAt`, and `status` with `fingerprint`, `keyType` and optional `lastAuthenticatedAt` and `lastAuthenticatedIP`. A successful bastion authentication updates only that key’s summary. Replacing key material clears it. PATCH and DELETE require the current opaque `version` in `If-Match`. A conflict returns `409`. Read again and recompute the complete input. POST returns `201`, PATCH and DELETE return `204`.

Certificate issuance is synchronous and accepts a `profile`: `admin`/`peer` have no payload; `agent` uses
`agent.clusterID`; `node-service` uses `node.clusterID`, `node.nodeID`, `node.runtime` and optional
`node.tenantID`; `domain` uses `domain.clusterID`/`domain.domainID`; `ssh-guest` uses `sshGuest.subject`/`keyID`.
Exactly the matching profile payload is allowed. The response contains `type`, `serialNumber`, `subjectKeyID`,
`certificatePEM`, `privateKeyPEM`. Server generates the key and returns it directly. Retrying can issue another certificate.
For `agent` and `node-service`, `scope` (`cluster_uid`, `tenant_id`) enables managed issuance.
Server checks the unique current Cluster, tenant and mode and stores public metadata before delivery.
Unscoped bootstrap and other profiles do not create records. CSR signing is unsupported.
Omitting `node.tenantID` selects `default`. For managed issuance the resulting tenant must match `scope.tenant_id`.
Core access requests carry the [Gateway query fields](swagger.yaml) as JSON. Server resolves the
certificate fingerprint to an exact serial and subject key ID. `valid` means in date and not listed as
revoked; it does not guarantee admission. Expiry takes precedence over revocation.
Gateway Agent signing accepts `cluster_uid` and `tenant_id` alongside `cluster_id`; the console supplies both.
If post-signing verification fails, Gateway returns `details.signingResult=Unconfirmed` with `409` for a
cluster instance conflict or `503` for a management API failure. Check issuance records before retrying.
The legacy Agent list includes each logical ID at most once, using the same bundle as a detail read
without query parameters. Use the access endpoint for managed issuance history.
For stored Agent reads, `credential_id` checks the fingerprint; supply the same UID and tenant for managed bundles.
Without scope or fingerprint, reads prefer the current instance. Only a missing bundle in the default tenant
allows fallback to legacy material. Before Cluster creation, reads use bootstrap material.
Missing material returns `404`, ownership or fingerprint conflicts `409`, and storage read failures `503`.

When issuing an Agent certificate, `agent.clusterID` must contain 1–57 lowercase letters, digits or
hyphens, starting and ending with a letter or digit. Dots, underscores, uppercase letters and whitespace
are rejected. The limit reserves six characters for the derived `rlark-<ID>` Namespace. This is a cluster
identity, not its display name; the backend does not automatically trim or lowercase it. Invalid Agent
issuance input returns `400` before signing, including through Gateway's Agent certificate endpoint.
The admin form applies the same rule to unified Agent and NodeOnly creation after trimming surrounding
input whitespace. Existing credential decoding and Agent registration do not apply this creation-time
format check; Node and Domain certificates keep their own validation contracts.

Revocation accepts `certificate` (`type`, decimal `serialNumber`), `subjectMatch` (`mode=exact|any`, with a
nonempty `subjectKeyID` only for `exact`) and optional `reason`. Revocation is irreversible and requires persistent storage.

System settings use the application storage selected by Gateway's startup configuration. Database-backed
settings and default-login dependency failures return `503` with `UPSTREAM_UNAVAILABLE`, not legacy Secret
fallback; wrong credentials return `401`. Concurrent settings writes re-read and merge against the current
revision, preserving omitted categories and masked credentials; exhausted conflicts return `409` with
`RESOURCE_CONFLICT`. Backend log requests also return `503` if log configuration cannot be loaded. See the
[application database configuration](../reference/configuration.md#gateway-application-database) and
[migration procedure](../admin-guide/upgrade.md#gateway-application-data-migration).

System configuration is split into `ssh` and `log` categories. `ssh.jumpHost` must be a hostname or IP address without a scheme, user, path, or port; `ssh.jumpPort`, when set, must be an integer from 1 to 65535. Set `log.backend` to `none` to disable historical log queries, or to `sls` with the required SLS connection fields. Sensitive SLS credentials are returned as `****`; sending that placeholder back preserves the stored value. A successful `PUT` returns the effective masked configuration.

The optional `deployment` category follows the relevant subset of the `rlarkadm` `DeployConfig` structure and controls defaults in the deployment YAML shown after signing a data-plane Agent cluster. It accepts only `controlPlaneAddress`, `sshAddress`, `insecureSkipTlsVerify`, and the Kubernetes Agent fields `kubeconfig`, `agentImage`, `image`, `imagePullPolicy`, `imagePullSecrets`, `containerdSocket`, and `sidecarContainers`. Control-plane components, database, certificate, Docker, and Raw deployment fields are rejected. If `controlPlaneAddress` is empty, the signing API's Server address is used. Image pull policy may be `Always`, `IfNotPresent`, or `Never`.

Members may read their selected tenant's registry catalog, registry details, and recent images derived from that tenant’s Jobs. Responses omit passwords. Operators have read-only access, including when a tenant is selected. In the user console, members with `resource.write` may maintain the selected tenant’s credentials when `--registry-self-service` is enabled (the default). The console discovers this through `registrySelfService` and `registrySelfServiceWrite` on `/users/me`. Reads of another tenant's registry return 404.

Deletion retries concurrent delivery updates for the same credential. Repeated updates can return HTTP 409. Refresh the credential before retrying.

Image registry credentials use an immutable `ir-<16 lowercase hexadecimal characters>` ID; the display `name` may be duplicated or changed. Create requests require `name`, `registry`, `username`, `password`, and `clusterSelection`:

```json
{"name":"Production Harbor","registry":"harbor.example.com","username":"robot","password":"secret","clusterSelection":{"mode":"Selected","clusters":["cluster-a"]}}
```

`clusterSelection.mode` is `None` (store only), `Selected` (one or more agent client IDs from clusters with nodes allocated to the tenant), or `All` (all such clusters, including future allocations). A selected cluster outside the current allocation returns `403`. `clusters` must be empty for `None` and `All`. Responses omit the password and include `id`. `POST` returns `201 Created`. On `PUT`, omitting `password` or sending an empty string preserves it. `DELETE` returns `202 Accepted` because Replication and Delivery remove distributed Secrets asynchronously.

Credential responses include the owning `tenantID` and, when recorded, the creator ID (`createdBy`), username snapshot (`createdByUsername`), and original creation time (`createdAt`, RFC 3339 UTC). Editing the credential preserves its creation metadata.

## Storage

StorageClass routes manage control-plane declarations. Replication and Delivery controllers asynchronously distribute generated rclone CSI resources to the configured target clusters; listing returns managed declarations rather than live Agent queries. File routes access the declared bucket directly. Each subsection below states its own method and path. For copyable requests, see [Storage operations](examples.md#6-storage-operations); for the console workflow, see [Attach Storage](../user-guide/storage.md).

`GET /api/v1/storage/storageclass/{name}` returns one StorageClass in the selected tenant. Detail, edit, delete, and object routes accept a stable `sc-…` ID or a unique visible display name. Use the ID when names are ambiguous. Access to a foreign declaration returns 404. Operators can read across tenants and must select one before writing. StorageClass declarations do not support usage bindings.

### List StorageClasses

`GET /api/v1/storage/storageclass` lists StorageClass declarations managed by RLark from the management plane. It does not query Agents or verify the live state of data-plane resources.

Query parameters:

- `clusters` (optional): a comma-separated list of cluster IDs, for example `?clusters=agent-beijing,agent-shanghai`. When supplied, the response includes only declarations whose configured target clusters intersect with the specified IDs. If omitted, all visible declarations are returned.

```json
{
  "data": {
    "ceph-rbd": {
      "name": "ceph-rbd",
      "storageClassName": "sc-0123456789abcdef",
      "clusters": ["agent-beijing", "agent-shanghai"],
      "description": "Ceph RBD StorageClass",
      "bucket": "",
      "provider": "s3",
      "endpoint": "https://s3.amazonaws.com",
      "region": "us-east-1",
      "pathStyle": false,
      "accessKeyId": "AKIA..."
    }
  },
  "success": true
}
```

| Field | Type | Description |
|------|------|------|
| `name` | `string` | Human-readable StorageClass declaration name |
| `storageClassName` | `string` | Generated `sc-<id>` Kubernetes StorageClass name deployed to target data-plane clusters; use this value in PVC `spec.storageClassName` |
| `clusters` | `[]string` | Configured target cluster IDs for this StorageClass |
| `description` | `string` | Human-readable description |
| `bucket` | `string` | Bucket name |
| `provider` | `string` | Storage provider type, such as s3, gcs, or azureblob |
| `endpoint` | `string` | Storage service endpoint |
| `region` | `string` | Storage region |
| `pathStyle` | `bool` | Whether path-style addressing is used |
| `accessKeyId` | `string` | Masked Access Key ID (`<first two characters>*****<last two characters>`); the Access Key Secret is never returned |

### List storage providers

`GET /api/v1/storage/storageclass/provider` lists the supported storage providers. Any authenticated user can read this catalog. Changes require `resource.write` in the selected tenant. The catalog is the single source of truth for the `provider` values accepted when creating or updating a StorageClass: submit `value`, and use `name` for display only. rclone does not reject an unknown provider — it logs a warning and falls back to its generic profile — so the Gateway rejects any `provider` that is not in this catalog.

```json
{
  "data": [
    { "name": "AWS S3", "value": "AWS" },
    { "name": "阿里云 OSS", "value": "Alibaba" },
    { "name": "MinIO", "value": "Minio" }
  ],
  "success": true
}
```

### Create a StorageClass

`POST /api/v1/storage/storageclass` creates a StorageClass declaration in the management plane. Replication and Delivery controllers asynchronously distribute the generated rclone CSI StorageClass and its Secret to the requested target clusters.

The Gateway normalizes and validates the S3 configuration before storing it:

- `provider` must match a catalog entry. The canonical value, the display name, and the legacy spellings written by older clients are all accepted, and the record is always stored as the canonical value. An unrecognized value is rejected with `400`.
- `endpoint` must be a bucket-free `http`/`https` URL; a missing scheme defaults to `https`. The bucket name is never embedded in the endpoint because both the Gateway S3 client and rclone compose virtual-hosted URLs themselves.
- `endpoint` may be left empty only for providers that publish a regional endpoint format, such as Alibaba Cloud OSS, in which case `region` is required and the endpoint is derived from it.
- `path_style` is forced to `false` for providers that only answer virtual-hosted requests, such as Alibaba Cloud OSS, Tencent COS, and Huawei OBS. Otherwise the submitted value is kept.
- After structural validation, the Gateway performs an authenticated `HeadBucket` request with a bounded timeout. Create and update requests are rejected with `400 INVALID_REQUEST` when the configured credentials cannot access the bucket. The response does not include provider error details or credentials.

Existing records written before this validation existed are canonicalized on read, so the Gateway S3 client and the rclone config delivered to the data plane always agree on the provider and the addressing style.

Validation failures use stable machine-readable error codes and non-sensitive structured details. In particular, omitted required fields return `400` with code `STORAGE_CLASS_REQUIRED_FIELDS` and `details.fields`, for example:

```json
{
  "code": "STORAGE_CLASS_REQUIRED_FIELDS",
  "message": "bucket are required",
  "details": { "fields": ["bucket"] }
}
```

Clients must use `code` and `details.fields` for localized field feedback instead of translating the human-readable `message`.

### Update a StorageClass

`PUT /api/v1/storage/storageclass/{name}` updates the object storage configuration and target clusters for the specified StorageClass declaration. The `clusters` field is the desired final target-cluster set; the distribution workflow cleans up resources from clusters omitted from that set. During an update, `access_key_id` and `access_key_secret` may be left empty; the Gateway reads and reuses the corresponding stored values, so credentials are not replaced with empty values. A listed `accessKeyId` is masked with five asterisks; clients must treat any submitted `access_key_id` containing `*****` as unchanged rather than as a replacement. When credentials are retained, the Gateway validates the updated connection with the previously stored Access Key ID and secret.

### Delete a StorageClass

`DELETE /api/v1/storage/storageclass/{name}` deletes the StorageClass declaration. Distribution finalizers asynchronously remove its Delivery declarations and generated StorageClass and Secret from all associated clusters.

### List bucket files

`GET /api/v1/storage/storageclass/{name}/list` lists files in the StorageClass bucket. The Gateway reads the bucket directly from the control-plane StorageClass declaration.

Path parameters:

- `name`: StorageClass name

Query parameters:

- `prefix` (optional): Object-key prefix to list. A non-root directory prefix is slash-separated and ends with `/`, for example `a/b/c/`.
- `delimiter` (optional): Object-key delimiter. Defaults to `/`; with this delimiter, immediate child directories are returned in `common_prefixes`.
- `maxKeys` (optional): Maximum number of objects and common prefixes to return.

Object storage has prefixes rather than real directories. The file browser treats a non-empty directory prefix as a canonical slash-terminated value. For example, the directory path `a/b/c` is represented as `a/b/c/`; its parent is `a/b/`, and breadcrumbs target `a/`, `a/b/`, and `a/b/c/`. This navigation remains available when a prefix contains no direct objects or child prefixes.

```json
{
  "data": [
    {"name": "model-checkpoint.pt", "size": 1048576, "modified": "2026-07-30T10:00:00Z"},
    {"name": "logs/training.log", "size": 2048, "modified": "2026-07-30T09:30:00Z"}
  ],
  "success": true
}
```

### Upload a file

`POST /api/v1/storage/storageclass/{name}/upload` uploads a file to the specified StorageClass bucket. `name` is the StorageClass name. The request body is `multipart/form-data` with the uploaded file in the `file` field.

```json
{
  "data": {"key": "model-checkpoint.pt", "size": 1048576},
  "success": true
}
```

### Download a file

`GET /api/v1/storage/storageclass/{name}/object/{key}` returns `{"url":"…"}`. Use the short-lived GET URL to download one object. The optional positive integer `expire` requests a lifetime in seconds, capped by the Gateway setting and at most 300 seconds. Gateway records the tenant, actor, StorageClass ID, key, and lifetime in a `StorageDownloadIssued` tenant audit event. Object keys must be relative paths without empty or dot segments or backslashes.

### Delete a file

`DELETE /api/v1/storage/storageclass/{name}/object/{key}` deletes an object from the specified bucket. The path parameters match the download route.

```json
{
  "data": {"deleted": true},
  "success": true
}
```

### Distribution behavior

1. The Gateway validates a StorageClass request and stores a replication declaration in the management plane.
2. The Replication Controller creates Delivery declarations for the configured target clusters.
3. Each Delivery Controller applies the generated rclone CSI Secret and cluster-scoped StorageClass to its local Kubernetes cluster.
4. Updates replace the desired target-cluster set; deletion triggers asynchronous cleanup through distribution finalizers.

A listed declaration therefore represents configured distribution intent, not confirmed availability in the target cluster. The prerequisites a cluster must satisfy before a PVC can bind are described in [Attach Storage](../user-guide/storage.md).
## UniversalPod control-plane preview

`rlinf.io/v1alpha1` UniversalPod (`universalpods`, short name `upod`) is a
namespaced desired execution resource. The existing Pod resource remains an
observed instance. This preview includes opt-in local Docker node execution over
scoped Server access. The complete Task/Job user-management acceptance is not
established by local Driver tests. It adds no direct Gateway-to-Engine endpoint.

For `Task.spec.runtime.kind: Docker`, the control-plane Task Host accepts
workload kind and carrier type `rlinf.io/universal-pod`, both version `v1`.
Carrier parameters contain only an explicit integer `replicas` between 0 and
1000. Workload parameters are empty; Environments and drain operations are not
implemented. The Pod template contains at least one uniquely named container
with an image. Multiple containers are preserved as one group per replica.
Persisting Pod fields does not assert Docker support for them. The local Driver
accepts preloaded images, command, args, literal environment and working directory;
restart policy must be empty or `Never`. Volumes, ports, probes, security contexts,
resource requests and `Always` image pulling are rejected. Group membership does
not provide a shared network or filesystem sandbox. Only required node affinity
is supported; preferred node affinity and inter-Pod affinity rules are rejected.
Cross-tenant scheduling grants do not extend Docker node sessions. Docker Jobs
and Tasks can only target nodes owned by their own tenant.
New Task and Job placements use observed labels and require a current session
with an execution-enabled report less than 60 seconds old. Issuing credentials
and using the console's Compose example do not enable execution.

Placement requires `template.spec.nodeName` or a single required node-affinity
term containing `metadata.name In [one-node]`. All native placement constraints
must match that node. Binding requires matching tenant identity, a Docker Node
with stable business identity and UID, and proven ownership by an unambiguous
NodeOnly Cluster with matching tenant. New placements reject cordoned/draining
Clusters and unschedulable Nodes or Nodes with pending operations. Online or
connected state alone grants no execution authority. ClusterAgent management and
Kubernetes runtime execution retain their existing Agent path.

The Task controller owns UniversalPod Spec and Task controller owner references.
Unit names are stable per Task UID and replica index; replacement Tasks cannot
inherit old units. Node binding is immutable. Template changes retain unit and
run identities and advance the desired version. Decreasing replicas, suspending
or deleting a Task requests stopped intent and deletion for owned units.
`rlinf.io/universal-pod-cleanup` retains those units without matching absence
evidence. The enabled node Driver supplies real Engine observations and stopped-run
absence; disabled or disconnected nodes leave suspension and deletion pending.
Resuming stopped units or re-expanding onto
deleting units does not implicitly start a new run. Do not remove finalizers
merely because an Agent is disconnected.

Observations use the status subresource and identify resource UID, generation,
execution ID and desired version. Missing or mismatching observations leave the
Task Pending, never Running or cleaned. Member containers are details of one
aggregate instance. Lifecycle validation is enforced by the trusted typed store;
it is not an admission webhook protecting arbitrary direct Spec writes. Restrict
direct writes to trusted control-plane identities. There is no production
namespace-wide node CRUD permission for this resource.

Server exposes `/api/agent/node/universalpods`,
`/api/agent/node/universalpods/{name}` and
`/api/agent/node/universalpods/{name}/observation` (GET, GET and PUT respectively).
These routes require the node certificate and current node-session header,
matching tenant/Cluster/Node UIDs, a valid compiled Docker target and a current
execution-enabled service report. Server stamps observation receipt time.
The Agent startup option `--docker-execution-enabled=true` is default-off and
requires Docker node mode with a local unix `--docker-endpoint`.
Nodes consume UniversalPod directly, never recompiling current Task Spec.
The Agent lists names and UIDs with `?view=references` and reads each target
individually. Runtime errors do not establish absence. `UnsupportedDockerTemplate`
and `LocalImageMissing` leave the Task pending with corrective guidance.
`DockerConfigurationConflict` indicates that an existing container cannot be
replaced or removed in the same run. The Agent checks the entire group before
creating or starting containers. A conflict preserves existing containers and
blocks all creates and starts in that group, regardless of template order. If an
exit races a configuration change, `TerminalConfigurationConflict` preserves
the exit code. An earlier failure remains a failure; earlier success cannot
satisfy the changed Task. Stop and start a new run to apply the new configuration.

The Agent refreshes the terminal result while the recorded containers retain
their IDs and exit codes. A member blocked from creation by the conflict may
remain absent. A missing or replaced recorded container prevents refresh;
without fresh evidence the Task can return to Pending after 60 seconds.

Changing only `replicas` preserves the execution version and result of each
retained group. Scale-down requests cleanup of surplus groups even when a
retained group has finished.

Docker Job preflight and dispatch require exactly one eligible node in the
target namespace. If multiple nodes match, narrow the selector or set
`template.spec.nodeName`. Ending the Agent session revokes its execution report;
a successor must report execution capability before accepting new placements.

Use a single supervised executor per node identity and a persistent private node
state directory. Losing its ownership token blocks adoption; do not delete that
directory while owned containers exist. Docker administrator access is trusted
and is not a tenant isolation boundary. Agent shutdown leaves containers running.

The Task freshness scan also re-enqueues UniversalPod Tasks outside Pending, so
missed child events and expired observations can be reconsidered. Disabling that
scan removes this repair path; watch events remain the normal trigger.

Implementation contracts: [UniversalPod package](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/universalpod/README.md)
and [shared execution framework](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/README.md).
