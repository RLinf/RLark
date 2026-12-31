# Docker / Raw node service access (development)

## Supported scope

Linux Docker/Raw host processes support authenticated node management and durable
labels and annotations. Docker can explicitly enable local UniversalPod execution
preview; Raw has no workload execution. Cluster, embedded and managed composition,
pre-pull, business terminals, SSH administration and remote Agent rollout are
unsupported. No local Kubernetes, containerd or NodeServer is required; the
control plane still requires a Kubernetes-compatible management API.

Use an external supervisor. Protect local health endpoints with host/network
policy: they are not the authenticated management API. Multi-host, complete HA and
deployed Kubernetes role-regression acceptance remain pending. Isolated single-host
protocol/deployment evidence does not establish those capabilities.

## 1. Choose the cluster scope

Use explicit `NodeOnly` management mode for independent services; Docker and Raw
may share one scope. Old Clusters without the field mean `ClusterAgent` and reject
service enrollment. Kubernetes Agents require ClusterAgent. Mode is independent
of runtime and is never automatically converted. Field and status definitions
are in the [CRD reference](../reference/crd.md); console interpretation is in
[Clusters and Nodes](../user-guide/clusters-nodes.md).

In the administrator console, **Cluster management → Create cluster → Per-host access (Docker / Raw)**
creates an empty NodeOnly scope through Gateway. Console creation uses the explicit
logical tenant `default`; it does not infer a tenant from a namespace or expose a
tenant field. Other tenants require the API procedure below. Creation neither
creates Nodes nor installs Agents or issues broad Kubernetes credentials. Open
the created cluster and select **Access management** to issue a node credential.
Alternatively apply a manifest to the management API, or let first authenticated
contact create a new scope. Example for `client_id=lab` and logical tenant `default`:

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Cluster
metadata:
  name: rlark-lab
  labels:
    rlark.io/tenant-id: default
spec:
  agentNamespace: rlark-lab
  managementMode: NodeOnly
```

For another tenant, change the label and issue matching `tenant_id` credentials.
Keep `client_id` a lowercase DNS label whose `rlark-` namespace is at most 63
characters. Do not create anonymous or ownerless Node objects for enrollment.

For explicit creation through Gateway, an administrator can use:

```bash
curl --fail-with-body -X POST "$GATEWAY/api/v1/clusters/node-service" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"cluster_id":"lab","tenant_id":"default"}'
```

Use an HTTPS-protected Gateway endpoint. This creates only the NodeOnly Cluster,
not a Node, namespace or Agent deployment. Keep the returned `data.uid`; existing
Cluster summaries also expose `uid`, `tenantId`, and logical `clientId`. Summary
`id` is the Cluster CR name used for cluster routes; `clientId` is derived only from
a validated canonical `rlark-<client_id>` `agentNamespace` without an
`agentNamespaceConflict`. The console disables issuance and stored-material reads
when `clientId` is unavailable or ambiguous rather than deriving it from `id`; with
an older Gateway that omits `clientId`, it only accepts a valid canonical namespace
parse. Existing names and overlapping scopes are rejected rather than adopted.
After an uncertain response, inspect current scopes before repeating creation. The
console distinguishes an explicit conflict/rejection from an unconfirmed result and
never automatically retries or adopts an existing scope.

## 2. Issue a credential per node

Both access modes use `POST /api/v1/clusters` with explicit `management_mode`,
cluster ID and tenant. Creation has no signing effects. `/clusters/node-service`
remains a compatible NodeOnly-only creation route.

Creation opens a floating dialog over the cluster list, not a separate navigation
page. Closing an unfinished form asks for confirmation; creation and deployment
results remain separate from connection observations.

In cluster details, administrators use **Access management → Add credential**,
enter a stable Node ID and select Docker or Raw. The request uses the logical
`clientId`, current Cluster UID and tenant returned by Gateway, not editable identity
fields or a namespace-derived tenant. Missing or ambiguous cluster identity disables
issuance and stored-material reads. The dialog delivers CA, certificate and private
key as masked text with explicit reveal/hide controls and a copy button labelled
**Copy raw text (contains secret)**. Copy works on the actual secret even while the
text is masked, so the label and tooltip state that it copies raw secret material
rather than the hidden placeholder; a failure asks the user to reveal and copy
manually when hidden, or to select the visible text when already revealed. The
dialog also shows an external-supervisor startup command and, for the Docker
runtime, a copyable Docker Compose deployment sample with `compose.yaml`,
`agent.yaml` and target-host commands. It does not download files or persist
credentials in browser storage. Save protected files before closing; the dialog
asks for confirmation before discarding a delivered key or an unconfirmed signing
warning. Signing errors distinguish an explicit Server
`Rejected` result (no credential issued; correct input and retry) from an
`Unconfirmed` result (a credential may exist; no automatic retry, and the user must
re-verify and explicitly acknowledge before issuing again). Leave protection covers
pending requests, delivered results and recent unconfirmed results. Issuance and
connection observations are independent. Refresh reads current state; it does not
assert which credential an active session uses.

**Access management** lists one row per managed issuance, including credentials
issued before first contact. Search by identity, fingerprint or serial, filter by
status and refresh after an uncertain delivery. A record does not prove delivery.
Search and filters cover loaded records only. Select **Load more credentials**
until the button disappears to search the full history. Refresh starts over.
If the list or the revocation check is unavailable after a confirmed revocation,
the open table keeps that credential marked as revoked. Refresh later to verify
the status; do not repeat the revocation.
Save node keys on first delivery. **View material** is available only for matching
stored Agent bundles; each instance retains one current bundle. Demo mode rejects
node-service provisioning.

For default-tenant ClusterAgent clusters, a verified legacy bundle may appear as
**Legacy · instance unverified**. It matches the logical ID but has no Cluster UID
or known issuance time. Verify the fingerprint against your deployment before
using or revoking it. New issuance preserves that bundle. Replaced legacy bundles
and unregistered node certificates cannot be reconstructed from connection state.

To rotate, add a credential, deploy it, verify its fingerprint on the host, then
select **Revoke** on the previous row and refresh. Reissuance and deletion of a
Node or Cluster do not revoke certificates. Retire credentials before deleting
the Cluster: the console only manages the current instance. Revocation does not
promise immediate termination of established sessions. **Unknown** means the
revocation check is unavailable. Check shared Server storage before retrying.

An authorized administrator can use the Gateway node-service route with the
current Cluster UID. It is separate from Kubernetes Agent signing:

```bash
umask 077
curl --fail-with-body -X POST "$GATEWAY/api/v1/certificates/node-service" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"cluster_id":"lab","cluster_uid":"<current-cluster-uid>","tenant_id":"default","node_id":"machine-a","runtime":"Docker"}' \
  -o node-credential.json
