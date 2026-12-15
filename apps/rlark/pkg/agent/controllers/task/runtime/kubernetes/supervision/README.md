# Kubernetes Process Supervision

This package provides the Runtime-owned workload-assembly facility that turns portable `ProcessDeclaration` values into a supervised container entrypoint. The design contract it serves is documented in [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../../../docs/developer-guide/runtime-provider.md).

## Scope

Tools installation and process supervision are mandatory Runtime facilities, not optional Workload features. A Workload Adapter declares which processes must run; it does not request a supervisor, and it does not choose how the entrypoint is built.

This package does not perform Runtime CRUD, write Task Status, or decide workload shape.

## Interactions and contracts

The Workload container entrypoint is reconstructed from the trusted RLark tools image during Runtime workload assembly. This is a Runtime-owned transformation; the Adapter's rendered desired object does not carry the supervisor command.

Supervised processes keep the original process-group semantics for SIGTERM and SIGKILL. The supervisor terminates all primaries on termination signals and propagates the first failing primary's exit code to the Pod.

## Key mechanisms

### Supervision model

The supervisor is a static `rlark-tools` process with a fixed, declarative supervision contract:

- run order is declaration order;
- primaries are required; auxiliaries are best-effort;
- failure of any primary fails the Pod.

## Design choices

The supervisor is not a general plugin host and does not accept arbitrary runtime-provided behavior.

`kubectl exec` and `kubectl logs` keep working because the supervisor runs inside the existing container boundary and preserves standard streams; it does not interpose a separate shell session or log transport.

## Dependency direction

```text
Workload Adapter ──► []ProcessDeclaration (portable)
                              │
                              ▼
            Kubernetes Runtime workload assembly
                              │
                              ▼
          rlark-tools supervisor entrypoint (container command)
```

Declarations flow one way. Nothing in this package reads the Task API or the Coordinator state.

## Adding or changing an implementation

Validate changes from `apps/rlark`:

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/runtime/...
```
