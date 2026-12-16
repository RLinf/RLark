# Kubernetes Environment Handlers

This package contains the Kubernetes Environment Handlers that satisfy portable Workload requirements with Runtime-specific delivery. The design contract they serve is documented in [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../../docs/developer-guide/runtime-provider.md).

## Scope

A Workload Adapter declares *what* a workload requires in portable terms and the exact Pod-template mutation targets. Handlers decide *how* the requirement is satisfied on Kubernetes: they produce extra desired objects and mutate the Pod template at the declared targets.

Handlers return declarations and mutations only. They never perform Runtime CRUD and never write Task Status.

## Package map

| Handler | Requirement | Delivery |
| --- | --- | --- |
| Network | Cross-domain connectivity | Injects the network sidecar, required volumes, and environment variables; selects the DNS policy. Cross-domain network injection is centralized here rather than in the Workload Adapter |
| SSH | Workload-declared SSH access | Owns Secret delivery and Pod-template mounting for the declared SSH requirement |
| TensorBoard | Observability sidecar | Appends the TensorBoard sidecar container when the Task requests it |
| Shared memory | `/dev/shm` sizing | Adds or resizes the shared-memory volume |

## Interactions and contracts

### Binding paths

Environment binding happens on every assembly path that can create or update a Workload, including Create, Update, and the Ensure path.

### Trusted image sourcing

Handlers consume trusted images and the resolved native-sidecar capability as typed assembly inputs fixed at Agent startup. The TensorBoard sidecar image comes from the typed trusted assembly input supplied by `--tensorboard-image`; the Handler reads no environment variables and contains no built-in image default.

### Shared responsibility boundary

Workload-level transformations (template mutations, workload identity, image pull secrets, PVC references, Ray resources) are applied once during Workload compilation, before rendering the desired Kubernetes objects. Environment Handlers then operate on the rendered Pod template through the declared mutation targets. The two layers do not duplicate each other's mutations.

## Key mechanisms

### Trusted-injection ordering

Trusted injection must not be bypassed or reordered by Task input: the Handler-owned sidecars, volumes, and environment variables are applied after workload rendering, and a Task cannot pre-seed equivalent entries to take precedence. Handlers are the only source of those entries.

## Design choices

Unsafe Task privileges are gated by an explicit opt-in environment switch (`RLARK_ENABLE_UNSAFE_TASK_PRIVILEGES`). When the switch is unset, privileged settings requested by a Task are not applied. The switch is an operator-level escape hatch, not a per-Task API field.

## Failure and recovery

Binding failure is a non-retryable rejection; it aborts before any Provider write so the Runtime never observes a partially bound object. Build rejects an empty or blank trusted image before RBAC preflight.

## Dependency direction

```text
Workload Adapter ──► portable requirements + exact PodTemplate mutation targets
                              │
                              ▼
               Environment Handler (this package)
                              │
                              ├──► extra desired objects (for example SSH Secret)
                              └──► PodTemplate mutations at declared targets
                                              │
                                              ▼
                              Kubernetes Runtime Provider Apply
```

Handlers depend on the Runtime-neutral environment contracts and on Kubernetes API types. The Workload Adapter does not depend on Handlers, and Handlers do not depend on the Adapter.

## Adding or changing an implementation

A new Handler must be registered in the shared implementation registry before the assembly is built, must declare its requirement name portably so non-Kubernetes Runtimes can satisfy it differently, and must be idempotent: binding the same Workload twice has to produce byte-identical desired objects and mutations.

Validate changes from `apps/rlark`:

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/environment/...
```
