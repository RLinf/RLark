# Runtime, Workload, and Environment Boundary

This document describes the internal execution boundary between RLark's management Task lifecycle, Workload semantics, Environment requirements, and runtime object operations. It states the contract and the capability boundary; implementation mechanics live in the package documentation indexed below. It is an implementation guide, not a public API or evidence that a runtime is supported.

## Compatibility scope

The [Agent startup contract](../reference/configuration.md#agent-startup-file-and-validation) resolves environment, file, and CLI inputs once into typed configuration. There is no hot switching or Raw Driver; Docker Driver assembly requires explicit execution opt-in, and startup enum recognition is not evidence of support. How each startup role constructs its assembly is described in [`pkg/agent/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md).

Kubernetes workload execution retains its existing Agent path. Docker Tasks have an opt-in UniversalPod local-node execution preview with restricted fields; Raw cannot execute workloads. Complete Task/Job user-management acceptance remains separate from local Driver and Host checks. The resource contract and limitations are in the [API reference](../api/reference.md#universalpod-control-plane-preview). Shared execution contracts live in `pkg/execution`, independent of Agent-private packages.

The Kubernetes compatibility contract includes the tenant-derived workload namespace, same-namespace legacy workload adoption, claimant identity format, in-place template mutation, SSH key injection, cross-domain network sidecar injection, and cleanup order. Native PodTemplate storage semantics apply: `persistentVolumeClaim.claimName` references an existing external PVC, while Kubernetes owns PVCs created from `ephemeral.volumeClaimTemplate`.

The Runtime, Workload, and carrier selectors are frozen when a Task is claimed: changing `spec.runtime.kind`, `spec.runtime.name`, or either workload selector on a claimed Task is rejected without Runtime effects and reported as `WaitingForChange`, so an accidental selector edit cannot become an implicit destructive migration. The rejection semantics, legacy finalizer adoption rules, and cleanup ordering are documented in [`pkg/agent/execution/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/execution/README.md).

## Layered responsibilities

| Layer | Owns | Must not do |
| --- | --- | --- |
| Task Host (Runtime-neutral) | Task filtering, claim annotations and cleanup finalizer, frozen-selector comparison, Lifecycle dispatch, Agent-owned Status fields | Inspect Runtime-specific object fields, or let Lifecycle code patch the Task directly |
| Coordinator | Compile, resolve, bind, diff, ordered apply, observe; identity-only cleanup | Know Runtime resource kinds, or treat its cache as authoritative |
| Workload Adapter | Declarations only: desired objects, inventory, Environment requirements, process declarations, semantic observation | Perform Runtime CRUD, write Task Status, or access a Runtime Provider |
| Environment Handler | Runtime-specific delivery of portable requirements (extra objects + template mutations) | Perform Runtime CRUD or write Task Status |
| Runtime Provider | Runtime object Get/List/Apply/Delete, instance snapshots, workload assembly | Decide workload shape or read the Task API |

For Kubernetes Tasks the control-plane Task controller owns aggregated `pullProgress` and `events`; the Agent Host owns execution lifecycle. For Docker Tasks the control-plane Host owns Task execution admission and UniversalPod desired state. A persisted UniversalPod is not runtime success.

## Remote boundaries

The components that need external implementations — Workload Adapters and Runtime Providers — have versioned remote protocol definitions; the wire-level contracts are documented in the transport packages indexed below.

Workload Adapters may be built in or remote. Both implement the same internal `workload.Adapter` contract, return declarations only, and cannot access Runtime Providers or write Task status directly. This is the primary extension path for externally implemented Job types such as VolcanoJob or PyTorchJob.

Environment Resolver/Binder, Coordinator, Compatibility Mapper, and Instance Projection remain in-process so platform policy, final admission, and external API mutation stay in RLark Core. Logs, Exec, and Watch are not included in the current Runtime protocol version; they should be added as optional services only when a real remote implementation requires them.

The Go interfaces behind these boundaries are internal implementation contracts within the repository. They are narrower than the service-based Runtime Provider contract and must not be treated as a stable public SDK or wire protocol.

## Capability-to-package documentation index

Implementation detail for each capability is maintained next to its code. Each entry below is the authoritative description of how that capability currently behaves.

| Capability | Package documentation |
| --- | --- |
| Agent startup inputs, role construction, startup sequence, tunnel supervision | [`pkg/agent/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md) |
| Runtime-neutral framework: Host ownership and claim contract, Coordinator paths, outcomes and retry classes, periodic resync, canonical identity and ownership, assembly admission, legacy compatibility | [`pkg/agent/execution/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/execution/README.md) |
| Internal distributed execution core and peripheral Runtime/storage shims; no production registration or Docker/Raw support | [`pkg/agent/execution/distributed/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/execution/distributed/README.md) |
| Scoped node target reads, observation publication and session-bound execution grants; authenticated transport integration remains external | [`pkg/agent/execution/nodeaccessshim/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/execution/nodeaccessshim/README.md) |
| Single-Runtime Kubernetes Task assembly, Setup lifetime, observation scope, carrier selection, Kubernetes compatibility tree | [`pkg/agent/controllers/task/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/README.md) |
| Ray Workload Adapter: configuration envelope, node placement normalization, semantic observation, inventory and cleanup order, process declarations | [`pkg/agent/controllers/task/workload/ray/kubernetes/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes/README.md) |
| Environment Handlers: network sidecar, SSH, TensorBoard, shared memory, privileged-capability gating | [`pkg/agent/controllers/task/environment/kubernetes/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/environment/kubernetes/README.md) |
| Kubernetes Runtime Provider: reconcile profiles, Pod field defaulting, auxiliary adoption, retained objects, PVC handling | [`pkg/agent/controllers/task/runtime/kubernetes/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes/README.md) |
| Process supervision and the reconstructed container entrypoint | [`pkg/agent/controllers/task/runtime/kubernetes/supervision/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes/supervision/README.md) |
| Scoped observation: registration contract, owner-chain profiles, namespace isolation, cost filter | [`pkg/agent/controllers/task/observation/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/observation/README.md) |
| Shared Host, Coordinator and resource management | [`pkg/execution/README.md`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/README.md) |
| Environment declaration/effect separation and binding contracts | [`pkg/execution/environment/doc.go`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/environment/doc.go) |
| Remote Workload Adapter wire protocol | [`pkg/execution/workload/transport/grpc/doc.go`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/workload/transport/grpc/doc.go) |
| Remote Runtime Provider wire protocol | [`pkg/execution/runtime/transport/grpc/doc.go`](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/runtime/transport/grpc/doc.go) |

## Current capability matrix

| Capability | Kubernetes | Docker | Raw |
| --- | --- | --- | --- |
| Task claim and finalizer | Supported | Control-plane intent only; cleanup waits for runtime evidence | Not implemented |
| Deployment | Supported | Not applicable | Not applicable |
| StatefulSet | Supported | Not applicable | Not applicable |
| Container/process execution | Kubernetes Pods | Spec scaffolding only | Spec scaffolding only |
| Status observation | Supported | Not implemented | Not implemented |
| Runtime logs | Kubernetes Pod fallback | Not implemented | Not implemented |
| Exec | Kubernetes path | Not implemented | Not implemented |
| Existing PVC references and generic ephemeral volumes | Kubernetes-native Pod semantics; RLark does not own referenced PVCs | Not implemented | Not implemented |
| GPU and devices | Kubernetes resource semantics | Not implemented | Not implemented |
| Addon and Delivery | Supported | Not implemented | Not implemented |
| Cross-cluster workload networking | Kubernetes sidecar path | Not implemented | Not implemented |
| Image pull observation | Supported | Partial monitor only; no execution path | Not applicable |

This matrix documents current behavior only. These capabilities are not advertised through Node or another external resource.

## Contract extension requirements

Runtime Providers and Workload adapters may be extended with version negotiation, idempotent operations, observation, logs, exec, recovery, service identity, and conformance tests. Such extensions require separate API review and must preserve the Kubernetes compatibility and Runtime-selector contracts documented above.
