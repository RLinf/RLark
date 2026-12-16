# rlark-upgrade

`rlark-upgrade` is the self-contained upgrade executor. It wraps `rlarkadm` to perform an upgrade, verify the result through staged health checks, and roll back automatically when verification fails.

The code is internal implementation, not a stable public SDK. Component boundaries are documented in [Technical Architecture](../../../rlark/docs/architecture.md#34-cluster-upgrade); the phase semantics and operator workflow are documented in [Cluster Upgrade](../../../rlark/docs/admin-guide/upgrade.md).

## Scope

This package owns the upgrade executor: its configuration, the health checker, the `rlarkadm`-backed upgrade/rollback flow that runs inside the upgrade Pod, and the exit-code contract through which the executor reports its outcome.

It does not own the `UpgradeJob` / `ClusterUpgradeJob` CRD schemas, the control-plane fan-out, or the UI workflow. The executor is fully autonomous: once started, the upgrade Pod completes precheck, upgrade, verification, and rollback on its own, and the Agent only observes its terminal exit code.

How the data-plane Agent starts the executor, persists rollback-capable cluster state, and interprets the exit code — the `UpgradeDriver` and `StateStore` interfaces and their implementations — is owned by the Agent's [ClusterUpgradeJob controller](../../../rlark/pkg/agent/controllers/clusterupgradejob/README.md).

## Package map

| File | Responsibility | Must not do |
| --- | --- | --- |
| `cmd/rlark-upgrade/main.go` (outside this package) | Executor entry point | Contain upgrade or health-check logic |
| `config.go` | Parses executor configuration from environment variables | Apply defaults that contradict the documented table below |
| `health.go` | Multi-stage health checker and continuous monitoring | Mutate workloads or decide rollback policy |
| `upgrader.go` | Upgrade and rollback flow on top of `rlarkadm` | Reimplement `rlarkadm` precheck, apply, or basic readiness logic |

## Interactions and contracts

### Executor configuration

The executor is configured through environment variables:

| Variable | Meaning | Default |
| --- | --- | --- |
| `DEPLOY_CONFIG` | Deploy-configuration path | `/etc/rlark/deploy-config.yaml` |
| `ROLLBACK_CONFIG` | Rollback-configuration path | `/etc/rlark/rollback-deploy-config.yaml` |
| `AUTO_ROLLBACK` | Whether to roll back automatically | `true` |
| `HEALTH_CHECK_TIMEOUT` | Health-check timeout | `5m` |
| `HEALTH_CHECK_INTERVAL` | Health-check interval | `10s` |

### Exit codes

The exit code is the only channel through which the executor reports its outcome:

| Exit code | Meaning |
| --- | --- |
| 0 | Upgrade succeeded |
| 1 | Upgrade failed, no rollback (`AUTO_ROLLBACK=false`) |
| 2 | Upgrade failed, rollback succeeded |
| 3 | Upgrade failed, rollback also failed |
| 4 | Pre-upgrade check failed |

How the data-plane Agent maps these codes onto `ClusterUpgradeJob` phases and state persistence is documented in the [ClusterUpgradeJob controller](../../../rlark/pkg/agent/controllers/clusterupgradejob/README.md#exit-code-interpretation).

## Key mechanisms

### Upgrade stages

An upgrade validates DeployConfig, applies it through `rlarkadm`, and verifies sustained health.

| Stage | Owner | Content |
| --- | --- | --- |
| 1. Precheck | `rlarkadm` | Deploy-configuration validation |
| 2. Upgrade | `rlarkadm` | RBAC update, PVC expansion, Service update, workload update |
| 3. Basic health check | `rlarkadm` | Component readiness check |
| 4. Deep health check | `rlark-upgrade` | Component ready-ratio check, Pod health check, crash-loop check, Service API lookup, and continuous monitoring |

Verification succeeds after three consecutive passing checks (about 30 seconds with the default
10-second interval). There is no separate two-minute observation phase. Three consecutive failures
or the health-check timeout fail verification. If the health checker cannot be constructed, the
executor logs the error and skips deep verification; a successful exit does not prove that verification ran.
Service checks read Kubernetes Service objects; they do not probe endpoints or network reachability.
Missing component Deployments and Services are tolerated, so passing checks do not establish that
every expected component is installed. Pod checks still require at least one Pod labeled `app=rlark-agent`.

### Health checks

| Check | Threshold | Meaning |
| --- | --- | --- |
| Component ready ratio | >=90% | Deployment ready replicas / desired replicas |
| Container restarts | <=5 | Maximum restart count for a single container |
| Unavailable Pods | 0 | Number of unhealthy Pods |
| Consecutive failures | <3 | Three consecutive health-check failures trigger a rollback |

### State persistence

The executor does not persist cluster state itself. The rollback target (last successful image and deploy configuration) is persisted by the Agent's `StateStore`; the persistence format is documented in the [ClusterUpgradeJob controller](../../../rlark/pkg/agent/controllers/clusterupgradejob/README.md#state-persistence). The executor consumes the mounted rollback-configuration file. `TARGET_IMAGE` and `ROLLBACK_IMAGE` are supplied by the Agent but are not read by the executor; component images come from DeployConfig. A missing or unreadable rollback file falls back to the requested deploy configuration, which does not restore a known-good prior version.

### Running the executor directly

The worker is designed for a Kubernetes Pod. It clears DeployConfig kubeconfig paths and uses
in-cluster API credentials, including for health checks. Ordinary Docker execution with only a
mounted kubeconfig is not supported. For host-side operations, use `rlarkadm upgrade` instead;
that command does not provide the worker's automatic rollback and deep-verification wrapper.

The Agent creates the Job with the `rlark-agent` ServiceAccount and config projections. For manual
execution, use the installed data-plane namespace and ServiceAccount, verify its upgrade and health-check
RBAC permissions, and create `upgrade-config` with complete `deploy-config.yaml` and
`rollback-deploy-config.yaml` keys. The Job below uses that existing account; it does not create
credentials or grant permissions. Use a distinct Job name for each operation and do not run it
concurrently with an Agent-managed upgrade.

```yaml
apiVersion: batch/v1
kind: Job
metadata:
  name: upgrade-job
  namespace: rlark-system
spec:
  template:
    spec:
      serviceAccountName: rlark-agent
      containers:
      - name: upgrade
        image: your-registry/rlarkadm:your-version
        command: ["/usr/local/bin/rlark-upgrade"]
        env:
        - name: DEPLOY_CONFIG
          value: /etc/rlark/deploy-config.yaml
        - name: AUTO_ROLLBACK
          value: "true"
        volumeMounts:
        - name: config
          mountPath: /etc/rlark
      volumes:
      - name: config
        configMap:
          name: upgrade-config
      restartPolicy: Never
```

## Design choices

- The executor and the Agent are coupled only through the terminal exit code: the executor runs precheck, upgrade, verification, and rollback autonomously, so the Agent needs no in-flight status protocol and never reads or writes `ClusterUpgradeJob` status from inside the executor.
- Rollback is executed inside the upgrade Pod itself rather than by the Agent, because the Agent may be unhealthy while its own cluster is being upgraded.

## Failure and recovery

- Three consecutive health-check failures during verification trigger an automatic rollback when `AUTO_ROLLBACK=true`; with `AUTO_ROLLBACK=false` the executor exits with code 1 and leaves the cluster for manual handling.
- The rollback target comes from the mounted rollback configuration. If that file cannot be loaded, the executor reapplies the requested deploy configuration as its fallback; even exit code 2 does not establish restoration to a prior version in that case. Supply and verify a known-good rollback configuration before relying on automatic recovery.
- A rollback that itself fails is reported as exit code 3.

## Dependency direction

```text
ClusterUpgradeJob controller (pkg/agent/controllers/clusterupgradejob)
        │
        ▼
 upgrade executor Pod / container / service (this package)
        │
        ▼
      rlarkadm ──► Kubernetes client-go
```

The Agent-side controller starts the executor and interprets its exit code; this package does not import the controller. The executor depends on `rlarkadm` for the core upgrade logic and on `client-go` for Kubernetes access, and it never reads or writes `ClusterUpgradeJob` status itself - the Agent derives status from the exit code alone.

## Adding or changing an implementation

When changing the executor:

1. keep the exit-code table above authoritative: a new terminal outcome needs a documented code, and the Agent treats unknown codes as failures;
2. keep health-check thresholds and stages consistent with the tables above, and update them here when they change;
3. do not add in-flight status reporting from the executor to the Agent; the exit code is the only outcome channel;
4. add failure and recovery tests covering health-check failure, rollback success, and rollback failure;
5. update the corresponding English and Chinese project documentation.

Adding an upgrade path for another data-plane type is an Agent-side change; see the [ClusterUpgradeJob controller](../../../rlark/pkg/agent/controllers/clusterupgradejob/README.md#adding-or-changing-an-implementation).

Build and push the executor image using `apps/rlarkadm/Dockerfile`:

```bash
make -C apps/rlarkadm rlark-upgrade VERSION=v0.2.0
make -C apps/rlarkadm docker-push REGISTRY=<registry> IMAGE_TAG=v0.2.0
```