```

The successful response contains `ca_cert`, `node_cert`, `node_key` and the
configured `server_addr`. Inspect HTTP success before extracting these fields;
the output file contains a private key and must not enter logs or source control.
Provision the CA, certificate and key as separate protected files for the Agent.
Gateway uses the existing Server-generated key mode and delivers the key only
in this response, without storing a Secret or exposing a key-retrieval API.
If the response is lost, there is no signing receipt to recover it. Do not retry
automatically: the Server may have signed already, and explicit reissuance does
not revoke the earlier credential. The request ID only correlates the attempt.
Field and failure contracts are in the [API reference](../api/reference.md).

Alternatively use the authenticated Server `POST /api/core/v1/certificates/issue` endpoint:

```json
{"profile":"node-service","node":{"clusterID":"lab","nodeID":"machine-a","runtime":"Docker"}}
```

Use `Raw` for bare-metal services. On the direct Server route, optional `node.tenantID` defaults to `default`,
independently of namespace placement. Keep the returned private key secure.
Retain Cluster ID, Node ID, runtime and tenant when rotating credentials; hostname
or address is not identity. This role grants no Task, Secret or namespace-wide
Kubernetes Agent permission.

## 3. Start the Agent

### Docker container deployment (first sample)

For the Docker runtime, run the node-management Agent as a Docker container on a
Linux Docker host with Docker Compose. This sample does not use systemd or a host
binary installation. The console generates copyable `compose.yaml` and
`agent.yaml` files after credential issuance; credentials remain one-time
`SensitiveText` delivery and are mounted read-only as files.

Target directory layout:

```text
/opt/rlark/agent-node/
├── compose.yaml
├── agent.yaml
├── certs/
│   ├── ca.crt          # 0644
│   ├── node.crt        # 0644
│   └── node.key        # 0600
└── state/              # 0700, persistent Agent-private metadata
```

`agent.yaml` uses the startup v1 contract:

```yaml
version: v1
options:
  mode: node
  agent-type: docker
  server-address: https://server.example:8443
  ca-cert: /etc/rlark/certs/ca.crt
  client-cert: /etc/rlark/certs/node.crt
  client-key: /etc/rlark/certs/node.key
  node-state-dir: /var/lib/rlark/agent
  metrics-bind-address: :8081
