# Kubernetes Runtime Provider

This package implements the Kubernetes `runtime.Provider`: object resolution, reconcile profile executors, workload assembly, and the unit lowerer. The design contract it serves is documented in [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../../docs/developer-guide/runtime-provider.md).

## Scope

The Provider is the only component that performs Kubernetes CRUD for Task execution. It never decides workload shape, never reads the Task API, and never writes Task Status.

The Provider presents Kubernetes capability honestly: it does not advertise Docker or Raw support, and it does not accept a desired object whose reconcile profile it cannot execute.

## Package map

| Area | Responsibility |
| --- | --- |
| Provider | Resolve, Apply, Delete, and observe Runtime objects for declared GVKs |
| Reconcile profile executors | The immutable registry of versioned update projections |
| Workload assembly | Reconstruct the container entrypoint from the trusted tools image; see [`supervision/`](supervision/README.md) |
| Unit lowerer | Translate portable `WorkloadUnit` and `ProcessDeclaration` values into container fields |

## Interactions and contracts

### Canonical metadata

The Provider writes canonical ownership and execution-revision metadata on every object it creates. Ownership proof is required before any adopt, mutate, or delete; see [`pkg/agent/execution/README.md`](../../../../execution/README.md#canonical-identity-and-ownership).

### PVC handling

Referenced external PVCs are outside RLark ownership and are never created or deleted by the Provider. Generic ephemeral PVCs follow their Pod lifecycle and are not declared as inventory candidates.

## Key mechanisms

### Reconcile profiles

Each desired object selects a typed reconcile profile. The profiles are:

| Profile | Used by | Update semantics |
| --- | --- | --- |
| Workload projection | Deployment, StatefulSet carriers | Project the managed workload fields, preserving server-defaulted fields |
| Service projection | Ray head Service | Project managed spec fields, preserving allocated cluster state |
| Shared-field projection | Ray bootstrap ConfigMaps | Project only the keys RLark owns, leaving foreign keys intact |

### Pod field defaulting

Workload projection preserves conservatively defaulted Pod fields rather than resetting them on every Apply. The projection carries explicit values for `restartPolicy`, `dnsPolicy`, and `schedulerName` so the rendered desired object matches what the API server stores, which keeps repeated reconciles of an unchanged Task a no-op.

### Sidecar container lowering

The unit lowerer is a pure function over the declared units and an injected `Capabilities` value; it performs no probing of its own. When `Capabilities.NativeSidecarContainers` is true, Adapter-declared restartable init containers are preserved. Otherwise every restartable init container in a declared Pod or PodTemplate unit is lowered into an ordinary container, because an API Server that does not know `Container.restartPolicy` silently drops the field during decoding and turns the declared sidecar into an init container that never terminates.

Lowering identifies a sidecar as an init container whose `restartPolicy` is `Always`, clears that field, and appends it after the existing ordinary containers while preserving the declared order; init containers without a restart policy keep their original position and relative order. A sidecar whose name collides with an ordinary container is a conflict fault rather than a silent overwrite, and a unit without any restartable init container is left untouched so repeated reconciles stay a no-op.

`Capabilities` is resolved here by `ResolveCapabilities`, which maps the `--sidecar-containers` mode to the capability: explicit `enabled` and `disabled` return directly, while `auto` reads the data-plane API Server version through a `ServerVersionDiscoverer`. The default discoverer issues `GET /version` over the local REST client, so the read honors the caller's context and is bounded by an explicit probe timeout; an already cancelled context fails before any request is issued. The cluster Agent performs this resolution once during assembly and injects the result, so the runtime never probes per Task. The operator-facing contract of the three modes, the capability boundary of `auto`, and the deprecated `KUBERNETES_SUPPORT_SIDECAR_FEATURE` override are documented in [Agent sidecar containers mode](../../../../../../docs/reference/configuration.md#agent-sidecar-containers-mode).

### Auxiliary object adoption

Objects an Adapter declares with a fixed RLark-reserved name are matched by exact name within the Task's inventory scope. The Ray head Service is such an exact-name auxiliary candidate: it is adopted when its name and inventory scope match and ownership can be proven, which keeps a Service created by an older Agent manageable after upgrade.

### Retained objects

Ray bootstrap ConfigMaps use RLark-reserved fixed names and are declared with `Retain` lifecycle, so Task cleanup leaves them in place for subsequent Tasks. Their updates use shared-field projection, so RLark-owned keys converge while foreign keys are preserved.

## Design choices

Desired objects select typed reconcile profiles instead of letting the Provider infer update policy from manifest kinds. The registry is immutable and Runtime-owned. The same registry backs desired-object validation, Provider Apply, and the Coordinator's object comparator, so a desired object that validation accepts is always executable.

## Failure and recovery

Adoption requires provable ownership; an object whose ownership cannot be proven is never adopted, mutated, or deleted. The Provider reads legacy metadata forms without rewriting cached objects, so objects created by older Agents remain manageable after upgrade.

## Dependency direction

```text
Coordinator ──► runtime.Provider (this package)
                       │
                       ├──► reconcile profile executors (immutable registry)
                       ├──► unit lowerer ──► container command / env / ports
                       ├──► workload assembly ──► supervision entrypoint
                       └──► Kubernetes API CRUD
```

The Provider depends on the Runtime-neutral `execution` contracts and on Kubernetes API types. The Coordinator does not know Kubernetes resource kinds, and Workload Adapters do not depend on this package.

## Adding or changing an implementation

A new desired-object kind needs a declared GVK, an entry in the reconcile profile registry whose executor the Provider can run, explicit RBAC, and an ownership contract. Registering a GVK alone does not make an arbitrary CRD executable.

Validate changes from `apps/rlark`:

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/runtime/...
```
