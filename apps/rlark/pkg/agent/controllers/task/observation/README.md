# Scoped Task Observation

This package implements the Agent-side observation plane for Task execution: scoped informer sources, push reconcilers, trigger hints, and the owner-chain profile registry. The design contract it serves is documented in [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../docs/developer-guide/runtime-provider.md).

## Scope

Observation is a reconcile accelerator, not a source of truth. Reported state is always re-derived from the current Runtime and Task state during reconciliation.

This package does not perform Runtime CRUD, does not write Task Spec, and never requests root `/status` writes.

## Package map

| Area | Responsibility |
| --- | --- |
| Scope | One Runtime ID, one local workload namespace, one management Task namespace. Trusted assembly input, never supplied by remote Adapter metadata |
| Sources | Namespace-scoped LIST/WATCH on declared root GVKs and optionally Pods |
| Owner-chain profiles | Mapping an observed child back to its workload root |
| Push reconcilers | Fast status reporting driven by observed events |
| Trigger hints | Nudging the Coordinator to reconcile earlier |

## Interactions and contracts

### Observation registration contract

An Adapter advertises its observation contracts through `Info().Observations`. Each entry names a root GVK, an optional owner-chain profile, and whether Pod observation is required. Mapping and profile resolution, the `SelfSubjectAccessReview` preflight, the operator-supplied RBAC requirement, and the construction ordering before manager startup are owned by the assembly; see [the parent package](../README.md). Intermediaries are read directly rather than cached.

### Namespace isolation

Scoped caches and the namespace boundary are established by the assembly-provided trusted scope; see [the parent package](../README.md). Within this package, root, Pod, owner, and management Task reads cannot cross the configured boundary. Cluster-wide Node and Pod reporting caches are a separate mechanism and remain cluster-scoped.

## Key mechanisms

### Owner-chain profiles

The built-in profiles are the ReplicaSet owner chain, used by the Deployment carrier, and the direct profile, used by the StatefulSet carrier. A profile must resolve deterministically from an observed child to exactly one workload root; an unresolvable chain yields no trigger rather than a guessed owner.

### Cost filter

The push path applies a cost filter so that cheap, high-frequency observations do not generate unbounded reconcile work. The filter is a throughput control, not a correctness boundary: suppressed hints only delay a reconcile that periodic resync will perform anyway.

## Failure and recovery

Denial, indeterminate authorization, mapping errors, or API failure during the assembly preflight abort Agent startup, so setup errors are fatal before manager startup. After startup, a cache or worker failure cancels the entire observer group, and cancellation shuts down all sources. Suppressed or lost hints are recovered by periodic resync.

## Dependency direction

```text
Adapter Info().Observations ──► mapping + profile resolution ──► access review
                                                                      │
                                                                      ▼
                               namespace-scoped informer sources ──► push reconcilers
                                                                      │
                                                   ┌──────────────────┴───────────────┐
                                                   ▼                                  ▼
                                        Task status reporting                 Coordinator trigger hints
```

Observation depends on Adapter metadata and the trusted scope. The Coordinator does not depend on this package for correctness. Controller naming within one runner and the scope hash are assembly-owned; see [the parent package](../README.md).

## Adding or changing an implementation

A new root GVK or profile must be declared in the Adapter's `Info().Observations`, must be resolvable through the RESTMapper at assembly time, and must be covered by RBAC that the operator can grant explicitly. Registering a GVK does not make an arbitrary CRD observable or executable.

Validate changes from `apps/rlark`:

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/observation/...
```