```

`compose.yaml` mounts `agent.yaml` and the three certificate files read-only,
persists `state/` at `/var/lib/rlark/agent`, publishes the health/metrics port on
`127.0.0.1:8081`, and uses `/usr/local/bin/agent healthcheck --url
http://127.0.0.1:8081/readyz` for the container health check. The service uses
`restart: unless-stopped`; Docker manages restart instead of systemd. Set up and
start it with:

```bash
umask 077
install -d -m 0700 /opt/rlark/agent-node
install -d -m 0755 /opt/rlark/agent-node/certs
install -d -m 0700 /opt/rlark/agent-node/state
# Write compose.yaml, agent.yaml and certs/{ca.crt,node.crt,node.key}, then:
chmod 0600 /opt/rlark/agent-node/certs/node.key
chmod 0644 /opt/rlark/agent-node/certs/ca.crt /opt/rlark/agent-node/certs/node.crt
cd /opt/rlark/agent-node
docker compose up -d
docker compose ps
docker compose logs -f rlark-agent-node
```

Keep `/opt/rlark/agent-node/state` mounted across container restarts and
recreations. It stores `node-labels.json` and `node-annotations.json` bound to the
Cluster/Tenant/Node identity and management Node UID; deleting or replacing the
management Node while retaining old state reports a UID conflict rather than
silently adopting it. Remove or archive incompatible state only through the
manual recovery procedure below.

Docker probing is disabled by default. Enabling the optional Docker version
probe adds `docker-endpoint: unix:///var/run/docker.sock` and mounts
`/var/run/docker.sock:/var/run/docker.sock:ro`. Mounting the Docker socket is
root-equivalent host capability even though the Agent currently performs only a
read-only `GET /version`; enable it only in trusted environments or isolated
experiments. Probe success never enables workload execution.

### DinD experimental nodes (development only)

For experiments, a `docker:dind` container can act as an isolated simulated node.
Each DinD instance receives its own stable Node ID and issued Docker credential,
its own Compose project directory and state directory, and a route/DNS path to
the control-plane Server address. If the Docker backend probe is tested, mount
the DinD container's own inner `/var/run/docker.sock` into its Agent container;
do not mount the outer host socket. DinD itself is a privileged development
harness and is not the recommended production Agent runtime. Multiple simulated
nodes must not share credentials or state directories. The Agent container
itself does not require `--privileged` or host networking; only outbound HTTPS
to Server is required.

### Manual startup

The same fields are available through startup v1 YAML `options`, `check-config`
and redacted `print-config`. See [Configuration](../reference/configuration.md).
`rlark-agent healthcheck --url http://127.0.0.1:8081/readyz` checks the local
readiness endpoint without loading credentials or contacting the control plane.

```bash
agent --mode=node --agent-type=docker \
  --server-address=https://server.example:8443 \
  --ca-cert=/etc/rlark/ca.crt \
  --client-cert=/etc/rlark/node.crt --client-key=/etc/rlark/node.key \
  --node-state-dir=/var/lib/rlark/agent
```

Provision the state directory for the Agent's OS user with mode 0700. Docker
probing is disabled by default; explicitly set `--docker-endpoint=unix:///path`
for a read-only version probe. Probe success does not enable execution.

