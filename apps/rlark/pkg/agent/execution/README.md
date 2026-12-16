# Agent execution shims

## Scope

This directory contains Agent-specific distributed execution prototypes and
storage/access shims. The shared Host, Coordinator, workload, environment and
runtime contracts are owned by [pkg/execution](../../execution/README.md).

## Package map

- [distributed](distributed/README.md): internal prototype coordination.
- [kubernetesstoreshim](kubernetesstoreshim/README.md): prototype API storage.
- [nodeaccessshim](nodeaccessshim/README.md): scoped prototype access.
- [sharedcontrolshim](sharedcontrolshim/README.md): prototype control assembly.

## Dependency direction

These shims may depend on shared execution contracts. The shared core and the
control-plane UniversalPod assembly do not depend on these shims. UniversalPod
is not encoded into the prototype Assignment representation.
