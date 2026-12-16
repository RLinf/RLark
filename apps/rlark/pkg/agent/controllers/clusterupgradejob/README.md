# clusterupgradejob

This package is the data-plane Agent controller that reconciles `ClusterUpgradeJob` resources into local upgrade executions. It owns the `UpgradeDriver` and `StateStore` orchestration interfaces, their Kubernetes implementations, and the state machine that starts the upgrade executor, monitors its outcome, and records the result.

The executor itself (`rlark-upgrade`: health checks, rollback, exit codes) lives in [`apps/rlarkadm/pkg/upgradeexecutor`](../../../../../rlarkadm/pkg/upgradeexecutor/README.md). The architectural motivation is documented in [Technical Architecture - Cluster Upgrade](../../../../docs/architecture.md#34-cluster-upgrade); the operator workflow in [Cluster Upgrade](../../../../docs/admin-guide/upgrade.md).

## Scope

This package owns:

- the `UpgradeDriver` and `StateStore` interfaces that abstract platform-specific upgrade orchestration;
- the Kubernetes implementations `K8sDriver` (upgrade as a `batch/v1.Job`) and `ConfigMapStateStore` (state in a ConfigMap);
- the `ClusterState` persistence contract (current image plus current deploy configuration) used as the rollback source;
- the pull reconciler that drives a `ClusterUpgradeJob` from `Pending` through `Upgrading` to a terminal phase and interprets the executor exit code.

It does not own the `ClusterUpgradeJob` CRD schema, the control-plane fan-out from `UpgradeJob`, or the upgrade executor logic. The executor's health checks, rollback flow, and exit-code definitions are owned by [the upgrade executor](../../../../../rlarkadm/pkg/upgradeexecutor/README.md).

## Package map

| File | Responsibility | Must not do |
| --- | --- | --- |
| `controller.go` | Controller registration and manager wiring | Contain reconcile logic |
| `pull.go` | `pullReconciler` state machine: start, monitor, success/failure/rollback outcome handling | Talk to Kubernetes workloads directly; that is the driver's job |
| `driver.go` | `UpgradeDriver`, `StateStore`, `ClusterState`, `JobStatus`, `JobResult` definitions | Contain platform-specific code |
| `driver_k8s.go` | `K8sDriver` and `ConfigMapStateStore` Kubernetes implementations | Decide phase transitions or rollback policy |

## Interactions and contracts

### Orchestration interfaces

`StateStore` abstracts persistence of cluster state and is the only data source for automatic rollback:

```go
type StateStore interface {
    // Get returns the current ClusterState.
    // It returns an error matching apierrors.IsNotFound when no state exists.
    Get(ctx context.Context) (*ClusterState, error)

    // Save persists the ClusterState.
    Save(ctx context.Context, state *ClusterState) error
}

type ClusterState struct {
    Image        string // current upgrade-worker image
    DeployConfig string // complete deploy-configuration YAML
}
```

`UpgradeDriver` abstracts how the upgrade executor is started and how its status is queried:

```go
type UpgradeDriver interface {
    // StateStore returns the StateStore used by this driver.
    StateStore() StateStore

    // PrepareConfig persists the configuration for this upgrade attempt.
    PrepareConfig(ctx context.Context, job *ClusterUpgradeJob, config string) (configRef string, err error)

    // CleanupConfig removes the config created by PrepareConfig.
    // NotFound / already-gone is not an error.
    CleanupConfig(ctx context.Context, job *ClusterUpgradeJob) error

    // StartUpgrade starts the upgrade workload.
    StartUpgrade(ctx context.Context, job *ClusterUpgradeJob, rollbackImage, configRef string) (jobName string, err error)

    // CheckStatus returns the current status of the upgrade.
    CheckStatus(ctx context.Context, jobName string) (JobStatus, error)
}
```

The only implementations are `K8sDriver` and `ConfigMapStateStore`, selected when the agent type is Kubernetes. For any other agent type the reconciler returns an error and the `ClusterUpgradeJob` surfaces as `Failed`; Docker and Raw drivers are not implemented, and no file-based state store exists.

### Executor startup contract

`K8sDriver` creates a `batch/v1.Job` running `/usr/local/bin/rlark-upgrade` from the supplied administration image and passes the upgrade parameters through the `TARGET_IMAGE`, `ROLLBACK_IMAGE`, `AUTO_ROLLBACK`, and `HEALTH_CHECK_TIMEOUT` environment variables (the health-check timeout is half the job timeout), plus the mounted `deploy-config` file from the per-upgrade ConfigMap and an optional `rollback-config` file projected from the `rlark-state` ConfigMap. The executor-side environment-variable and exit-code contract is defined in [the upgrade executor](../../../../../rlarkadm/pkg/upgradeexecutor/README.md).

### Exit-code interpretation

The exit-code definitions are owned by the executor (see [exit codes](../../../../../rlarkadm/pkg/upgradeexecutor/README.md#exit-codes)). This package interprets them as three outcome classes:

| Exit code | Agent handling |
| --- | --- |
| 0 | `StateStore.Save()` writes the new state; the job is marked `Succeeded` |
| 2 | State unchanged; the job is marked `RolledBack` |
| any other non-zero | State unchanged; the job is marked `Failed` |

A newly added executor exit code therefore degrades to a failure rather than an undefined state.

### Config patch

`ClusterUpgradeJob.spec.configPatch` carries the complete deploy configuration for this upgrade. A non-empty value is used as-is; an empty value keeps the current configuration from the `StateStore`. Despite its name the field is not an incremental patch. The operator-facing requirements are documented in [Cluster Upgrade](../../../../docs/admin-guide/upgrade.md#deploy-config).

### State persistence

`ConfigMapStateStore` stores the state in ConfigMap `rlark-state` in the `rlark-system` namespace:

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: rlark-state
  namespace: rlark-system
data:
  image: "registry/rlarkadm:v0.0.10"
  deploy-config: |
    apiVersion: rlark.io/v1alpha1
    kind: DeployConfig
    ...
```

On `Save`, an empty `DeployConfig` leaves the stored `deploy-config` unchanged, because it means the user did not provide a config patch for this upgrade.

## Key mechanisms

### Reconcile state machine

The reconciler only handles jobs whose `rlark.io/cluster` label matches the agent's management namespace, and ignores jobs already in a terminal phase.

- `Pending` (or empty phase): read the current state (a NotFound state means a first upgrade), resolve the effective configuration, `PrepareConfig`, `StartUpgrade`, and move to `Upgrading`.
- `Upgrading`: poll the driver for the job result every 30 seconds and map it to `Succeeded`, `RolledBack`, or `Failed` using the exit-code classes above.
- On a first upgrade (no stored state), auto rollback is disabled for the run because no rollback target exists.

### Restart recovery and idempotency

The upgrade `batch/v1.Job` uses the stable name `upgrade-<ClusterUpgradeJob name>`, and both `PrepareConfig` and `StartUpgrade` tolerate `AlreadyExists`, so an agent that restarts after creating resources but before recording status resumes monitoring instead of creating duplicates. The Job sets `BackoffLimit: 0`, a one-hour TTL after finishing, and `ActiveDeadlineSeconds` of twice the user timeout so the hard deadline cannot kill the Pod before rollback completes and the exit code is lost.

### Outcome inference when the Job disappears

If the upgrade Job no longer exists when the agent checks (TTL-cleared or manually deleted), the reconciler infers the outcome from the `StateStore`: a stored image equal to the spec target means the upgrade succeeded; anything else is treated as a failure.

## Design choices

- The agent and the executor are coupled only through the terminal exit code; the agent never reads in-flight executor status, and the executor never writes `ClusterUpgradeJob` status.
- Rollback runs inside the upgrade Pod itself (driven by `AUTO_ROLLBACK`); the agent does not create a separate rollback Job because the agent itself may be unhealthy during the upgrade.
- Orchestration is abstracted behind `UpgradeDriver` and `StateStore` so another data-plane type can supply its own executor startup and state persistence without changing the executor.

## Failure and recovery

- A `StateStore.Save` failure after a successful run is returned as an error so the reconciler retries before declaring success.
- State is written back only on exit code 0; failure and rollback leave the previous state unchanged, so the rollback target of the next upgrade stays the last image and configuration that succeeded.
- `CleanupConfig` failures are logged but do not change the outcome; cleanup treats NotFound as success.
- A driver creation failure (unsupported agent type) marks the job `Failed` with the error message.

## Dependency direction

Upgrade image references are used unchanged. New Jobs explicitly run `/usr/local/bin/rlark-upgrade`;
dedicated worker images remain compatible if they provide that path. Existing Jobs are resumed without
rewriting their Pod templates.

```text
pullReconciler (this package)
        │
        ▼
 UpgradeDriver ──► StateStore (rollback target)
        │
        ▼
 upgrade executor Pod (pkg/upgradeexecutor, rlarkadm image)
```

This package depends on the management client for `ClusterUpgradeJob` access and on the local Kubernetes client for the driver. It does not import `pkg/upgradeexecutor`; the two sides share only the environment-variable and exit-code contract.

## Adding or changing an implementation

When adding a `StateStore` or `UpgradeDriver` for another data-plane type:

1. keep `Get` distinguishable from "no state exists" so the reconciler can tell a first install from a lost state;
2. make `PrepareConfig` and `StartUpgrade` idempotent and restart-recoverable, keyed by the `ClusterUpgradeJob` identity rather than by a generated name held only in memory;
3. persist state only after a successful run, so the rollback target stays the last known-good image and configuration;
4. map the executor's terminal result onto the documented exit-code classes instead of inventing new status semantics;
5. add failure and recovery tests covering a lost start response, a lost status query, and an executor that fails after the upgrade but before verification;
6. update the corresponding English and Chinese project documentation.

Scaffolding, enum values, or configuration options do not by themselves make a data-plane type supported. Docker and Raw upgrade drivers do not exist and must not be presented as supported upgrade paths.
