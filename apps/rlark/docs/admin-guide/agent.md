# Agent Installation and Upgrade

## Installation

The Kubernetes deployment and upgrade instructions below do not apply to
Docker/Raw. For the development-stage Linux node-only service path, independent
credentials and its non-execution limitations, see [node service access](node-service-access.md).

Before installation, verify the Cluster management mode described in the
[CRD reference](../reference/crd.md). For legacy scope migration and enrollment
denial recovery, follow [node service access](node-service-access.md).

The Agent runs in each data-plane cluster. A Kubernetes installation created by `rlarkadm` uses:

- `rlark-agent` Deployment with `--mode=cluster` for cluster-wide synchronization.
- `rlark-agent-node` DaemonSet with `--mode=node` for node networking and image pre-pull. It is scheduled only on Nodes labeled `rlark.io/enabled=true`; only those Nodes are reported as active to the management plane. RLark-created Kubernetes Task workloads also require this label, so a user-provided node selector cannot place a Task on another matching Kubernetes Node. If the label is later removed or the local Node disappears, the cluster Agent retains the management Node record and marks it `Offline`.

### Prerequisites

- A Kubernetes cluster with `kubectl` access.
- Kubernetes v1.29 or later with the `SidecarContainers` feature gate in effect to keep native sidecar containers. Older clusters, and clusters where the gate or the nodes do not honor `Container.restartPolicy`, still run with declared sidecars lowered into ordinary containers; see [Sidecar Containers and the Minimum Kubernetes Version](#sidecar-containers-and-the-minimum-kubernetes-version).
- Outbound connectivity to the Server HTTPS/WSS port, normally 8443.
- A CA certificate, Agent certificate, and Agent private key issued for the cluster.
- The Server hostname or IP included in its TLS certificate.

### Install with rlarkadm (Recommended)

There is no `rlarkagent` command. Save the certificate values from the admin console or Gateway API in a `DeployConfig`, then run `rlarkadm install`:

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://rlark.example.com:8443
cert:
  ca-cert: /path/to/ca-cert.pem
  agent-cert: /path/to/agent-cert.pem
  agent-key: /path/to/agent-key.pem
kubernetes:
  kubeconfig: ~/.kube/config
  agent-image: ghcr.io/rlinf/rlark:v0.1.1
  image: ghcr.io/rlinf/rlark:v0.1.1
  # containerd-socket: /run/k3s/containerd/containerd.sock
```

The three certificate fields accept either inline PEM or an existing file path. Set a non-empty RLark tools/sidecar image using `kubernetes.image`; Kubernetes cluster-mode Task assembly rejects a missing image at startup. This shared image field can also serve as the component-image fallback, but `kubernetes.agent-image` alone does not supply the Task tools image. Label every Node that should run the node Agent before installation:

```bash
kubectl label node <node-name> rlark.io/enabled=true
```

Start from the maintained example:

```bash
cp apps/rlark/docs/examples/deploy-data-plane.yaml deploy-data-plane.yaml
rlarkadm install -f deploy-data-plane.yaml
```

Do not combine cluster and node modes in one Deployment for a multi-node Kubernetes data plane. `rlarkadm` creates the correct Deployment and DaemonSet, certificate Secret, RBAC, socket mounts, and container-runtime mount.

For a manually supervised local process, `--mode=cluster --node-startup=embedded` adds this machine's node services, not remote deployment. Supply both roles' dependencies and `--node-name`; cluster metrics use `:8081`, embedded node health/metrics/pprof use `:8082` by default. Both roles share the certificate-derived management scope and local Kubernetes API, but retain separate cluster and `node-agent:<node-name>` tunnel roles. Node startup is not gated by cluster leadership. Any fatal role error cancels and joins the whole process (including HTTP shutdown and node informers); stopping does not delete workloads or release Task finalizers. Embedded health reflects local node readiness, not a proof that every cluster controller is ready. Avoid also starting another node agent on the same machine/socket. The legacy combined mode is removed; external remains default and `managed` is not implemented. This is not a new HA/backend-identity guarantee: replicas must still use the same Kubernetes data plane.

Agent supports a startup-only `--config` file and the `check-config` and redacted `print-config` subcommands. These do not accept DeployConfig; see [startup schema, environment compatibility and validation](../reference/configuration.md#agent-startup-file-and-validation). Invalid initial configuration fails before clients/workers. Correct it and restart; the file is not reloaded at runtime, and no managed rollout is available.

Normal startup checks local Kubernetes `/version` and, for node/embedded, local Node existence under a 30-second deadline. It then starts a supervised bootstrap tunnel and waits up to 30 seconds for its WebSocket handshake: Server completes first registration (management namespace, ServiceAccount and RBAC) before accepting the upgrade. Only then does a separate 30-second management preflight read Tasks for cluster and DomainPeers/Pods (plus Tasks when pre-pull is enabled) for node/embedded. Forbidden/NotFound and API timeout/unavailability are retried within that deadline to allow registration permissions to propagate; persistent denial still fails closed. All selected roles finish Build/Setup before business workers and the local proxy HTTP server start. Embedded adds its node-role tunnel after preparation, without duplicating the bootstrap cluster tunnel. Node informer initial sync has its own 30-second deadline. Registration, preflight or Build failure cancels and joins the bootstrap tunnel; registered management objects are not rolled back. Restore access/configuration and restart to recover. These checks do not replace future-operation authorization or prove backend identity.

Shutdown and failed listener startup close/join NodeServer's private in-memory HTTP service as well as its socket cancellation worker. At shutdown, private HTTP admission, keepalive connections, and host watches stop before waiting for workload connections to drain; concurrent stop calls are safe. Private dials wait for HTTP acceptance instead of accumulating unaccepted buffered peers. The image monitor closes its process-owned containerd connection after workers stop. Existing connection drain timeout and workload ownership semantics are unchanged.

For bidirectional connection relays, the 60-second drain budget starts only after one copy direction ends; it does not limit ongoing traffic. If a connection rejects read deadlines (for example, an SSH channel), expiry closes only the two relayed stream connections, not the shared SSH session or unrelated channels. If both directions finish earlier, the fallback timer is canceled or joined before the relay returns. This does not change the separate NodeServer workload drain budget or provide an upgrade continuity guarantee.

Agent's internal proxy HTTP listener also uses unbuffered Pipe admission so pending dials cannot leave unaccepted peers behind on shutdown. Its existing HTTP shutdown budget remains three seconds, followed by forced connection closure if graceful shutdown times out; the shutdown worker is joined even when serving fails.

NodeServer's private HTTP dial waits at most 30 seconds for acceptance, matching the remote dial timeout. This bounds connection admission only, not established traffic or host watches.

### Local NodeServer socket publication

NodeServer uses the configured `--nodeserver-unix-socket` as a stable relative link. A
`node socket publication conflict` means the candidate cannot safely publish or clean up its
socket; startup can fail instead of automatically taking over. Existing canonical links,
including dangling links, are accepted when unchanged. Unexpected files, direct sockets,
external links or links to non-sockets are rejected and preserved.

Use a trusted socket directory with compatible Agent filesystem permissions and `flock`
support on Linux or macOS. **Do not delete or replace `<stable-socket>.lock` while an Agent
uses the directory.** Older Agents that ignore the lock and arbitrary filesystem writers
are not fenced by it; unsupported platforms reject publication.

On conflict, inspect the stable link, its target and the reported private socket, check for
concurrent Agents or external writers, and stop unintended users before any operator cleanup.
Restart the candidate after resolving the cause. A predecessor socket disappearing or changing
can invalidate preparation even when the link text is unchanged. Cleanup errors preserve uncertain
objects; no automatic predecessor restoration or crash-time orphan deletion is provided.

Socket replacement does not guarantee end-to-end rolling-upgrade continuity or enable DaemonSet
surge. See the [NodeServer package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/nodeserver/README.md)
for identity checks, atomic publication and bounded cleanup.

### Connection setup and shutdown

Credential lookup and subsequent connection setup have separate 30-second budgets. Established
traffic is not limited by these setup timers. Shutdown stops admission and drains tracked traffic
under `--nodeserver-drain-timeout`; expiry closes both ends and cancels pending setup. An unexpected
listener error also drains tracked connections. Providers must honor cancellation: an arbitrary
blocked provider can still delay exit. NodeServer logs omit target query parameters.

Applications must handle interrupted connections: no automatic retry or replay is provided, and
a process crash can interrupt established traffic. Restart prepares a fresh listener; publication
conflicts need the investigation above. Cancellation hooks, late dial handling and private HTTP
shutdown are described in the [NodeServer package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/nodeserver/README.md).

#### Listener failure during draining

An unexpected listener error marks the Agent NotReady and stops new socket connections and
private HTTP service, but waits for existing workload connections under the same drain budget
as normal shutdown (default: 30 minutes) before returning the error to the Agent. Existing
relays may still carry traffic. During this wait, the stable link points to the closed listener's
socket and new sidecar connections are refused; post-drain cleanup removes the private socket
but leaves the stable link dangling.

The standard node Agent deployment has a readiness probe, not a liveness probe: NotReady alone
does not restart the container. Do not expect immediate restart on listener failure. Check Agent
logs and existing workload connections before deciding whether to let draining finish or manually
restart the Agent; manual restart may interrupt those connections. Reducing
`--nodeserver-drain-timeout` also reduces the grace period for normal shutdown. This setting is
not a strict exit deadline: a provider that ignores cancellation can delay exit even after
connections are forcibly closed. Custom probes and external supervisors can impose different
restart behavior.

The separate `RelayStreams` helper used by SSH services does not have this forced-close fallback. When a stream does not implement read deadlines, it emits a verbosity-1 diagnostic with the copy direction; drain still relies on available half-close operations and peer completion. This diagnostic does not impose a shutdown bound.

`rlarkadm` assigns the node Agent a dedicated `rlark-agent-node` ServiceAccount. Its local-cluster RBAC is limited to reading the current Node and listing/watching Node events; it does not inherit the cluster Agent's resource-management permissions.

Cluster startup (external or embedded) also requires management `ClusterUpgradeJob` read access. This dependency is checked after bootstrap registration under the management preflight deadline; persistent denial or a missing CRD prevents business workers from starting. Node-only startup does not require this resource. Upgrade controller setup belongs to cluster Build and starts only with its manager.

### Task Runtime startup and shutdown

Inspect admission through the management API, for example `kubectl --kubeconfig <management-kubeconfig> get tasks.rlinf.io <task-name> -n <management-namespace> -o yaml`. `status.conditions[type=ExecutionAdmitted]` reports permanent rejection as `False` / `ExecutionAdmissionFailed`, with the reason detail and observed generation. Correct the Task configuration or restore required Agent capabilities; relevant changes and periodic resync retry admission without ordinary error backoff. Passing admission changes the Condition to `True`, not workload Ready. Rejection does not change Phase or destroy existing workloads/claims; deletion and suspension still perform identity-only cleanup. Completed suspension/reset removes the admission Condition. Transient API/transport or Status publication failures remain retryable errors.

The assembled Runtime checks inventory advertisements/interfaces at startup. Normal Task execution also validates compiled/bound requirements before lifecycle/workload writes; unsupported required Environment, units, projections or profiles fail closed without claiming a new Task. Invalid configuration does not release existing claims. Deletion/suspension and Node Drain cleanup still use ownership-proven inventory, not current Spec compilation. See [admission and recovery boundaries](../developer-guide/runtime-provider.md#capability-to-package-documentation-index).

The Kubernetes cluster Agent builds one complete Task execution assembly before installing its pull, observation and resync components. Invalid dependencies, observation mappings or denied/indeterminate observation permissions abort startup before managers run. Installation failures are fatal too: restart with corrected configuration rather than running a partially installed Agent. Build's metadata/permission preflight has a 30-second deadline and starts no workload watches or writes.

Task execution replicas sharing a management namespace and Agent Kind must connect to the same Kubernetes data plane. Do not use the same logical Agent scope for different kubeconfigs pointing to different clusters; backend identity is not automatically checked. Node Agents remain separate node services, not independent Task owners.

On shutdown, manager context cancellation stops and joins Task observation workers together with the other manager-owned components. Shutdown itself does not delete Task workloads or release finalizers; the next Agent resumes reconciliation from management Tasks and current Runtime state. Task assembly contributes no flags of its own, no Task schema fields, and no Docker/Raw workload support.

### Verification

```bash
kubectl get deployment/rlark-agent daemonset/rlark-agent-node -n rlark-system
kubectl rollout status deployment/rlark-agent -n rlark-system
kubectl rollout status daemonset/rlark-agent-node -n rlark-system

kubectl logs -n rlark-system deployment/rlark-agent --tail=100
kubectl logs -n rlark-system daemonset/rlark-agent-node --tail=100

# Verify registered resources through the UI proxy to Gateway.
kubectl port-forward -n rlark-system svc/rlark-ui 8080:80
curl --fail http://localhost:8080/api/v1/rlinf.io/v1alpha1/nodes
```

Port 8443 belongs to Server tunnel and proxy traffic; it is not the Gateway REST endpoint. Agent exposes metrics on `:8081` but has no dedicated HTTP health route, so use rollout status, logs, and resource registration.

### Connection Status and Heartbeats

The Server maintains the cluster Agent's `heartbeat` Lease in the registered cluster namespace for cluster connectivity. Each node Agent maintains a dedicated `node-heartbeat-<node-name>` Lease in that same namespace. The Node controller treats only the node-specific Lease as authoritative for that Node: a fresh renewal marks it online and an expired Lease marks it offline with `AgentLeaseExpired`.

A registered Node without its dedicated Lease is marked `Offline` with `NodeAgentLeaseMissing`; a cluster Agent heartbeat never makes such a Node online. This means a Node must run `rlark-agent-node` and retain a live tunnel to be online, even when the cluster Agent remains connected.

The Nodes and Clusters views display the connection state, the node Lease-derived last heartbeat, and the last connection-state transition time. Agents renew heartbeat Leases every 15 seconds, and the default Lease duration is 45 seconds; a Node is marked `Offline` when its node Lease expires. A reconnecting Agent resumes renewal immediately, so a completed Agent restart does not wait for the previous Lease to expire before the Node becomes online again. The cluster detail view keeps every cluster Node visible, including offline and non-worker Nodes; an information control next to an offline status shows the last online time.

### Verification Checklist

| Check | Expected Result |
|-------|-----------------|
| Cluster Agent | `rlark-agent` Deployment is available |
| Node Agents | `rlark-agent-node` desired and ready counts match |
| Connection | Logs show successful Server connection without repeated TLS errors |
| Cluster status | Cluster is online in the admin console |
| Node registration | Worker nodes appear with the expected labels and capacity |
| Task creation | A test Job creates and runs its Task workload |
| Networking | Network sidecar and SSH work when `kubernetes.image` is configured |

## Upgrade

Review the [Release Notes](../reference/changelog.md), back up manifests and certificates, and test on a non-critical cluster. Update both Agent workloads to the same release as the control plane:

```bash
kubectl set image deployment/rlark-agent agent=<new-image> -n rlark-system
kubectl set image daemonset/rlark-agent-node agent=<new-image> -n rlark-system
kubectl rollout status deployment/rlark-agent -n rlark-system
kubectl rollout status daemonset/rlark-agent-node -n rlark-system
```

Alternatively, update `agent-image` in the deployment configuration and run `rlarkadm install -f deploy-data-plane.yaml`. There is no `rlarkagent upgrade` command.

The steps above upgrade one cluster manually and have no automatic rollback. To upgrade several clusters as a batch with concurrency control, status aggregation, and rollback to the last successful state, use an upgrade job instead; see [Cluster Upgrade](upgrade.md). The remainder of this section covers compatibility concerns that apply to either method.

### Cluster Resource Migration

After the control plane and Agent are upgraded to a release containing the `Cluster` CRD, the Server creates one cluster-scoped `Cluster` object when each previously registered cluster Agent next connects. The object name and `spec.agentNamespace` retain the existing `rlark-<cluster-id>` value. `spec.agentNamespace` is the authoritative management placement for that Agent's heartbeat Lease and Node CRs; Controllers aggregate only Nodes in that namespace, not Nodes selected by a mutable label. During Agent registration, the Server reconciles the legacy `rlark.io/cluster-id` label for Nodes in `spec.agentNamespace` as a compatibility lookup value while retaining legacy cluster IDs; it does not rename or copy the Node CRs or heartbeat Leases.

The migration is idempotent: reconnecting an Agent does not overwrite an existing `Cluster` specification, and Nodes already in the Agent namespace remain associated with that Cluster. The Agent reports Kubernetes-derived node capacity and health fields only; the control plane owns the Node connection phase, heartbeat timestamps, and `Ready` condition from the node Agent Lease. Upgrade the control plane before the data-plane Agents, then verify the backfill after every legacy cluster Agent has reconnected:

```bash
kubectl get clusters.rlinf.io
kubectl get cluster <cluster-id> -o jsonpath='{.spec.agentNamespace}{"\n"}'
```

A legacy cluster that has not reconnected is not guessed or synthesized. Keep its Agent credentials and configuration intact, restore connectivity, and wait for its next successful Server connection before treating migration as complete.

## Configuration Reference

| Flag | Default | Description |
|------|---------|-------------|
| `--mode` | `cluster` | `cluster` or `node`; Kubernetes `rlarkadm` uses separate workloads; local composition uses `--node-startup=embedded` |
| `--agent-type` | `kubernetes` | Case-insensitive startup selector; this Kubernetes deployment flow does not install Docker/Raw services. See [node service access](node-service-access.md) |
| `--server-address` | `https://localhost:8443` | Server HTTPS/WSS address |
| `--metrics-bind-address` | `:8081` | Metrics listen address |
| `--image` | `""` | RLark tools/network/SSH image; non-empty required by Kubernetes cluster-mode Task assembly |
| `--task-runtime-resync-period` | `15m` | Base period for the bounded cluster-mode Task Runtime repair scan; intervals use 80–120% jitter, `0` disables it, and negative values are invalid in cluster mode; node-only mode accepts the shared flag but does not run the scanner |
| `--enable-cross-cluster-direct` | `true` | Not implemented; cross-cluster traffic always uses the SSH relay |
| `--sidecar-containers` | `auto` | Cluster-only selection of how declared sidecars are realized: `auto`, `enabled` or `disabled`; see [Agent sidecar containers mode](../reference/configuration.md#agent-sidecar-containers-mode) |
| `--containerd-socket` | `/run/containerd/containerd.sock` | Node Agent containerd socket |

See [Configuration Reference](../reference/configuration.md#rlark-agent) for the complete list, including legacy flags that the Agent still accepts without acting on them.

The Runtime/Workload coordinator is the production writer for Deployment and StatefulSet Tasks. `--task-runtime-push-controller-workers` configures concurrency for each registered workload root watch; raising it changes watch processing concurrency only and does not change which component writes Task Status. For the split between the hint-emitting push path and the pull path that performs verified observation and Status updates, see the [Kubernetes Task controller documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/README.md).

A node Agent monitors each relevant image for a bounded window: it reports a waiting entry to the management Node status as soon as monitoring starts, then the download activity it observes on its node. The window is 30 minutes and is not extended by observed activity; an image not confirmed present within it has its entry dropped instead of accumulating waiting time indefinitely, and monitoring is re-armed a bounded number of times per Task revision. Reported byte counters describe node-level download activity and are not attributed to one image, so a concurrent pull of an unrelated image can inflate them. For the monitoring mechanism and its failure and recovery behavior, see the [image pull monitoring documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/imagepull/README.md).

Task observation starts only after the Agent verifies its own permissions: root `get/list/watch`, Pod `get/list/watch` for the declared instance profiles, and ReplicaSet `get` for the Deployment profile. The credentials must also permit creating self-access reviews, and Runtime roots never require `/status` write permission for observation. A denied, indeterminate, or failed check stops startup instead of being interpreted as empty inventory, and no partial Task observer starts; repair the applicable RBAC or API availability and restart. Task root and secondary Pod watches stay inside the local workload namespace `rlark-system`, which does not restrict the separate cluster-wide Node/Pod reporting controllers. For the review mechanism, its deadline, and cache scoping, see the [Kubernetes Task controller documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/README.md) and the [scoped observation documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/observation/README.md).

**Worker flag upgrade/rollback:** remove `--task-deployment-push-controller-workers` and `--task-statefulset-push-controller-workers` from deployment arguments and use `--task-runtime-push-controller-workers` (default `8`). Old names are not aliases and are rejected. If their values differed, choose an explicit shared concurrency budget; using the larger value preserves the previous upper per-root allowance, but may increase total concurrency. When rolling back to an Agent that predates the shared flag, restore its two supported flags. Do not run old and new Agents concurrently as workload/Task Status writers.

The Ray-on-Kubernetes Workload Adapter supports Deployment and StatefulSet carriers.

The cluster Agent runs one repair scan immediately after startup and repeats it at the configured jittered interval. The scan emits full-reconciliation hints and does not mutate Tasks or Runtime objects directly. A transient management API list failure is logged and retried in a later round without stopping the Agent. Disabling the scan removes this recovery path for lost watch events and should be done only when another operational mechanism guarantees convergence. For the pagination, budget, and claim-eligibility rules the scan shares with reconciliation, see the [Task execution package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/execution/README.md).

During an Agent upgrade, primary workloads created by a previous Task controller are recognized without an upgrade-triggered rollout, so changing the Agent version alone does not restart their running Pods. Desired-field convergence, including repair of out-of-band drift, resumes from a later Task generation. The adoption contract and its mechanism are described in [Runtime, Workload, and Environment Boundary](../developer-guide/runtime-provider.md).

Do not change `spec.runtime.kind` or `spec.runtime.name` to migrate an already claimed Task. The Agent freezes the claimed Runtime, so such an edit leaves the existing workload running, applies no other Spec change from that generation, and keeps the Task waiting until the original value is restored or the Task is deleted and recreated. See [Runtime, Workload, and Environment Boundary](../developer-guide/runtime-provider.md) for the ownership contract.

Upper-layer services should not change `spec.workload.kind` on an already claimed Kubernetes Task as their normal workflow. Replace the Task with a new UID—or use the Job restart/replacement workflow—to change carrier kind. If a direct edit nevertheless reaches the Agent, it invokes a narrow, recoverable compatibility path between Deployment and StatefulSet: the Agent first cleans up and confirms absence of the old carrier and every old `DeleteOnTaskCleanup` auxiliary object, including the Ray head Service, while retaining shared Ray ConfigMaps. Referenced external PVCs are outside RLark ownership. It then switches the frozen claimed Workload selector and creates the new carrier on a later reconciliation. Ownership conflicts or incomplete evidence block migration. This fallback can interrupt the workload and provides neither cross-Runtime migration nor transactional rollback; it exists to prevent leaked resources and stale claim metadata, not to replace Task replacement.

Task deletion, stop, and restart remain pending until every task-owned `DeleteOnTaskCleanup` object is confirmed absent. This includes the primary Deployment or StatefulSet and a Ray head Task's UID-owned head Service. Shared Ray bootstrap ConfigMaps are retained; referenced external PVCs are not part of cleanup inventory. A snapshot or deletion failure keeps the Task finalizer so reconciliation can recover safely.

The Ray head Service uses replacement semantics when an RLark-owned selector, port, type, readiness-publication setting, or canonical metadata field drifts. The Agent UID-fences and deletes the current Service, then recreates it on a later reconciliation after absence is observed. This may briefly interrupt access and may allocate different Service addresses or ports. Kubernetes-materialized defaults and allocations, including ClusterIP, IP family fields, NodePort, default protocol and target port, and unrelated metadata, are excluded from the drift projection and do not by themselves trigger replacement.

When a Job is deleted, an owned Task without the Agent cleanup finalizer was never claimed and has no Agent-created Runtime effect to stop. The Job controller deletes that Task directly instead of waiting for its Status to become `Stopped`; this allows unsupported Pending Tasks to disappear with their Job. Tasks carrying the Agent cleanup finalizer still follow the normal stop and Agent cleanup protocol.

Cleanup uses the previously claimed Task identity and the Runtime object snapshot, rather than requiring the current workload Spec to remain decodable. A claimed Task that becomes unsupported or loses its Kubernetes workload Spec can therefore still remove its provably owned primary workload and Ray head Service and release its finalizer while retaining shared Ray ConfigMaps. Referenced external PVCs remain untouched. Workload status events use targeted observation of the changed workload and its Pods; they do not trigger a full managed-resource scan.

Each successful Task pull reconciliation emits one structured `Task reconciliation completed` summary with `task`, `outcome`, `retryClass`, effective `retryAfter`, and a stable `reason` such as `RuntimeSelectorChanged`, `WorkloadSelectorChanged`, `CarrierSelectorChanged`, or `ClaimedByOtherHost`. Repeated two-second in-progress reconciliations with the same outcome, retry class, and reason are summarized at most once per minute; a reason or outcome change is logged immediately. Failed reconciliations return the error to controller-runtime and do not emit this summary, avoiding a duplicate error log.

### Sidecar Containers and the Minimum Kubernetes Version

RLark declares its cross-domain network sidecar and the TensorBoard sidecar as Kubernetes restartable init containers. An API Server that does not honor `Container.restartPolicy` turns such a sidecar into an ordinary init container that never terminates, and the Pod stays in `Init:0/N` forever. `--sidecar-containers` selects whether the cluster Agent keeps that native form or lowers every declared sidecar into an ordinary container; for the three values, their resolution rules, the capability boundary of `auto`, and the deprecated environment override, see [Agent sidecar containers mode](../reference/configuration.md#agent-sidecar-containers-mode).

Choose the value as follows:

- Leave the default `auto` on clusters whose API Server version can be read at Agent startup and whose `SidecarContainers` feature gate keeps its version default.
- Pin `disabled` when the API Server is older than v1.29, when it disables the `SidecarContainers` gate, when kubelet or the nodes do not honor `Container.restartPolicy`, or when the Agent must start even though the version cannot be read.
- Pin `enabled` only when the native form is known to work and you want to skip the version read.

Operational consequences:

- A wrong `enabled` on a cluster without native support leaves new Task Pods in `Init:0/N`. Recover by setting `--sidecar-containers=disabled` and restarting the cluster Agent, or by upgrading the data plane and restarting it. Existing stuck Pods are replaced when their Task is reconciled again.
- With `auto`, an unreadable or unparsable API Server version fails Agent startup instead of guessing. Restore API Server reachability, or pin `enabled`/`disabled` explicitly.
- The resolved value is frozen at startup, so any change requires a cluster Agent restart.
- Lowering changes only how the sidecar is realized, not whether it runs. Ordinary containers have no init ordering guarantee, so a workload that starts before the network sidecar finishes initializing may observe a brief period without cross-domain connectivity. Upgrade the data plane to v1.29 or later to keep the native sidecar semantics.

For how the resolved capability is applied while a Task is lowered into Kubernetes objects, see the [Kubernetes Task Runtime documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes/README.md).

### Legacy PVC Upgrade Note

The Agent does not provision, adopt, validate, inventory, or delete PVCs from Ray Task declarations. Existing claims created by an older Agent are left untouched during upgrade. Inventory them before removing legacy metadata or deleting claims:

```bash
# Legacy compatibility PVCs carrying the old Task label:
kubectl get pvc -n rlark-system -l rlark.io/task
kubectl get pvc -n rlark-system -l rlark.io/task=<task-name> \
  -o custom-columns=NAME:.metadata.name,TASK:.metadata.labels.rlark\.io/task,OWNER:.metadata.annotations.rlark\.io/pvc-owner-task,STATUS:.status.phase,CAPACITY:.status.capacity.storage

# Include legacy annotation-only PVCs in a manual inventory:
kubectl get pvc -n rlark-system \
  -o custom-columns=NAME:.metadata.name,TASK_LABEL:.metadata.labels.rlark\.io/task,OWNER_ANNOTATION:.metadata.annotations.rlark\.io/pvc-owner-task,STATUS:.status.phase,CAPACITY:.status.capacity.storage
```

The label-selecting commands do not find legacy PVCs that carry only `rlark.io/pvc-owner-task`; use the namespace inventory for those claims. New `persistentVolumeClaim.claimName` volumes are reference-only and require an existing claim in the workload namespace. RLark does not infer ownership from the old labels or annotations. Delete a legacy or externally managed PVC only after checking all workload references and the bound PV's reclaim policy. Pod-scoped PVCs created from `ephemeral.volumeClaimTemplate` remain Kubernetes-owned and are deleted with their Pods.

Shared Ray bootstrap ConfigMaps also survive Task cleanup. Their fixed names are reserved for RLark. The Agent preserves unrelated metadata but repairs `data`, `binaryData`, and the Ray-script identity annotation when they differ from the built-in scripts. Do not edit those script fields or let another controller manage them. Conflicting Ray-role ownership metadata remains a conflict and requires operator investigation.
