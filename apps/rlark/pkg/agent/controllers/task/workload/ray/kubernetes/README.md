# Ray-on-Kubernetes Workload Adapter

This package is the single built-in Workload Adapter. It owns rendering, desired-object lifecycle declarations, update compatibility, and semantic observation for Ray workloads on Kubernetes. The design contract it serves is documented in [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../../../docs/developer-guide/runtime-provider.md).

## Scope

The Adapter returns declarations only. It never performs Runtime CRUD, writes Task Status, or accesses a Runtime Provider.

Deployment and StatefulSet are carrier choices inside this one registration; the Adapter does not register DaemonSet. The carrier-selection boundary and its relation to a future general Kubernetes Workload API are owned by [the task assembly package](../../../README.md).

Job restart is outside the Agent lifecycle: the Job controller replaces Task objects and the Agent only observes their normal deletion.

The Agent selects local pull credentials by the trusted Task tenant and matching registry address. Unlabelled legacy credentials belong to `default`. Management-plane Replication selects per-cluster Delivery namespaces. The selected data planes receive each pull credential in the owning tenant’s workload namespace, where kubelet resolves the Pod’s references.

## Package map

Responsibilities currently implemented here:

- deciding whether the current Kubernetes Task shape can be realized;
- inventory-declared Kubernetes cleanup lifecycle and ordering;
- Workload-owned template mutations and workload identity, applied once during Workload compilation before rendering the desired Kubernetes objects;
- image pull secrets, PVC references, and Ray resources;
- declarative workload SSH requirements, where the Environment layer owns Secret delivery and Pod-template mounting;
- one required primary `ProcessDeclaration` for recognized head and worker roles;
- rendering the selected Deployment or StatefulSet carrier for the Coordinator and Runtime Provider to apply;
- semantic observation and Task phase projection.

Cross-domain network injection is performed by [Environment binding](../../../environment/kubernetes/README.md), not by this Adapter. RLark tools installation and process supervision are mandatory Runtime workload-assembly facilities owned by [`runtime/kubernetes/supervision`](../../../runtime/kubernetes/supervision/README.md); the Adapter does not request them.

## Interactions and contracts

### Task configuration envelope

Workload semantics are selected by `spec.workload.kind` and `spec.workload.version`; arbitrary JSON `spec.workload.parameters` is strictly decoded by the selected Adapter. `spec.workload.carrier` independently carries the Runtime-specific carrier `type`, `version`, and arbitrary JSON `parameters`. Deployment and StatefulSet carriers accept only `{replicas}`.

### Observation contracts

`Info().Observations` advertises the ReplicaSet owner-chain profile for Deployment and the direct profile for StatefulSet. See [`observation/README.md`](../../../observation/README.md) for the profile registry and verification rules.

### Reconcile profile selection

Each desired object selects a typed reconcile profile instead of asking the Provider to infer update policy from its manifest kind. The Adapter selects workload projection for Deployment and StatefulSet carriers, Service projection for the head Service, and shared-field projection for bootstrap ConfigMaps.

### Inventory and cleanup order

The Adapter derives a bounded inventory from the frozen Task and implementation identity, declaring candidates in creation order. It declares the SSH Secret before its workload consumers so workload objects disappear before the Secret. It declares no PVC candidates: referenced external PVCs are outside RLark ownership, and generic ephemeral PVCs follow their Pod lifecycle.

## Key mechanisms

### Node placement normalization

Workload-owned template mutation normalizes node placement before rendering. `spec.placement.nodeSelector` is a Kubernetes label selector, so a single value stays in the Pod template's `spec.nodeSelector`.

A comma-separated value expresses a candidate-node list, which is not a valid Kubernetes label value. The mutation removes every comma-separated key currently on the template — including values merged from the Task placement by the compatibility decode — and appends one required `nodeAffinity` term whose `matchExpressions` contain one `In` requirement per key, with values trimmed of surrounding whitespace. Keys are sorted so the desired object stays idempotent, and the single shared term preserves the `AND` semantics of `nodeSelector` across keys. `rlark.io/enabled=true` always remains in `spec.nodeSelector`.

### Semantic observation

Semantic observation reports carrier-level failures that the carrier's own status does not express. A Deployment publishes `ReplicaFailure` in `status.conditions`; the StatefulSet controller publishes no equivalent condition, and `FailedCreate`, `FailedUpdate`, and `FailedDelete` exist only as Warning Events on the workload root.

The Kubernetes Runtime Provider therefore collects Warning Events addressed to the observed object UID and reports them as typed `ObjectCondition` entries on the observed Runtime object. Event collection is part of the observation snapshot revision, so a new failure Event triggers a status report.

The Adapter projects only those known abnormal reasons, and only while its own carrier observation is still Pending, into a `Failed` Task phase with the message `workload <name>: <detail>`. Carriers that already express a failure through their own status keep that observation, and a recovered workload leaves Pending through its normal observed state rather than latching on a stale Event.

### Process declarations

For recognized Ray head and worker Tasks, the Adapter declares exactly one required primary `ProcessDeclaration` for `rlark-tools ray-launcher`, with the typed SSH port selected per role (22 for head, 2222 for worker) made available to the SSH Handler. It does not declare tools or supervisor requirements, and it does not own network configuration.

When the Adapter observes a canonical Network Environment, `ray-launcher` enables a built-in, context-aware DNS readiness barrier before the user prepare script. External `WAIT_NETWORK_SCRIPT` hooks are not used.

### Ray bootstrap ConfigMaps

Ray bootstrap ConfigMaps use RLark-reserved fixed names and are retained across Task cleanup with `Retain` lifecycle. See [`runtime/kubernetes/README.md`](../../../runtime/kubernetes/README.md) for the shared-field projection semantics that govern their updates.

## Design choices

`ray-launcher` is implemented in Go. The prepare-state trampoline and Ray SDK cluster check are embedded in the binary from package files and are not delivered as ConfigMaps or mounted scripts. User prepare and run scripts remain explicit shell compatibility boundaries.

## Failure and recovery

Unknown types, versions, malformed parameters, and unsupported Runtime capabilities in the Task configuration envelope fail before Provider effects.

After the optional user prepare-script boundary and before any Ray stop or start command, `ray-launcher` verifies that the configured Ray CLI resolves and is executable; a missing or non-executable CLI fails the primary. On the head, the embedded Ray SDK cluster check is non-fatal for compatibility, but the following `ray status` command is fatal. On a worker, failure to start `ray start --block` and any later non-zero Ray exit both fail the primary; an ordinary process exit preserves the Ray exit code through the launcher and supervisor.

### Legacy compatibility

The `Operations` adapter remains only as a tested compatibility port. Production assembly uses this Ray-on-Kubernetes Adapter and does not call its `ApplyWorkload` method.

## Dependency direction

```text
Kubernetes Task API decode ──► Ray Adapter.Compile
                                   │
                                   ├──► desired Kubernetes objects (Deployment / StatefulSet / Service / Secret / ConfigMap)
                                   ├──► portable Environment requirements + exact PodTemplate mutation targets
                                   ├──► one WorkloadUnit + primary ProcessDeclaration
                                   └──► Info(): inventory, observation contracts, capabilities
```

The Adapter depends on the Runtime-neutral `execution` contracts and the controller-owned Kubernetes compatibility decode. Neither the `execution` framework nor the Kubernetes Provider depends on this package.

## Adding or changing an implementation

Validate changes from `apps/rlark`:

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/workload/...
```
