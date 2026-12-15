# API Reference

The authoritative contract for the Gateway HTTP API is the OpenAPI document [`swagger.yaml`](swagger.yaml). This page is a grouped guide to that document: it explains what each resource group is responsible for, points to the authoritative schema, and keeps the contracts that OpenAPI cannot express. For copyable requests, see [API Examples](examples.md). For the CRD field schemas served by the management API, see the generated [CRD API Reference](../reference/crd.md).

## Why swagger.yaml is authoritative

Gateway's OpenAPI consistency checks validate documented operations against registered routes in both directions. Undocumented routes are restricted to a shrink-only exemption baseline; obsolete exemptions fail validation. Schema references and the error-code enum are checked as well. See the [Gateway package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/README.md) for the implementation and validation procedure.

The baseline is not empty. Groups marked **OpenAPI** below have their parameters, request bodies, responses, and error codes verified against the router. Groups marked **Exempt** are not described by the document; their supported contract is recorded on this page, with implementation details in the [Gateway package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/README.md).

## Authentication and authorization

Except for `POST /api/v1/auth/login` and `/metrics`, Gateway routes require the JWT returned by login in the `Authorization: Bearer <token>` header. Tokens expire after 8 hours by default; configure the lifetime with `--jwt-token-ttl`. A missing or invalid token returns `401`; an authenticated `user` calling an admin-only route returns `403`.

Admin-only operations are Node and Domain mutations, Node and Cluster lifecycle actions, data-plane node management, upgrade jobs, all certificate, image registry, and Addon routes, system configuration updates, plus StorageClass provider and mutation routes. System configuration reads and all SSH key operations accept either authenticated role.

