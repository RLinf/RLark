# Node and Resource Management

## Metadata and cleanup boundaries

Description precedence, empty/delete semantics and placement behavior are defined
in the [API reference](../api/reference.md#effective-descriptions-and-placement).
The labels and annotations relays are one-shot native API edits, not Spec editors.

Agent registration reconciles read-only Cluster discovery RBAC for scope checks.
Existing credentials need that RBAC reconciliation before the Agent can publish
Nodes or execute native metadata changes; a permission failure blocks work for retry,
not fallback to unverified namespace/name assumptions.

If manage/unmanage reports an ownership or instance conflict, investigate the
record rather than deleting it through an editor. Requirements are in the
[API reference](../api/reference.md); recovery steps are below. After an uncertain
response, inspect current management and native state before retrying.

`hack/cleanup-orphan-nodes.sh` defaults to dry run. Apply mode refreshes Cluster,
backend and Task evidence for each deletion and sends management UID/resourceVersion
preconditions. Empty reachable clusters can be checked; ambiguous scope, foreign
tenant/runtime/owner, missing native UID, backend list failures, same-name replacement
and Task observations block deletion. This script does not release private backend
ownership records or delete native Nodes. A conflict requires a fresh run. Cross-API
changes after the final check remain possible; stop concurrent enrollment/workload
changes when doing operator cleanup.

## Managing Node Scheduling

The workload lifecycle procedures below apply to Kubernetes Nodes. Docker/Raw
development-stage service nodes expose scheduling intent only, not execution or
drain/recover/unmanage; follow [node service access](node-service-access.md).

Administrators can control whether a node accepts new workload by toggling its scheduling status.

### Pause Scheduling (Stop Scheduling)

- PATCH the Node resource: set `spec.unschedulable: true`
- Existing running Workers on the node are NOT affected and are not automatically marked failed
- New jobs will not be scheduled to this node
- Pause Scheduling is scoped to RLark. The Agent only sets the `rlark.io/unschedulable=true` label on the local Kubernetes Node, and every RLark workload template excludes that label with a required node affinity. RLark never writes the Kubernetes Node's `spec.unschedulable`, so Pods from workloads it does not manage keep being scheduled to the node
- This does not change `AgentConnected` or `Ready`: a Node with scheduling paused can remain connected and ready
- The Node list reports the Node as **Unavailable** with a **Cordoned** scheduling reason while the lifecycle phase remains `Cordoned`, because a node with scheduling paused cannot accept new work; existing workloads keep running
- Use this before maintenance, upgrades, or when the node is misbehaving
- A node cordoned outside RLark is reported as `KubernetesCordoned=True` in the Node's status and flagged in the node list. RLark does not manage that field, but a cordoned node cannot accept any Pod, so the Node Controller reports `Schedulable=False` with reason `KubernetesCordoned` and the Job scheduler stops placing new Tasks there
- A native Kubernetes Node with `spec.unschedulable=true`, including a legacy RLark-written value, remains natively cordoned. RLark does not manage that field. Release it explicitly with `kubectl uncordon <node>` once you confirm the node is healthy

## Draining a Node

Drain is a one-shot node maintenance operation. Use it when a node needs hardware repair, a reboot, an upgrade, or decommissioning and Tasks are still running on it, so those Tasks stop in an orderly way. Drain also blocks new placement. If you only need to block new placement while existing workloads keep running, use **Pause Scheduling** in the previous section.

### When to use it

- The node needs hardware repair, an OS upgrade, a reboot, or removal, and continuing to run workloads is unacceptable
- You need to stop RLark workloads on the node before maintenance instead of deleting the node or stopping Tasks one by one
- Do not use Drain for temporary scheduling control: use Pause Scheduling when you only need to block new placement, because Drain also stops existing Tasks on the node

### Difference from Pause Scheduling

| Operation | Blocks new placement | Stops existing Tasks on the node | Desired state written | Recovery |
|-----------|----------------------|----------------------------------|-----------------------|----------|
| Pause Scheduling | Yes | No | `spec.unschedulable=true` | Resume Scheduling |
| Drain | Yes | Yes | `spec.unschedulable=true`, plus a Drain operation; the Node Agent then writes `spec.drainRequests` on Tasks | undrain to end the drain, then Resume Scheduling or recover to restore node scheduling; Tasks stopped by the drain resume only when their Job is started explicitly |

Drain does not call the Kubernetes eviction API to delete Pods directly. The Node Agent identifies Tasks whose Pods are actually scheduled to the node and whose ownership can be proven, writes a one-shot `spec.drainRequests` entry on each, and the Task Agent stops that Task's root workload and reports the observation.

### Requesting a drain

- REST endpoint: `POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/drain?namespace=<ns>` (admin-only)
- Requests a `Drain` operation and sets `spec.unschedulable = true`. If an unfinished Drain already exists, the endpoint reuses its operation ID and returns it as `operationId` without appending another operation, so UI retries and concurrent duplicate requests converge on the same action. A new operation is created only when every existing Drain is complete
- The Gateway bounds `spec.operations` to 32 entries. At that limit, a request that would create another operation fails with `409 Conflict`; an idempotent retry that reuses an unfinished Drain still succeeds. Use **undrain** or **recover** to remove completed operations before requesting a new Drain
- Every entry in `spec.operations` must carry a non-empty `id` and a `type` of either `Drain` or `EnterMaintenance`. The API server rejects anything else, so a malformed operation never reaches the controllers to be silently ignored
- For every Task with a Pod on the Node, the Agent records a `spec.drainRequests` entry. The Task Agent stops that Task's root workload and reports `WaitingForReschedule`. The Agent writes at most 32 DrainRequest entries per Task; recording an already-present request remains a successful no-op at the limit
- `spec.drainRequests` is a projection of the Node's current Drain operations, not a permanent user intent. When a Drain operation leaves `spec.operations` through **undrain** or **recover**, the Agent removes the corresponding request, but a Task stopped by the drain does not resume on its own: the stop markers written by the Node Controller keep it suspended until an operator starts its Job explicitly (or unsuspends that Task). Deleting the Node releases the requests and clears the stop markers together, so an offline Agent or a deleted Node cannot leave Tasks permanently stopped
- Deleting the Node (`DELETE /api/v1/rlinf.io/v1alpha1/nodes/{name}`) also releases its `spec.drainRequests` from affected Tasks before deleting the object, so deleting a Node while its Agent is offline cannot leave Tasks permanently stopped
- `spec.drainRequests` is owned exclusively by the Node Agent. Entries present in a Job or Workflow Task template are ignored when the Job controller materializes Tasks, so cloning or restoring a Job never carries a stale Drain request into new Tasks
- The Node Controller retires a completed Drain from `spec.operations` after durably suspending affected Tasks and recording their drain stop markers. The Node remains cordoned and those Tasks stay stopped until their Job is started explicitly (or the Task is unsuspended). Retirement does not restart the drain or the workload

### Observing drain progress

The Node Controller publishes bounded progress for each Drain operation in `status.drainOperations`:

| Field | Meaning |
|-------|---------|
| `operationID` | ID of the Drain operation, matching `spec.operations[].id` |
| `waiting` | Number of Tasks that reported `WaitingForReschedule` for the current generation |
| `blocked` | Number of Tasks with no current-generation observation, or with state `Blocked` |
| `completed` | Whether the operation can be considered complete |

- When at least one Task has received a DrainRequest for the operation, `completed` becomes true only when `blocked=0`; `waiting` does not block completion because the corresponding root workload has already stopped
- When no Task has received a DrainRequest yet, the Node Controller consults the Agent-reported `status.activeWorkloads`: the operation is not complete while the Agent has not reported a workload snapshot; `RLarkManaged=0` means the node genuinely has no RLark workloads; `RLarkManaged>0` means the Agent has not dispatched requests yet
- The `Draining` condition reason summarizes the overall state: `DrainRequested` (True, waiting for Task observations), `DrainBlocked` (True, Tasks are still blocked), `DrainComplete` (False, all complete), and `NoDrainRequest` (False, no Drain operation)
- `status.phase` is `Draining` while an incomplete Drain operation exists; after completion it falls back to `Cordoned` because Drain also sets `spec.unschedulable=true`
- On the Task side, `spec.drainRequests` is the one-shot request written by the Node Agent (with `operationID`, `nodeUID`, and `nodeName`), and `status.drainRequests` is the Task Host's observation. `WaitingForReschedule` means the root workload has stopped and is waiting to be placed again; it does not mean the Task has moved to another node

```bash
# Drain progress on the Node
kubectl -n <agent-namespace> get nodes.rlinf.io <name> \
  -o jsonpath='{.status.drainOperations}'

# Draining condition
kubectl -n <agent-namespace> get nodes.rlinf.io <name> \
  -o jsonpath='{.status.conditions[?(@.type=="Draining")]}'

# Drain requests and observations on the Task
kubectl -n <agent-namespace> get tasks.rlinf.io <task> \
  -o jsonpath='{.spec.drainRequests}{"\n"}{.status.drainRequests}'
```

### Ending a drain (undrain)

- REST endpoint: `POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/undrain?namespace=<ns>` (admin-only)
- Removes all Drain operations from `spec.operations` while preserving `EnterMaintenance`; it does not set `spec.unschedulable` to false
- Idempotent: when the Node has no Drain operation, it returns the current object without mutating it
- Actual effect: undrain only removes the management-plane Drain desired state and releases `spec.drainRequests`. It does not resume drained Tasks and does not trigger automatic rescheduling. The `NodeDrainStoppedAnnotation` / `NodeDrainSuspendedAnnotation` markers written by the Node Controller stay in place, so the Tasks remain suspended until an operator starts their Job explicitly (or unsuspends that Task)
- After the requests are released, the node still has `spec.unschedulable=true`. To bring Tasks back to that node, follow with **uncordon** or use **recover** directly, then start the corresponding Job; to move Tasks to other nodes, first confirm cluster capacity, node selectors, and taints, then start the Job

### Restoring the node after a drain

#### Resume Scheduling

- REST endpoint: `POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/uncordon?namespace=<ns>` (admin-only)
- A direct Spec patch with `unschedulable=false` changes scheduling intent only;
  it is not equivalent to this endpoint's cancellation of Drain operations.
- Sets `spec.unschedulable = false` so new workloads can be placed again
- Removes all Drain operations from `spec.operations` (preserving `EnterMaintenance`) and releases the corresponding `spec.drainRequests`, but Tasks stopped by the drain do not resume automatically: their `NodeDrainStoppedAnnotation` / `NodeDrainSuspendedAnnotation` markers stay in place until the Job is started explicitly
- Use **Recover** below to clear the cordon flag and maintenance operations together
- Verify the node is healthy before resuming scheduling

#### Fault Recovery after Pause Scheduling or Drain

- REST endpoint: `POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/recover?namespace=<ns>` (admin-only)
- One-shot recovery: removes all `Drain` and `EnterMaintenance` operations from `spec.operations` and sets `spec.unschedulable = false`
- Tasks stopped by a drain do not resume automatically: their stop markers stay in place until their Job is started explicitly
- Idempotent: a node that is already schedulable with no drain operations returns successfully without mutating the resource
- Typical workflow: pause scheduling → drain → repair hardware/software → **recover**

## Unmanaging a Node

Unmanaging (取消纳管) is rejected with `409 Conflict` while any Task's `status.observedNodes` still contains the node, regardless of which entry point is used:

- `DELETE /api/v1/rlinf.io/v1alpha1/nodes/{name}?namespace=<ns>` (admin-only) — deletes the management-plane Node CR
- `POST /api/v1/data-plane-nodes/{agent_id}/nodes/{node_name}/unmanage` (admin-only) — removes the `rlark.io/enabled` label from the data-plane Kubernetes Node so the Agent stops reporting it

Drain the node first and wait until all tasks are rescheduled or stopped (the `Draining` condition reaches reason `DrainComplete`). The rejection response lists offending Task names. Cordon the management Node (`spec.unschedulable=true`) before unmanage, including disconnected Nodes. Scope and instance requirements are defined in the [API reference](../api/reference.md).

In **Cluster list**, open a cluster and select **Nodes**. The unmanaged node
panel distinguishes an empty Kubernetes cluster from a cluster whose nodes
are all managed. If the inventory is unavailable, check the cluster Agent
connection and permissions to list, get and patch Nodes. Refresh the inventory
before retrying a label change whose outcome is unclear.

Choose **Pause Schedule** even for a disconnected node. The console enables
**Unmanage** when scheduling is paused and `status.activeWorkloads.rlarkManaged`
is zero. This hint excludes system Pods. The API checks Task observations
independently and can still reject the request with `409 Conflict`.

The delete entry point releases every `spec.drainRequests` entry that targets the node from affected Tasks before deleting the CR, so those Tasks resume even when the Node Agent is offline and can no longer reconcile the node. As a last-resort fallback, the control plane adds the `rlark.io/node-drain-request-cleanup` finalizer to every Node: if the object is deleted through another path, such as `kubectl delete`, the finalizer performs the same release before deletion completes. This fallback does not depend on the Gateway or the Node Agent being online.

When the label-removal entry point is used, the Agent stops reporting the node and deletes the management-plane Node CR after one confirmation sweep (about 30–36 seconds; the sweep interval is jittered by up to 20% so Agents restarted together do not list management Nodes in lockstep). If the local Kubernetes Node disappears entirely, the Agent waits about two minutes before deleting the CR so that a Node re-created with the same name is not treated as removed. Only CRs the Agent has reported at least once are eligible, and the Agent never clears finalizers owned by other controllers. If such a controller is not running, the CR remains in `Terminating` until that controller completes its cleanup.

## Node Labels and Managed Metadata

Choose Management properties for administrator descriptions, or Data-plane metadata
for continuous backend maintenance and supported one-shot native edits. Direct API
clients use the corresponding Spec or relay routes.
The metadata table provides search, label/annotation switching and shared pagination
with page-size selection. Unsupported one-shot editing/deletion on Docker/Raw and
one-shot operations on maintained keys remain visible but disabled with reasons.
Maintained keys use intent editing or release instead; reserved system keys remain
read-only. Node-list actions and their pending indicators distinguish namespace/name,
and local updates do not apply a response to a replacement UID. A drain response
without an updated object triggers a fresh read rather than a fabricated operation.
Maintenance feedback localizes known states while retaining the machine value on
hover and unknown states verbatim. Missing feedback is explicitly unreported, not
success. The console shows label and annotation feedback summaries at the same time
with `observedAt`; current status requires matching `observedGeneration`,
`desiredRevision`, and, for `Applied`, `appliedRevision` and a valid observation
time. Older-generation or wrong-revision feedback is marked stale rather than
current success. A one-shot, delete or maintained write with an unconfirmed result
is not retried automatically: the editor keeps the draft and error context, requires
re-reading and verifying the Node before an explicit submission, and prompts before
discarding an unconfirmed warning. Re-reading uses the fresh Node as the next
compare baseline. If it confirms that a maintained or release intent is already
present, the editor closes and refreshes instead of offering a duplicate submission;
otherwise the operator may explicitly submit again. Local validation or preflight
failures never claim that a write result is unconfirmed. Dialog action bars remain
outside the scrollable form/preview region.
The maps and their separate [write boundaries](../api/reference.md#node-metadata-write-boundaries)
are defined in the API reference. Do not assume an observed backend value is
administrator configuration. Inspect ambiguous legacy management metadata before
manual cleanup; discovery does not automatically normalize it.
Do not remove a native ownership record to bypass an HTTP 409. Release desired
keys in Spec and wait for reconciliation, or investigate an instance conflict.

When discovery or cleanup reports an instance conflict, wait for a fresh
observation and investigate same-name replacement; do not force deletion using
stale evidence. Cleanup mechanisms and retry boundaries are in the
[Node package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/node/README.md).
Docker/Raw observations describe private Agent state, not Docker/container metadata
or container/process labels; the console labels this source in the metadata editor.
Do not store credentials, private keys or other secrets in management properties or
Node annotations: annotations are not protected as Secrets, and backend observations
are visible to authorized readers of the management Node.

### Continuously maintained backend annotations

Use the management API to set `spec.nodeAnnotations`, then inspect
`status.nodeAnnotationsStatus` and `status.observedNodeAnnotations`. An `Applied`
result must match the current generation and desired revision. Field validation
and reserved domains are defined in the [API reference](../api/reference.md).
The administrator metadata editor does not set this field; categories, city and
hardware models stay in `metadata.annotations` and are not automatically applied
to the backend. Backend annotations are not Kubernetes scheduling labels.

If feedback identifies invalid desired annotations, correct the keys or reduce
the desired payload in Spec; do not remove ownership records to bypass validation.
Ownership conflicts require investigating backend ownership instead. Backend
write failures, including native total-annotation capacity limits, remain retryable
and do not justify pruning foreign annotations. Reason classifications are defined
in the [API reference](../api/reference.md#node-annotations).

For example, with a management kubeconfig and an existing Node:

```bash
kubectl patch nodes.rlinf.io node-a -n rlark-cluster-a --type=merge \
  -p '{"spec":{"nodeAnnotations":{"example.com/note":"maintenance window"}}}'
kubectl get nodes.rlinf.io node-a -n rlark-cluster-a -o json \
  | jq '{desired: .spec.nodeAnnotations, observed: .status.observedNodeAnnotations, application: .status.nodeAnnotationsStatus}'
# Release one owned key; do not delete another writer's native annotations.
kubectl patch nodes.rlinf.io node-a -n rlark-cluster-a --type=merge \
  -p '{"spec":{"nodeAnnotations":{"example.com/note":null}}}'
```

Kubernetes preserves foreign annotations and refuses even same-value adoption.
External changes to an owned value block application and removal; investigate
ownership and explicitly repair the last owned value before retrying. Backend or
publication failures retry from current state after restart. Deleting the
management Node does not clean annotations on the native Node; recreation with a
different UID does not inherit ownership. See the
[Node reconciler](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/node/README.md)
and [Docker/Raw recovery](node-service-access.md). Neither path enables execution.

On Kubernetes, label/annotation application or feedback failures do not skip
Task drain/release or pause/resume scheduling-label synchronization. Each step
uses current Node state and failures are retried; successful effects are not
rolled back. Shared API unavailability, Node disappearance/replacement or Agent
shutdown can still prevent progress. See the Node reconciler linked above for
the failure-isolation mechanism.

### Residual backend metadata after deletion (Kubernetes)

The management Node is RLark's record of the node; the native Kubernetes Node is
a separate object. Deleting the former does not erase the latter's metadata.
Ownership records are receipts for keys RLark wrote, not permission for a new
management Node to take them over. Keep an old receipt until its identity and
listed values have been checked. There is no automatic orphan-owner cleanup or
Gateway recovery endpoint; the procedure below requires operator access to the
data-plane API. If the backend is offline, defer cleanup rather than treating a
management deletion as proof that cleanup succeeded.

Deleting a management Node, including deletion caused by Cluster removal, does
not remove its backend labels, annotations or ownership records. A recreated
management Node has a new UID and does not inherit these records. Its application
feedback reports `Conflict / LabelOwnershipConflict` or
`Conflict / AnnotationOwnershipConflict`; retries alone cannot release old ownership.
The records are native Node annotations `rlark.io/node-labels-owner` and
`rlark.io/node-annotations-owner`. Their `labels` and `annotations` maps enumerate
the owned keys and last written values. Do not delete by prefix or remove only
the record while leaving keys that the new intent needs to own.

Before planned deletion, clear both desired maps and wait for application feedback
matching the current generation and desired revision. Confirm on the native Node
that the owned keys and both records have been released, then delete the management
Node. Do not assume a successful Spec patch means backend cleanup completed.

For an already deleted/recreated management Node:

1. Pause the relevant Agent and other metadata writers. Preserve the old management
   UID and verify the namespace and native UID against the ownership record. If the
   record is malformed, ownership is ambiguous, or a value has changed, stop and
   investigate; do not force cleanup.
2. Use a data-plane kubeconfig to capture the native Node and build a conditional
   patch for **one** ownership record at a time. Supply the verified old namespace
   and management UID, not the replacement object's UID:

```bash
umask 077
kubectl --context <data-plane-context> get node <native-node-name> -o json > node-before.json
python3 - node-before.json rlark.io/node-labels-owner <old-agent-namespace> <old-management-uid> > cleanup.json <<'PY'
import json, sys
node = json.load(open(sys.argv[1]))
key, namespace, uid = sys.argv[2:]
field = {"rlark.io/node-labels-owner": "labels",
         "rlark.io/node-annotations-owner": "annotations"}[key]
raw = node["metadata"]["annotations"][key]
record = json.loads(raw)
if not (record["version"] == 1 and record["namespace"] == namespace
        and record["nodeUID"] == uid and record["backendUID"] == node["metadata"]["uid"]):
    raise ValueError("ownership identity mismatch")
owned = record[field]
if not isinstance(owned, dict):
    raise ValueError("invalid ownership map")
def escape(value):
    return value.replace("~", "~0").replace("/", "~1")
patch = [{"op": "test", "path": "/metadata/uid", "value": node["metadata"]["uid"]},
         {"op": "test", "path": "/metadata/resourceVersion", "value": node["metadata"]["resourceVersion"]},
         {"op": "test", "path": "/metadata/annotations/" + escape(key), "value": raw}]
current = node["metadata"].get(field, {})
for name, value in owned.items():
    if not isinstance(name, str) or not isinstance(value, str) or not name:
        raise ValueError("invalid owned key or value")
    domain = name.split("/", 1)[0] if "/" in name else ""
    if name == "skip-sync" or any(domain == reserved or domain.endswith("." + reserved)
                                  for reserved in ("rlark.io", "kubernetes.io", "k8s.io")):
        raise ValueError("reserved owned key: " + name)
    if name in current:
        if current[name] != value:
            raise ValueError("externally changed key: " + name)
        path = "/metadata/" + field + "/" + escape(name)
        patch.extend([{"op": "test", "path": path, "value": value},
                      {"op": "remove", "path": path}])
patch.append({"op": "remove", "path": "/metadata/annotations/" + escape(key)})
print(json.dumps(patch))
PY
cat cleanup.json
kubectl --context <data-plane-context> patch node <native-node-name> --type=json --patch-file cleanup.json
```

3. Inspect the proposed patch before applying. It removes only confirmed owned
   keys whose values still match, plus that ownership record. Failed UID, version
   or value tests require a fresh read and investigation, not dropping tests.
4. Repeat with `rlark.io/node-annotations-owner` using a fresh snapshot if needed.
   Restart the Agent and inspect current-generation application feedback. Preserve
   unrelated metadata. Backend write permission is required; this is not a Gateway
   relay operation or automatic adoption.

Docker/Raw uses private files rather than native Node metadata; see
[node service access](node-service-access.md) for its recovery boundary.

### Continuously maintained backend labels

- Custom backend labels can be used for native node selectors; description keys
  have the separate matching rules defined in the API reference.
- For continuous custom labels, write `spec.nodeLabels` through the management API
  and inspect `status.nodeLabelsStatus` and actual observed labels before treating
  the update as applied. Field semantics are in the [CRD reference](../reference/crd.md).
  Invalid intent leaves prior labels unchanged; ownership conflicts require
  operator investigation rather than overwriting foreign keys.
- Kubernetes label ownership and retry mechanisms are documented in the
  [Node reconciler](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/node/README.md).
  Docker/Raw private persistence and recovery are in
  [node service access](node-service-access.md). Neither path grants execution.
- Administrator node details use **Overview / Management properties / Data-plane metadata**.
  Management properties are edited in a floating dialog and write only explicitly
  changed management annotations. Clearing saves an empty string; category selection
  writes canonical booleans, including false values, without deleting legacy metadata.
  Data-plane metadata separates desired `spec.nodeLabels` / `spec.nodeAnnotations`
  from actual observations and application feedback. Reserved keys are read-only.
  **Maintain** writes durable intent; **Release** removes that intent and requests
  ownership-checked cleanup, not preservation of the current backend value.
  For unmanaged keys on Kubernetes, **One-shot edit** and **Delete** use the respective
  `patch-labels` / `patch-annotations` relay without modifying Spec. Docker/Raw offers
  continuous maintenance only. Current-generation feedback and observed state must be
  checked after submission. The console re-reads instance identity and detects changes
  before Spec writes; it does not adopt ownership conflicts or provide recovery APIs.
  For limits and ownership restrictions, see the [API reference](../api/reference.md#node-metadata-write-boundaries).

List multi-selection reveals **Batch edit** and opens a floating panel. Only enabled
management properties change; clearing stores explicit empty values. **Preview changes**
shows the target nodes and before/after values before **Confirm apply**. Each target is
re-read and checked by UID before saving. Results are per node, not transactional;
the retry action targets failed nodes only and never repeats successful writes.
If a failed response follows a completed write, retry re-reads the target and
recognizes the already-matching values instead of issuing the same patch again.
Concurrent changes require closing and reopening against refreshed state. Pending
requests disable dismissal. Unsubmitted edits prevent in-app navigation until the
editor is closed or canceled; cancellation prompts before discarding changes.
Browser back/forward navigation follows the same guard. A failed periodic refresh
retains the last loaded Nodes and editor drafts while displaying the error.
Administrator Node links carry namespace and name; legacy name-only links resolve
only when exactly one visible Node matches, otherwise select it from the list.

### One-shot native metadata edits

For a one-shot annotation edit, use an administrator token and the management Node
namespace (replace all example values):

```bash
curl --fail-with-body -X PATCH \
  "$GATEWAY/api/v1/rlinf.io/v1alpha1/nodes/$NODE/patch-annotations?namespace=$NAMESPACE" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"annotations":{"example.com/note":"Maintenance window","example.com/empty":"","example.com/obsolete":null}}'
```

An empty string retains the key; `null` removes it. Success confirms the native
patch, while `status.observedNodeAnnotations` may lag. Reread after conflicts and
inspect native state after an uncertain relay result before retrying. Install
matching Gateway and Agent versions; an Agent without annotation relay support
rejects the patch. Docker, Raw and NodeOnly do not support this relay.

The data-plane metadata editor keeps reserved observed keys read-only and sends
only the selected custom key. Do not delete system keys or ownership records to
make a conflicting edit succeed. Request restrictions are in the
[API reference](../api/reference.md#node-metadata-write-boundaries).

### Editing administrator metadata

Administrators edit this metadata from the Node's Management properties tab in the administrator console. A batch editor is also available: select Nodes in the list, enable only the fields to change, and apply. Disabled fields keep their current values, and clearing an enabled field stores an explicit empty string. Management properties include location, region (`rlark.io/region`), GPU model, device model, and categories; a Node may belong to multiple categories and carry both a GPU model and an embodied-device model. These annotations are preserved when the Agent refreshes Kubernetes-discovered state.

For a field with an existing management annotation, **Remove override** deletes that
annotation through the Node merge patch (`metadata.annotations[key] = null`) after
confirmation, restoring legacy/observed compatibility reads; it is distinct from
clearing the value to `""`, which retains the key and stops fallback. Removal keeps
other fields and sends UID/resource-version preconditions. Text clearing stores `""`;
category edits write all three canonical booleans and use `"false"` for deselected
categories. Legacy values are not deleted. API clients use the same
[description contract](../api/reference.md#effective-descriptions-and-placement).
Console description display and grouping semantics are described in
[Clusters and Nodes](../user-guide/clusters-nodes.md#node-categories-and-visibility).

### Node visibility in the business workspace

See [Workers and visibility](../user-guide/clusters-nodes.md) for console
visibility. Classification and console visibility do not grant workload support
or bypass backend placement checks.

## Inspecting Node Resources

In **Cluster List → Cluster Details → Node Resources**, **Task Count** shows the distinct Jobs with active Workers on each node. Hover over a count to see the Job names. Stop or move active workloads before reclaiming a node. A blank count does not guarantee that reclaim is available. The server checks current usage.

Open the administrator console → Nodes to view and manage nodes:

> **Screenshot note:** Screenshots are from an example environment. Resource names and data are illustrative; your environment will differ.

![Node detail](../images/ui/first-login-node-detail.png)

Node details include:
- Scheduling status (schedulable / scheduling paused), independent from connection and readiness
- Connection and readiness conditions, plus the Agent-reported active-workload summary
- Pause Scheduling operation time and operator when the management API/audit integration records them
- Node type, access mode, OS, architecture
- Agent version
- Resource usage: CPU, memory, disk, GPU, and embodied-device resources
- A disk reminder when the controller-written `ResourcePressure` condition is `True`, when the Agent reports `status.diskPressure=true`, or when monitored filesystem usage reaches 90%. The node column of a Job's Worker list uses the same rule, so both pages agree on a node. The reminder is display-only; a reminder raised by the 90% sample alone does not change the Node's `Schedulable` decision.
- Associated jobs running on the node

How the reported figures are derived:

- CPU, memory, and GPU usage is aggregated from the Kubernetes `resources.requests` of non-terminal Pods bound to the Node. It represents scheduler-reserved resources, not real-time hardware utilization from metrics-server.
- The Node capability snapshot contains only Node-local observations: the selected runtime and version, native `hostNetwork` support, and Kubernetes extended resources. For each extended resource, `count` comes from Node capacity and `available` is allocatable capacity minus the requests reserved by non-terminal Pods; it is not a physical-device health signal. Cluster-level storage classes, cross-cluster routing, service exposure, and remote operation paths are not declared by a Node snapshot.
- Disk is reported separately from the kubelet Stats Summary: the Agent combines nodefs with a dedicated imagefs while avoiding double-counting when both refer to the same filesystem. The console shows real used, total, and available storage.
- The detail page lists every Worker on the Node with its Job, role, IP, resource requests, and runtime phase.

## Using the UI

Administrator Console → Nodes → Select a node → Toggle scheduling or edit labels.

## Using the API

```bash
# Pause Scheduling on an RLark Node CR. Namespace placement is explicit; do not patch the
# Kubernetes built-in Node resource by accident.
kubectl -n <agent-namespace> patch nodes.rlinf.io <name> --type merge \
  -p '{"spec":{"unschedulable":true}}'

# Resume Scheduling
kubectl -n <agent-namespace> patch nodes.rlinf.io <name> --type merge \
  -p '{"spec":{"unschedulable":false}}'

# Set node categories (annotations on the RLark Node CR)
kubectl -n <agent-namespace> annotate nodes.rlinf.io <name> \
  rlark.io/node-category-cloud=true

# List RLark Node CRs by category (annotations cannot be used as a label selector)
kubectl -n <agent-namespace> get nodes.rlinf.io -o json \
  | jq -r '.items[] | select(.metadata.annotations["rlark.io/node-category-cloud"]=="true") | .metadata.name'
```

`status.phase` is an operational overview only. Before placing work, require the controller-written `Schedulable=True` condition and compatible `status.capabilities`; the Node Controller derives `Schedulable` from `spec.unschedulable`, `AgentConnected`, `Ready`, and `ResourcePressure`, and the Job scheduler and console consume that condition. Do not schedule from Phase or from individual conditions alone. A Node with scheduling paused can remain connected and ready. `Degraded=True` identifies resource pressure or a failed capability for operator review; resource pressure keeps the Node `Ready`, but `ResourcePressure=True` makes `Schedulable=False`, so the Node receives no new placement while existing workloads keep running. `KubernetesCordoned` is an observation rather than a decision: it reports the Agent-observed `spec.unschedulable` of the local Kubernetes Node, a field RLark never writes. `KubernetesCordoned=True` means the node was cordoned outside RLark, so the Kubernetes scheduler already excludes every Pod on it while `Schedulable` stays `True` because RLark's own placement intent is unchanged.
