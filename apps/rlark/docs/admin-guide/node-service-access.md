# Docker / Raw node service access (development)

## Supported scope

Linux Docker/Raw host processes support authenticated node management and durable
labels and annotations, **not workload execution**. Cluster, embedded and managed composition,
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

The **Create Cluster** page generates a NodeOnly manifest labelled **not created
yet**, not an Agent deployment or broad Kubernetes credential. Apply it to the
management API, or let first authenticated contact create a new scope. Example
for `client_id=lab` and logical tenant `default`:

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

## 2. Issue a credential per node

An authorized administrator uses the existing authenticated Server
`POST /api/core/v1/certificates/issue` endpoint, not the Gateway's Kubernetes Agent signing workflow:

```json
{"profile":"node-service","node":{"clusterID":"lab","nodeID":"machine-a","runtime":"Docker"}}
```

Use `Raw` for bare-metal services. Optional `node.tenantID` defaults to `default`,
independently of namespace placement. Keep the returned private key secure.
Retain Cluster ID, Node ID, runtime and tenant when rotating credentials; hostname
or address is not identity. This role grants no Task, Secret or namespace-wide
Kubernetes Agent permission.

## 3. Start the Agent

```bash
agent --mode=node --agent-type=docker \
  --server-address=https://server.example:8443 \
  --ca-cert=/etc/rlark/ca.crt \
  --client-cert=/etc/rlark/node.crt --client-key=/etc/rlark/node.key \
  --node-state-dir=/var/lib/rlark/agent
```

The same fields are available through startup v1 YAML `options`, `check-config`
and redacted `print-config`. See [Configuration](../reference/configuration.md).
Provision the state directory for the Agent's OS user with mode 0700. Docker
probing is disabled by default; explicitly set `--docker-endpoint=unix:///path`
for a read-only version probe. Probe success does not enable execution.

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
durable intent and the existing single-edit workflow. Docker/Raw backend label editing is disabled in the console;
control-plane administrator metadata remains editable. Durable backend labels
and annotations are managed through the API, not the console. Scheduling toggles save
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
  revocation requires a shared configured store. Without it, revocation is
  Server-local and does not survive restart as a durable guarantee.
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