Authorization combines role with tenant scope. Workflow, Job, Task, and Pod routes are restricted to the tenants the caller belongs to: an out-of-scope `?tenant=` filter or create body returns `403`, and a named object owned by another tenant returns `404` so that the name is not confirmed. An `admin` caller is unrestricted. Every other resource, including SSH keys, is still only role-based and is not isolated by individual user. See [Tenant scope enforcement](../developer-guide/api-conventions.md#51-tenant-scope-enforcement) for the full model.

Path parameters are written as `{name}`; Gin uses the equivalent `:name` syntax in the router. Namespaced CRD routes require the `namespace` query parameter.

## Resource groups

| Group | Responsibility | Contract |
|-------|----------------|----------|
| Jobs | Job CRUD, start, log queries, and log label values. `/jobs/tags` is exempt. | **OpenAPI** |
| Tasks | Task CRUD. The TensorBoard reverse proxy is exempt. | **OpenAPI** |
| Nodes | Node CRUD plus `drain`, `undrain`, `uncordon`, `recover`, and `patch-annotations`. `patch-labels` is exempt. | **OpenAPI** |
| Clusters | Cluster summaries plus `cordon`, `uncordon`, `drain`, `undrain`, `delist`, `delete`, and `restore`. | **OpenAPI** |
| Data-plane nodes | Admin-only inventory of data-plane Kubernetes nodes, including unmanaged ones, and per-node `manage`/`unmanage`. | **OpenAPI** |
| Upgrade jobs | Admin-only UpgradeJob listing, creation, read, and deletion. | **OpenAPI** |
| Images | Image catalog listing under `/api/v1/images`. | **OpenAPI** |
| Gateway metrics | `GET /metrics` in Prometheus text format, served by the metrics listener rather than `RegisterRoutes`. | **OpenAPI** |
| Workflows, Pods, Domains | CRD routes shaped like the Kubernetes representation of the resource. Pods add `events` and a WebSocket `terminal`. | **Exempt** |
| Authentication and identity | `POST /api/v1/auth/login`, plus the read-only `/api/v1/users` and `/api/v1/tenants` routes the console uses to resolve the caller. | **Exempt** |
| SSH keys | `GET`, `POST /api/v1/ssh-user-keys` and `DELETE /api/v1/ssh-user-keys/{id}`, for either authenticated role. | **Exempt** |
| Certificates | Admin-only agent certificate listing, read, and signing. | **Exempt** |
| Image registries and system configuration | Registry credential records and the `ssh`, `log`, and `deployment` configuration categories. See [below](#image-registries-and-system-configuration). | **Exempt** |
| Storage | StorageClass declarations, the provider catalog, and bucket file operations. See [below](#storage). | **Exempt** |
| Addons | Addon catalog reads and per-cluster Addon installation under `/api/v1/addons`, `/api/v1/installed-addons`, and `/api/v1/clusters/{cluster_id}/addons`. | **Exempt** |
| API reference metadata | `GET /api/v1/api-reference` returns localized section titles, endpoint methods and paths, descriptions, and response examples. The Web UI uses it instead of maintaining its own endpoint list. | **Exempt** |

## Contracts outside the OpenAPI schema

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
- `GET /api/v1/rlinf.io/v1alpha1/pods/{name}/terminal` is a WebSocket upgrade, not a JSON operation.
- `/api/v1/rlinf.io/v1alpha1/tasks/{name}/tensorboard/{path}` is an opaque reverse proxy to the TensorBoard sidecar and accepts every HTTP method.
- `patch-labels` and `patch-annotations` relay directly to the data-plane Kubernetes Node through the Server proxy; neither mutates a management CR. The annotation request and response contract is in [`swagger.yaml`](swagger.yaml).

## Cluster management

The summary fields and their semantics are defined by `ClusterInfo` in
[`swagger.yaml`](swagger.yaml); management resource fields are defined by the
[CRD reference](../reference/crd.md). Server enforces management-mode compatibility
before Agent registration effects and on subsequent authenticated HTTP requests.
NodeOnly excludes workload placement and drain/recovery even if a direct API
writer sets Phase Online. The Gateway certificate workflow issues unified
Kubernetes Agent credentials, not NodeOnly credentials. For the scoped Server
signing procedure, see [node service access](../admin-guide/node-service-access.md).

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

Archived Job start synchronously creates a Job from the latest saved state under the same name and returns
the created Job with `200`. Scope is server-derived. Owner-referenced Jobs and unsupported saved desired fields
are rejected. Existing targets are not adopted or overwritten. Creation failures are returned directly;
there is no persisted restore operation, status query or background retry. After an uncertain response, inspect
the active Job before retrying. Creation success does not mean workloads are running.
Saved Task management placement selectors must satisfy the [Node selector contract](#effective-descriptions-and-placement).
For each Task with a nonempty management placement selector, restore checks current Nodes in the source tenant,
unique Cluster namespace ownership, Cluster workload availability, the Node scheduling condition, runtime/device
capabilities and native Pod placement constraints. No eligible candidate returns `409` without creating a Job;
management API read failures return `503`. Tasks without management selectors retain controller-time placement.
This preflight is not a capacity reservation or a guarantee of scheduling. Restore preserves native Pod placement
constraints and leaves final candidate resolution to the Job controller.
Internal metadata, including reserved-domain subdomains and `skip-sync`, is not replayed; user custom
metadata and the display-name/job-type fields are retained.

`POST /jobs/{name}/start` resumes an active Job or synchronously restores an archived Job, returning `200`.
Server core endpoints require a verified admin client certificate. Delegated tenant scope is trusted only from this caller.
Job tag discovery merges values across the authorized tenant scope without tenant grouping or
result pagination. Large matching sets can make this query expensive; list pagination does not
limit tag aggregation. See the implementation contract below for limitations and design considerations.
See the [implementation contract](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/archive/README.md).

With `--core-security`, Gateway SSH key responses include stable `id` values (`sk-...`); delete uses that ID
plus `user`. Numeric indices are not accepted on the core-backed path. Gateway retains its authenticated-role
checks and forwards using its admin mTLS identity; per-user authorization is not enforced. Unavailable core
storage returns `503`, without Secret fallback. The Secret-backed path retains its index-based contract.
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
| GET | `/api/core/v1/snapshots/jobs/resources/{name}/latest` |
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
| GET, POST | `/api/core/v1/ssh-public-keys` |
| GET, DELETE | `/api/core/v1/ssh-public-keys/{id}` |
| POST | `/api/core/v1/certificates/issue` |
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

Restore POST accepts `scope` and uses the path's Job name to read the latest saved state and create the target.
It returns the created Job directly with `200`; an occupied target returns `409`. Only Job restoration is supported.

SSH list accepts `subject`, `limit` and `offset` and returns a page. Create accepts
`{"subject":{"kind":"ssh-user","name":"alice"},"publicKey":"ssh-ed25519 ...","notes":"..."}`.
The subject is the existing RLark SSH principal, not an inferred Gateway user or Tenant. Responses include stable
ID, subject, normalized key, algorithm, SHA-256 fingerprint, creation time and notes, without legacy indices.
Create returns `201`; delete by stable ID returns `204`; missing keys return `404`.

Certificate issuance is synchronous and accepts a `profile`: `admin`/`peer` have no payload; `agent` uses
`agent.clusterID`; `node-service` uses `node.clusterID`, `node.nodeID`, `node.runtime` and optional
`node.tenantID`; `domain` uses `domain.clusterID`/`domain.domainID`; `ssh-guest` uses `sshGuest.subject`/`keyID`.
Exactly the matching profile payload is allowed. The response contains `type`, `serialNumber`, `subjectKeyID`,
`certificatePEM`, `privateKeyPEM`. Server generates the key and returns it directly; no issuance query,
certificate catalog, CSR signing or issuance persistence is provided. Retrying can issue another certificate.

When issuing an Agent certificate, `agent.clusterID` must contain 1–57 lowercase letters, digits or
hyphens, starting and ending with a letter or digit. Dots, underscores, uppercase letters and whitespace
are rejected. The limit reserves six characters for the derived `rlark-<ID>` Namespace. This is a cluster
identity, not its display name; the backend does not automatically trim or lowercase it. Invalid Agent
issuance input returns `400` before signing, including through Gateway's Agent certificate endpoint.
The admin form applies the same rule to unified Agent and NodeOnly creation after trimming surrounding
input whitespace. Existing credential decoding and Agent registration do not apply this creation-time
format check; Node and Domain certificates keep their own validation contracts.

Revocation accepts `certificate` (`type`, decimal `serialNumber`), `subjectMatch` (`mode=exact|any`, with a
nonempty `subjectKeyID` only for `exact`) and optional `reason`. It uses the existing revocation table without
issuance records, revocation query or unrevocation support.

System settings use the application storage selected by Gateway's startup configuration. Database-backed
settings and default-login dependency failures return `503` with `UPSTREAM_UNAVAILABLE`, not legacy Secret
fallback; wrong credentials return `401`. Concurrent settings writes re-read and merge against the current
revision, preserving omitted categories and masked credentials; exhausted conflicts return `409` with
`RESOURCE_CONFLICT`. Backend log requests also return `503` if log configuration cannot be loaded. See the
[application database configuration](../reference/configuration.md#gateway-application-database) and
[migration procedure](../admin-guide/upgrade.md#gateway-application-data-migration).

System configuration is split into `ssh` and `log` categories. `ssh.jumpHost` must be a hostname or IP address without a scheme, user, path, or port; `ssh.jumpPort`, when set, must be an integer from 1 to 65535. Set `log.backend` to `none` to disable historical log queries, or to `sls` with the required SLS connection fields. Sensitive SLS credentials are returned as `****`; sending that placeholder back preserves the stored value. A successful `PUT` returns the effective masked configuration.

The optional `deployment` category follows the relevant subset of the `rlarkadm` `DeployConfig` structure and controls defaults in the deployment YAML shown after signing a data-plane Agent cluster. It accepts only `controlPlaneAddress`, `sshAddress`, `insecureSkipTlsVerify`, and the Kubernetes Agent fields `kubeconfig`, `agentImage`, `image`, `imagePullPolicy`, `imagePullSecrets`, `containerdSocket`, and `sidecarContainers`. Control-plane components, database, certificate, Docker, and Raw deployment fields are rejected. If `controlPlaneAddress` is empty, the signing API's Server address is used. Image pull policy may be `Always`, `IfNotPresent`, or `Never`.

Image registry credentials use an immutable `ir-<16 lowercase hexadecimal characters>` ID; the display `name` may be duplicated or changed. Create requests require `name`, `registry`, `username`, `password`, and `clusterSelection`:

```json
{"name":"Production Harbor","registry":"harbor.example.com","username":"robot","password":"secret","clusterSelection":{"mode":"Selected","clusters":["cluster-a"]}}
```

`clusterSelection.mode` is `None` (store only), `Selected` (one or more logical cluster names), or `All` (current and future clusters). `clusters` must be empty for `None` and `All`. Responses omit the password and include `id`. `POST` returns `201 Created`. On `PUT`, omitting `password` preserves it; an explicitly empty password is invalid. `DELETE` returns `202 Accepted` because Replication and Delivery remove distributed Secrets asynchronously.

## Storage

StorageClass routes manage control-plane declarations. Replication and Delivery controllers asynchronously distribute generated rclone CSI resources to the configured target clusters; listing returns managed declarations rather than live Agent queries. File routes access the declared bucket directly. Each subsection below states its own method and path. For copyable requests, see [Storage operations](examples.md#6-storage-operations); for the console workflow, see [Attach Storage](../user-guide/storage.md).

### List StorageClasses

`GET /api/v1/storage/storageclass` lists StorageClass declarations managed by RLark from the management plane. It does not query Agents or verify the live state of data-plane resources.

Query parameters:

- `clusters` (optional): a comma-separated list of cluster IDs, for example `?clusters=agent-beijing,agent-shanghai`. When supplied, the response includes only declarations whose configured target clusters intersect with the specified IDs. If omitted, all managed declarations are returned.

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

`GET /api/v1/storage/storageclass/provider` lists the supported storage providers. Any authenticated user can read this catalog and create, update, or delete StorageClasses. The catalog is the single source of truth for the `provider` values accepted when creating or updating a StorageClass: submit `value`, and use `name` for display only. rclone does not reject an unknown provider — it logs a warning and falls back to its generic profile — so the Gateway rejects any `provider` that is not in this catalog.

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

`GET /api/v1/storage/storageclass/{name}/object/{key}` downloads an object from the specified bucket and returns the raw file content. `name` is the StorageClass name and `key` is the object path, such as `model-checkpoint.pt` or `logs/training.log`. The router registers the key as a wildcard segment (`/object/*key`).

- `200`: File content as a binary stream
- `404`: File not found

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
observed instance. This preview persists control-plane intent only: it does not
distribute resources to nodes, execute Docker containers, publish real backend
observations, or complete backend cleanup. It adds no Gateway execution endpoint.

For `Task.spec.runtime.kind: Docker`, the control-plane Task Host accepts
workload kind and carrier type `rlinf.io/universal-pod`, both version `v1`.
Carrier parameters contain only an explicit integer `replicas` between 0 and
1000. Workload parameters are empty; Environments and drain operations are not
implemented. The Pod template contains at least one uniquely named container
with an image. Multiple containers are preserved as one group per replica.
Persisting Pod fields does not assert Docker support for them; runtime-specific
validation and lowering are outside this preview.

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
evidence. No runtime consumer supplies that evidence in this preview; suspension
and deletion can remain pending. Resuming stopped units or re-expanding onto
deleting units does not implicitly start a new run. Do not remove finalizers
merely because an Agent is disconnected.

Observations use the status subresource and identify resource UID, generation,
execution ID and desired version. Missing or mismatching observations leave the
Task Pending, never Running or cleaned. Member containers are details of one
aggregate instance. Lifecycle validation is enforced by the trusted typed store;
it is not an admission webhook protecting arbitrary direct Spec writes. Restrict
direct writes to trusted control-plane identities. There is no production
node-facing authorization or distribution API for this resource.

The Task freshness scan also re-enqueues UniversalPod Tasks outside Pending, so
missed child events and expired observations can be reconsidered. Disabling that
scan removes this repair path; watch events remain the normal trigger.

Implementation contracts: [UniversalPod package](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/universalpod/README.md)
and [shared execution framework](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/README.md).