For Docker execution preview, preload workload images on the local Engine and
add `--docker-endpoint=unix:///var/run/docker.sock` and
`--docker-execution-enabled=true` to the supervised command. Run one executor per
node identity and preserve its private state directory and ownership token.
Docker socket access grants administrator power; restrict process and host access.
Server writes the authenticated tenant into Node identity. Legacy empty tenant
identity is populated only after matching certificate, tenant metadata and Cluster
ownership; a conflicting nonempty identity is rejected.
The [UniversalPod contract](../api/reference.md#universalpod-control-plane-preview)
defines accepted fields and cleanup. The [example Task](../examples/universalpod-task.yaml)
must use the enrolled Node name, matching tenant/Cluster namespace, preloaded images
and restart policy `Never`. Full Task/Job user-management acceptance is distinct
from local Engine and Host integration checks.

## 4. Observe and manage

First controlled authenticated contact enrolls the Node without pre-creation.
Competing instances are rejected; a crashed instance may delay replacement up to
60 seconds plus retry. Check connection, service health, backend probe and label/annotation
application separately. Reports older than 30 seconds cannot establish service
health. NodeOnly Cluster Agent connectivity is **not applicable**. A healthy
cluster still has no execution readiness; unknown inventory/workloads are not
zero capacity/load. The device summary shows “Device inventory not reported”
when a Docker/Raw Node has no capacity or allocatable observation.

Use [Node labels and metadata](nodes.md#node-labels-and-managed-metadata) for
durable intent and the metadata table workflow. Docker/Raw support continuous
label and annotation maintenance in the console. One-shot native editing and
deletion controls remain visible but disabled with an unsupported-runtime explanation;
administrator descriptions remain separate and editable. Scheduling toggles save
intent only. Drain/recover/unmanage and workload actions are unavailable. Direct
API unsupported operations report invalid validation without executing them;
remove the intent and check validation for the current generation. Mixed-runtime
batches report per-node partial success rather than transaction success.

## Recovery and security

The Kubernetes `sidecar-containers` option is cluster-only. Docker/Raw node
services reject explicit CLI or v1 YAML settings, including `auto`; their startup
does not discover Kubernetes Runtime capabilities or enable workload sidecars.

### Residual state after Node deletion

These files are Agent-private metadata state, not Docker container labels or
workload data. Removing a management Node is not an instruction to erase them.
A UID conflict is a safety stop: the Agent cannot prove that the new record owns
the old state. Recovery is a manual local procedure, not automatic adoption or a
Gateway action. If the old identity cannot be established, leave the files intact
and investigate before restarting with replacement state.

Docker/Raw private `node-labels.json` and `node-annotations.json` bind ownership
to the management Node UID. Deleting or recreating that Node does not remove
these files; the new UID reports `Conflict / LocalStateIdentityConflict` until
the incompatible file is explicitly handled. Stop the Agent, verify the old
identity and UID, back up the private state securely, and move only the confirmed
incompatible file aside before restarting. Do not edit its UID to adopt old state,
reset the other file unnecessarily, or expose the backup's metadata. The new
Node's Spec then supplies the desired state. Kubernetes uses native ownership
annotations instead; its conditional cleanup procedure is in
[residual backend metadata](nodes.md#residual-backend-metadata-after-deletion-kubernetes).

### Access and upgrade boundaries

- Server startup waits for the Cluster watch cache to synchronize. A missing scope
  observation rejects routine requests as unavailable; retry without deleting the
  Node. Tenant, mode, lifecycle and instance changes are checked against a direct
  API read. Duplicate namespace claims are rejected after the watch observes them,
  not atomically at creation; operators must avoid overlapping Cluster scopes.
  See the [Server implementation contract](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md)
  for lookup and revocation-store load boundaries.

- Deploy management CRDs and Server with annotation-field support before Agents
  that send annotation reports. Server versions without these wire fields reject
  them as unknown input. A Server with annotation support accepts legacy reports
  without annotation fields, but those reports do not establish annotation
  application or freshness.
- On scope/mode/tenant/identity mismatch, correct the authoritative configuration
  and restart the service. The Server does not adopt foreign Nodes or authorize
  old Nodes after same-name Cluster recreation. Restore delisted Clusters through
  an authorized administrator before reconnecting.
- Before migrating a legacy Docker/Raw scope, verify ownership and the absence of
  Kubernetes Agents/workloads, stop Agents, explicitly patch
  `spec.managementMode: NodeOnly`, then restart. Do not convert a live unified
  cluster merely to bypass denial. This is not transactional online conversion
  or immediate teardown of established tunnels/direct Kubernetes tokens.
- Permission denial and revoked/expired credentials stop the Agent; use valid
  replacement credentials and an external supervisor. Durable multi-Server
  revocation requires a shared configured store. Without it the revocation API is unavailable.
- Corrupt or foreign label/annotation state blocks application. Investigate before explicitly
  moving incompatible state aside; do not overwrite it to force success.
  The previous metadata remains when intent is invalid or exceeds local state limits.
  Label and annotation files are independent; repairing one does not reset the
  other's ownership. Missing observations are not proof of an empty backend.
- `--metrics-bind-address=0` disables the local health/metrics listener. Listener
  failure exits the process; normal graceful shutdown ends only its own session.

Implementation details: [Server admission and sessions](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md),
[Agent persistence and supervision](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md),
and [Cluster health reconciliation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/controllermanager/cluster/README.md).
