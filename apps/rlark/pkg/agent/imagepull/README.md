# Image pull monitoring (`pkg/agent/imagepull`)

## Scope

Kubernetes image-monitor eligibility evaluates native nodeName, labels and required node affinity
from the compiled Task Pod template and native placement. It does not interpret
management descriptions or decide taints, capacity and inter-Pod affinity.
Missing node identity/API or lookup errors skip work until periodic reevaluation;
recovery does not require a new Task write. Constraint compilation is documented
in [nodeplacement](../../nodeplacement/README.md).

This package implements node-level image pull progress monitoring for the node
Agent. The `Puller` watches management Tasks, evaluates which of their images
are relevant to the local node, and monitors pulls initiated by other
components (kubelet, `ctr`, the CRI plugin). It never initiates pulls itself,
never writes Task status, and reports progress only to the management
`Node.status.pullProgress` field through a `ProgressPatcher`. It is a
best-effort observability optimization: dropping its work never affects
workload correctness, because the kubelet or runtime pulls images at Pod
scheduling time regardless.

## Package map

- `puller.go` — the `Puller`: Task informer event handlers, node-selector
  filtering, per-Task pulled-image state, the in-flight image set, a bounded
  worker pool, the bounded re-arm budget and periodic re-evaluation loop,
  progress aggregation, and the merge patch to the management Node status
  subresource.
- `runtime.go` — the `ImagePuller` interface and its runtime backends:
  `containerdPuller` (containerd event subscription plus content-store
  polling), `dockerPuller` (existence polling via the `docker` CLI), the
  `pullMonitorWindow`, and the `ErrPullMonitorIdle` sentinel.

## Interactions and contracts

- **Input**: a shared Task informer. `NewPuller` registers its handlers and
  must be called before the informer factory starts. Events are filtered by
  Runtime kind vs. Agent type and, on Kubernetes, by compiled native placement
  and the Pod template against a freshly read native Node. Matching includes
  nodeName, label requirements and required affinity through `nodeplacement`;
  missing identity, compilation errors and lookup failures skip monitoring until
  reevaluation rather than allowing all nodes.
- **Output**: `ProgressPatcher.PatchPullProgress` applies a JSON merge patch
  containing only `status.pullProgress` to the management Node status
  subresource. The package writes no other field and never touches Task
  status; the control-plane Task controller
  (`pkg/controllermanager/task/task_controller.go`) aggregates these Node
  entries into `Task.status.pullProgress`.
