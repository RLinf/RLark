# Kubernetes Task Controller and Assembly

This directory contains the production Kubernetes Task wiring: assembly construction, the Task pull controller, carrier compatibility decoding, and the observation/environment/runtime subtrees. The design contract it serves is documented in [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../docs/developer-guide/runtime-provider.md); the Runtime-neutral framework it consumes is described in [`pkg/execution/README.md`](../../../execution/README.md).

## Scope

This tree owns Task execution wiring only. It does not own node-agent services, cross-cluster networking, or Node/Pod reporting. Single-Runtime assembly does not imply one physical Node per cluster or a backend local to every Host. Docker and Raw workload runtimes are unimplemented; neither the factory nor its test fixtures advertise support for them.

## Package map

| Package | Responsibility |
| --- | --- |
| `assembly_kubernetes.go` | `BuildKubernetesTaskAssembly`: the production Kubernetes Task wiring entry point |
| `controller.go`, `pull.go`, `resync.go`, `trigger.go`, `push_runtime.go` | Task pull controller, periodic resync scan, and trigger bridging |
| `dispatch.go`, `lifecycle_kubernetes.go`, `execution_kubernetes.go` | Kubernetes Lifecycle decisions dispatched by the Runtime-neutral Host |
| `api/`, `compatibility/`, `kubernetes/` | Decoding of the current Kubernetes Task API, ownership proof for objects created by older Agents, historical carrier ownership recovery, and Kubernetes reconcile profile IDs and projection helpers |
| [`workload/ray/kubernetes/`](workload/ray/kubernetes/README.md) | The single Ray Workload Adapter: desired objects, carrier selection, and phase projection |
| [`environment/kubernetes/`](environment/kubernetes/README.md) | Network, SSH, TensorBoard, and shared-memory Environment handlers |
| [`runtime/kubernetes/`](runtime/kubernetes/README.md) | The Kubernetes `runtime.Provider`, reconcile profile executors, unit lowerer, and [`supervision/`](runtime/kubernetes/supervision/README.md) |
| [`observation/`](observation/README.md) | Scoped observation sources, push reconcilers, and owner-chain profiles |

## Interactions and contracts

### Borrowed dependencies

Clients, Scheme, and RESTMapper are borrowed; the REST configuration is copied. Dependencies must not be reconfigured while the assembly is running.

Trusted images and the resolved native-sidecar capability are fixed at Agent startup and passed as typed values; Build does not read environment variables. Build rejects empty or blank trusted RLark (`Execution.Image`, supplied by `--image`) and TensorBoard images before metadata and RBAC preflight. The RLark image supplies mandatory tools as well as optional networking and SSH facilities; no implicit default image is added.

### Observation scope

The production Kubernetes assembly resolves each Task to the local namespace for its management tenant ID. A claim freezes that tenant for suspension and deletion. The Runtime and Ray Adapter use the same placement for workload roots, Services, SSH Secrets and supervisor ConfigMaps. Creation waits for a verified namespace. Identity-only cleanup checks the namespace ownership record and never creates a missing namespace. An existing or ambiguous Task object in the old shared namespace blocks execution and claim release until the operator completes the [maintenance procedure](../../../../docs/admin-guide/upgrade.md).

The Agent projects `rlark.io/management-job-name` onto the Pod template from the Job controller reference when the Task's Job UID label, parent UID and parent name agree. A template-supplied value is discarded. Missing or conflicting ownership metadata leaves the Pod without a Job attribution for [historical log collection](../../../../docs/deployment.md).

The production observer watches tenant-labelled roots and Pods across namespaces, with independent caches per Runtime and management namespace. Before accepting evidence it checks the owning management Task UID, the tenant’s canonical namespace and the namespace ownership record. A fixed-namespace assembly can restrict its cache to that namespace. Pod and Node reporting use their own caches.

Before constructing any observer, the factory resolves all root and dependency mappings and profiles, then performs `SelfSubjectAccessReview` for root `get/list/watch`, Pod `get/list/watch` when requested, and intermediary `get`, under a shared 30-second deadline. Intermediaries are read directly and are not added to the cache. The observer does not grant or generate RBAC and never requests root `/status` writes; operators must supply the corresponding Role or ClusterRole plus permission to create self-access reviews, which Kubernetes default basic-user authorization normally provides. Sources are built before any runnable is added to the manager.

