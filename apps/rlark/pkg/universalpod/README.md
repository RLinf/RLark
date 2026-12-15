# UniversalPod contracts

## Scope

UniversalPod is the authoritative typed execution unit for node-scattered
management. It carries one container group, Task ownership, immutable node
binding and a separately identified run. It is not a second Assignment model.

## Package map

- `store.go`: management API access to typed UniversalPod resources.
- `lifecycle.go`: identity, desired-state transitions and observation validation.
- `defaults.go`: effect-free template defaulting from the shipped CRD schema for comparison; no runtime support is inferred from a schema default.

## Interactions and contracts

The Task controller owns desired state. The node runtime supplies observations
for the resource UID, generation, execution ID and version. Container members
are details of one group, not independent Task replicas. Status has its own
API subresource.

## Failure and recovery

Stopped runs cannot resume implicitly. A new run requires confirmed cleanup,
a distinct identifiable operation and a newer Task generation. Deletion
acceptance is not cleanup confirmation. The cleanup finalizer remains until
matching evidence confirms absence of all owned backend resources.

This package defines contracts and API storage, not a Docker implementation or
a production node execution channel.

## Adding or changing an implementation

From `apps/rlark`, run `go test ./pkg/universalpod/... ./pkg/execution/runtime/universalpod/... ./pkg/execution/workload/universalpod/... ./pkg/controllermanager/task/...`.
`make test-envtest` supplies a real API server for CRD validation, generation,
status isolation, conflict fencing and controller watch tests. The ordinary
short suite skips API-server tests. Runtime/backend conformance is outside this
package's current implementation scope.
