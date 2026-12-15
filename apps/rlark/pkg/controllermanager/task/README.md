# Control-Plane Task Controller

## Scope

This package owns the control-plane half of the split Task status: it
aggregates `status.pullProgress` and `status.events` from the Nodes a Pending
Task observes. The code is internal implementation, not a stable API.

## Package map

| File | Responsibility |
| --- | --- |
| `task_controller.go` | Reconciles one Task: recomputes the aggregated fields from current Node state and publishes them with a merge status patch |
| `freshness.go` | Node -> Task wake-up path: the observed-node field index, the report-changed predicate, and the Node-to-Task mapper |
| `resync.go` | Leader-only periodic scan that re-enqueues Pending Tasks so a lost watch event cannot keep an aggregated value stale forever |

## Interactions and contracts

- The authoritative contract — field ownership, determinism, and the
  `ObservedGeneration` semantics — is documented in
  [`apps/rlark/docs/developer-guide/api-conventions.md`](../../../docs/developer-guide/api-conventions.md).
  This file records how the package meets it.
- **Inputs.** Node status reports (pull progress and node events) and the
  Task's own `status.observedNodes` list, which names the Nodes a Task
  observes.
- **Outputs.** The aggregated `status.pullProgress` and `status.events`,
  published with a merge status patch. These fields are owned only while the
  Task is Pending.
- **Field ownership.** The data-plane half (`status.phase`, `status.message`,
  `status.observedNodes`, `status.observedGeneration`) belongs to the cluster
  agent and is never written here.

## Key mechanisms

- **Targeted wake-up.** Tasks are indexed by each distinct name in
  `status.observedNodes`, so a Node report maps back to exactly the Tasks whose
  aggregated status depends on that Node instead of listing every Task. Index
  keys are deduplicated, because a multi-replica workload may report the same
  node more than once and a duplicate key would emit duplicate requests.
- **Report-changed predicate.** Node objects also carry heartbeat, capacity and
  condition updates on every node-agent tick. A Node update enqueues observing
  Tasks only when pull progress or node events actually changed; creates,
  deletes and generic events always pass. An unexpected object type falls back
  to enqueueing, so the reconciler decides from current state.
- **Pending-only mapping.** The aggregated fields are owned only while the Task
  is Pending. Clearing them on the Pending exit is driven by the Task's own
  watch event, so the Node mapper skips non-Pending Tasks.
- **Deterministic output.** Aggregation walks the observed nodes in sorted
  order, sorts pull progress stably by `(image, node)` and node events
  newest-first, and caps each list at a fixed bound, so identical input
  produces byte-identical status and the reconciler can skip an unchanged
  write.

## Design choices

- **Bounded staleness instead of fixed requeue.** The reconciler never requeues
  itself on an interval. A leader-only scan walks the whole Task population,
  paged so one round cannot become an oversized management API request, and
  waits a jittered 0.8x-1.2x period between rounds so replicas and restarts do
  not align. The paged list uses an uncached reader, because the
  controller-runtime cache rejects a List that carries a continue token.

## Failure and recovery

- **Lost watch events.** The periodic scan re-enqueues Pending Tasks, so a lost
  watch event cannot keep an aggregated value stale forever. The scan keeps no
  memory of previous rounds: every round restarts pagination from the
  beginning, and wake-ups are key-only, so the staleness bound is one resync
  period plus however long the controller needs to drain the round, and a
  controller restart loses no recovery state.
- **Backpressure, not loss.** The scan blocks on a bounded wake-up channel
  rather than dropping keys; the controller drains it into a deduplicating work
  queue, so a slow reconciler paces the scan but does not lose a Task. A failed
  mapping or a failed scan is logged and retried; neither terminates the
  manager runnable.

## Dependency direction

The controller depends only on the management API client and the `rlinf.io`
API types. It does not import agent, Gateway, or runtime packages, and it must
not write any field the cluster agent owns.

## Adding or changing an implementation

After changing the aggregation, wake-up, or resync paths, run the focused
tests from `apps/rlark`:

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/controllermanager/task/...
```