- **Downstream effect on the Task controller**: the control plane re-publishes
  aggregated pull progress as status-only Task Updates, which the data-plane
  Task controller treats as wake-ups only. The trigger and status-publication
  contract is documented in
  [`pkg/agent/controllers/task/README.md`](../controllers/task/README.md#task-trigger-and-status-publication).

## Key mechanisms

- **Observation, not pulling**: `ImagePuller.Pull` waits for another component
  to pull the image. containerd monitoring subscribes to `/images/create`
  events and polls `ContentStore().ListStatuses()` every second for download
  progress; docker monitoring polls image existence every two seconds without
  byte progress.
- **Bounded monitor window**: each monitored image gets its own child context
  and a fixed observation window (default 30 minutes,
  `defaultPullMonitorWindow`). The window starts when monitoring starts and is
  never extended by observed download activity, because containerd does not
  record which image an in-progress ingest belongs to. When the image is not
  confirmed present within the window, monitoring stops with an error wrapping
  `ErrPullMonitorIdle`, and cancelling the child context releases the
  containerd event subscription and the goroutines behind it. This is an
  expected outcome, not a pull failure: the Pod may be scheduled elsewhere,
  unschedulable, or deleted, or the pull may be slower than the window. The
  stale progress entry is removed from the Node status.
- **Bounded re-arming**: after a window expires, monitoring is re-armed by any
  Task event for the image — including informer resyncs that carry an
  unchanged ResourceVersion — and by a periodic scan of the informer store
  (`taskReevaluateInterval`, default 5 minutes) that also covers deployments
  where informer resync is disabled. Re-arming is budgeted per image and per
  Task spec generation (`maxMonitorRearms`, 3 attempts); a new
  `metadata.generation` resets the budget. ResourceVersion is deliberately not
  used: Task status is rewritten throughout a workload's life, and resetting
  the budget on those status-only writes would re-arm monitoring forever for
  an image nothing pulls on this node. The budget keeps an abandoned pull from
  rewriting `Node.status.pullProgress` indefinitely.
- **In-flight deduplication**: each monitor occupies a worker until the pull
  completes or its window expires, and Task updates (including informer
  resyncs and periodic re-evaluation) keep re-evaluating images that are not
  pulled yet. `claimInflight` therefore admits at most one job per image;
  duplicates are dropped before they reach the queue.
- **Bounded concurrency and backpressure**: four workers consume a 64-slot
  buffered job channel. When the buffer is full, new jobs are dropped with a
  log line; the in-flight claim is released so a later event can retry.
- **Reporting only observed activity**: arming a monitor produces no progress
  entry. Monitoring starts whenever an image is relevant to this node, which
  is not evidence that anything pulls it here, so an entry appears only once
  the image is confirmed present (`completed`) or content-store ingests that
  started inside the window are observed (`pulling`). An image that is already
  present but was not confirmed by the existence check therefore adds no entry
  at all, instead of a pull hint on every task start. Ongoing progress is
  reported at most once per second and only when a field changed, so the entry
  is not rewritten with an ever-growing elapsed time; terminal transitions
  (completed, failed) are reported immediately. Progress is also logged
  locally so it remains observable when the management server is unreachable.
- **Observation scope**: containerd's content store reports in-progress
  ingests without an owning image reference, and the CRI plugin does not
  attach distribution-source labels to kubelet pulls. Monitoring discards
  ingests that started before its window (`ingestsStartedSince`), but byte
  counters still describe node-level download activity: a concurrent pull of
  an unrelated image started inside the window is counted toward the monitored
  image. Docker monitoring reports existence only, without byte progress.
- **Reference normalization**: existence checks probe both the reference
  written in the Task spec and its Docker-normalized form
  (`candidateImageRefs`), because containerd's CRI plugin stores the
  normalized reference.

## Design choices

- Monitoring instead of pulling keeps the node Agent free of registry
  credentials and avoids double pulls; the trade-off is that progress exists
  only while another component actually pulls on this node, which is why the
  monitor window bounds a monitor's lifetime and its worker occupation.
- The window is absolute rather than renewed by observed activity. Renewal
  would require attributing an in-progress ingest to the monitored image,
  which containerd does not expose, so unrelated downloads on the same node
  would keep a monitor alive indefinitely. The cost is that a pull slower than
  the window is abandoned by monitoring — the pull itself is unaffected — and
  progress reporting has a gap until the next bounded re-arm.
- Recovery uses two independent paths, informer resyncs and a periodic store
  scan, because resync may be disabled and a resynced Task carries an
  unchanged ResourceVersion. Both share one re-arm budget so recovery cannot
  turn into an unbounded monitor-and-give-up cycle. The budget is keyed by
  spec generation rather than ResourceVersion so that status writes, which the
  control plane performs continuously for a running workload, cannot refill it.
- Progress is published from observed runtime activity only. Reporting a
  pending state when a monitor is armed would describe the Agent's own
  intent rather than the node, and would mark every task start — including
  restarts of a workload whose image is already cached — as waiting for a
  pull. The trade-off is that the gap between Pod creation and the first
  observed ingest shows no pull entry.
- Per-Task pulled state plus the shared in-flight set separate two concerns:
  skipping images a Task has already completed versus preventing concurrent
  monitors for the same image across Tasks.

## Failure and recovery

- **Patch failures**: each Node status patch is retried up to three times with
  a 200 ms delay; a persistently failing final report is logged and dropped.
- **Agent restart**: in-memory progress state is lost, so `Run` first clears
  `Node.status.pullProgress` before serving. Entries left by a previous
  process describe pulls that no longer exist and would otherwise surface for
  a later Task reusing the same image. A pre-restart pull is re-evaluated from
  Task events; the existence check skips images that are already present.
- **Window give-up**: an `ErrPullMonitorIdle` result removes the progress
  entry, cancels the containerd subscription, and releases the worker; it is
  logged at verbosity 1, not as an error. Monitoring is re-armed within the
  per-generation budget by the next Task event, informer resync, or periodic
  re-evaluation; once the budget is exhausted, the image is monitored again
  only after the Task spec changes.
- **Stale entries for present images**: when the existence check finds an
  image already present, any leftover progress entry for it is removed before
  the job is marked pulled.

## Dependency direction

The package depends on the API types (`api/rlark.io/v1alpha1`), shared utils,
and the containerd/docker clients. It has no dependency on the Task
controllers or the execution host; the node Agent wires it up with an informer
and a `ProgressPatcher` implementation.

## Adding or changing an implementation

A new runtime backend implements `ImagePuller` (`Pull` blocks until the image
is present, the context is cancelled, or the monitor window expires;
`ImageExists` is best-effort) and is mapped in `RuntimeFor`/`NewImagePuller`.
Keep `ErrPullMonitorIdle` semantics: giving up on monitoring must be
distinguishable from a pull failure. Release every runtime subscription and
goroutine when `Pull` returns. Run the package tests:

```bash
go test ./apps/rlark/pkg/agent/imagepull/...
```