The observation plane built on this scope — sources, push reconcilers, and owner-chain profiles — is described in [`observation/README.md`](observation/README.md).

### Task trigger and status publication

The control plane re-publishes aggregated image pull progress as status-only Task Updates. The Task pull controller treats such Updates as wake-ups only: `taskDesiredStateChanged` in `controller.go` merges a desired-state hint only when UID, generation, deletion-timestamp presence, labels, annotations, or finalizers changed. Continuous status re-publication therefore cannot force full reconciliation or starve targeted Runtime observation.

Both the targeted observation path (`dispatch.go`) and full reconciliation (`kubernetesWorkloadStatusIntent` in `execution.go`) project the observed workload phase, message, and observed Nodes as a `StatusIntent`, so an observed transition is reported regardless of which path a reconcile takes.

The node-level producer of that pull progress is described in [`pkg/agent/imagepull/README.md`](../../imagepull/README.md).

### Deployment constraint

Kubernetes Task execution replicas within the same management namespace and Agent Kind must connect to the same data-plane cluster. Different Kubernetes execution environments need different logical Agent management scopes. This is a deployment requirement; the system does not enforce backend identity automatically.

## Key mechanisms

### Assembly construction

`BuildKubernetesTaskAssembly` builds one default `kubernetes` Runtime, reuses the existing Host Bundle and shared implementation registry, and constructs the scoped observation runner and management Task resync before returning a usable assembly.

Build may inspect metadata, REST mappings, and observation permissions under a 30-second context deadline. Self-access reviews are authorization queries, not workload writes. Build does not register manager runnables, start LIST/WATCH workers, write Task claim or Status, or create and delete workloads.

Observation controller names are unique only within one runner, and the scope hash is six bytes (48 bits). Unmanaged observers validate names within their observation group rather than reserving process-global controller names during construction, so an uninstalled construction does not poison a later Build.

Lower-level standalone constructors are internal and test seams, not production assembly APIs.

### Setup and lifetime

`Setup` installs the Task pull controller and resync on the management manager and one observation runner on the local manager, once and before either manager starts. It guards one assembly instance, not distinct assemblies; concurrently installing multiple assemblies for the same scope is not a supported production composition. A repeated Setup attempt is rejected.

Managers and the Agent errgroup own startup, context cancellation, and waiting for workers to exit. There is no separate assembly Stop and no dynamic Runtime registry. Stopping the Agent does not delete workloads or release Task finalizers.

### Carrier selection

Deployment, StatefulSet, and BatchJob are carrier choices within the single Ray Adapter registration, not Workload selection entries. A future general Kubernetes Workload API requires a separate public contract and capability design; the current carrier discriminators are not that support.

### BatchJob completion and TTL

Kubernetes owns TTL deletion of the native Job and dependent Pods; Task-owned helper resources remain until Task cleanup. The carrier is `rlinf.io/kubernetes-batchjob/v1`. The Ray Kubernetes Adapter resolves `parameters.ttlSecondsAfterFinished`: omitting it sets 3600 seconds on the native Job, an explicit non-negative value overrides that default, `0` permits immediate cleanup, and a negative value fails compilation with `InvalidArgument` before any object is applied.

The TTL clock starts only when the native Job reports its `Complete=True` or `Failed=True` terminal condition, not when an individual Pod exits. A Pod that exits while a sidecar keeps running therefore delays both completion and cleanup.

How users observe retention and export logs is in the [Jobs guide](../../../../docs/user-guide/jobs.md#completing-and-retaining-ephemeral-tasks).

`kubernetesLifecycle.BeforeReconcile` returns `LifecycleWait` for a BatchJob Task in `Succeeded` or `Failed` with `status.observedGeneration == metadata.generation`, before Runtime preparation or execution. `fastCandidate` uses the same predicate and routes terminal Tasks through Host, preserving the reported result after native TTL deletion or Agent restart. Host deletion/suspension and Node Drain cleanup retain their precedence. Explicit Job restart creates a new Task UID; the Runtime-neutral Host has no BatchJob-specific terminal handling.

BatchJob observation reports terminal phases only for native `Complete=True` / `Failed=True` conditions. Pod and workload-root faults remain diagnostics on `Pending` / `Running`, so recoverable failures cannot trigger the terminal guard. TTL does not acknowledge result delivery, so an Agent outage beyond the retention window can lose the final observation.

### BatchJob configuration replacement

The Adapter declares `UpdateDeleteAndCreate` for the BatchJob workload. The Coordinator handles this mode through the same delete-and-observe flow as `UpdateReplace`: request deletion, observe that the old object is absent, then create the desired object. Provider acceptance of deletion is not completion. Changes synchronized to a non-terminal Task replace the native Job under the same Task UID; explicit Job restart instead deletes the Task, waits for cleanup, and creates a new Task UID.

For `WorkloadReconcileProfile` combined with `UpdateDeleteAndCreate`, the Kubernetes comparator compares the object's recorded `ExecutionRevision` with the Coordinator's expected revision, independently of Kubernetes resource kind. The revision records Runtime/workload identity and compiled-plan, executable-plan, and binding digests; it is not a hash of the observed native spec. Plan changes, including auxiliary resources and environment bindings, can therefore trigger workload replacement. Other profile/mode combinations retain profile-registry or JSON comparison.

Matching valid revisions on a non-deleting object avoid replacement caused by server metadata, status, or defaulting. Missing or malformed revision metadata, a revision mismatch, or an object already being deleted requires replacement. The trade-off is that direct native edits with unchanged revision metadata are not automatically repaired. Revision metadata does not prove ownership; the Provider's ownership and UID checks remain separate.

During BatchJob replacement, Task status projection reports `Pending` rather than assigning the old Job's terminal condition to the new configuration. Deleting Job roots bypass fast observation so reconciliation can finish replacement without preserving an obsolete result.

### BatchJob sidecar compatibility

[Runtime sidecar lowering](runtime/kubernetes/README.md#sidecar-container-lowering) converts restartable init containers to ordinary containers when native-sidecar capability is unavailable. A long-running ordinary sidecar can prevent BatchJob completion and its TTL cleanup; this combination is not automatically rejected. Cluster requirements and Head alias usage are documented in the [Jobs guide](../../../../docs/user-guide/jobs.md).

## Failure and recovery

Manager registration is not a reversible transaction. Any Setup error aborts Agent startup: discard the failed assembly and managers and restart the Agent rather than running a partially installed configuration.

During observation preflight, denial, indeterminate authorization, mapping errors, or API failure abort startup, so setup errors are fatal before manager startup. After startup, cache or worker failures cancel the entire observer group, and cancellation shuts down all sources.

### Legacy compatibility

The `api`, `compatibility`, and `kubernetes` trees are deliberately controller-owned rather than part of the Runtime-neutral `execution` framework, because they encode Kubernetes-specific and version-specific knowledge:

- decoding of the current Kubernetes Task API;
- ownership proof for objects created by older Agents;
- historical carrier ownership recovery;
- Kubernetes reconcile profile IDs and projection helpers needed during upgrades.

Profile executors and their immutable registry are Runtime-owned. This compatibility tree is migration debt, not a stable extension surface. It is removable once supported upgrades no longer need to read or adopt those legacy objects and the public Task API no longer requires the compatibility carrier selectors. New features must not add contracts here for convenience.

## Dependency direction

```text
Agent startup (typed trusted options)
        │
        ▼
BuildKubernetesTaskAssembly ──► execution/host.Bundle ──► Coordinator
        │                                                     │
        ├──► Ray Workload Adapter ◄───────────────────────────┤
        ├──► Environment handlers ◄───────────────────────────┤
        ├──► Kubernetes runtime.Provider ◄────────────────────┘
        └──► scoped observation runner ──► trigger hints
```

The Coordinator receives Runtime-specific object comparison through a comparator injected at Runtime registration. The Kubernetes comparator uses execution-revision comparison for workload delete-and-create and otherwise delegates typed profiles to the immutable Runtime-owned executor registry shared by desired-object validation and Provider Apply. The Coordinator does not know Kubernetes resource kinds and does not import the compatibility tree.

## Adding or changing an implementation

Registering a GVK does not make an arbitrary CRD executable. A compatible Adapter, validated Runtime profiles and capabilities, explicit RBAC, placement, and ownership contracts are still required. The default Agent does not select remote Adapters from configuration merely because their gRPC observation metadata is supported. Follow the checklist in [`pkg/execution/README.md`](../../../execution/README.md#adding-or-changing-an-implementation).

Validate changes from `apps/rlark`:

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/...
```
