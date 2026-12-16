# Administration deployment execution

## Scope

This package tree owns environment-specific installation, removal, and deployment-upgrade effects.
It does not own the shared DeployConfig schema or the upgrade worker's verification/rollback flow.

## Package map

| Package | Responsibility |
| --- | --- |
| `kubernetes/`, `docker/`, `raw/` | Environment-specific install/uninstall execution |
| `upgrader/` | Deployment-upgrade selection and Kubernetes upgrade application |
| `context/` | Existing component-callback clientset and kubeconfig context keys |
| `result/` | Installation/upgrade summaries and their output formatting |

## Interactions and contracts

[Administration](../administration/README.md) selects operations; executors consume component definitions,
certificates, and health checks. [Upgradeexecutor](../upgradeexecutor/README.md) wraps administration with
verification and rollback. Environment deployment scaffolding does not establish Docker/Raw workload runtime
support; unsupported deployment-upgrade implementations return their existing errors.

## Key mechanisms

Kubernetes deployment validates distinct core/Gateway targets and runtime/owner users and refuses target relocation
against stored configuration. Database Secrets carry the Namespace UID; updates reject unknown ownership.
Deployment starts ordinary services, not storage initialization Jobs. Each owner initializes its database at startup,
then closes the owner connection and serves through the runtime connection. Gateway uses Recreate deployment to avoid
overlap with its old Pods. PostgreSQL locks/state records serialize repeatable schema/import effects. Initialization
is not atomic across core migrations, security import and Gateway import.

Docker/Raw control-plane installers reject execution before writing files or starting processes because isolated
storage bootstrap is not implemented there. Standalone binaries initialize their storage during startup.

## Failure and recovery

Execution retains existing readiness waits, error chains, and uninstall ownership safeguards. Operation
selection does not add automatic rollback; the upgrade worker owns its rollback policy. Operator procedures
remain in [Deployment](../../../rlark/docs/deployment.md) and [Cluster Upgrade](../../../rlark/docs/admin-guide/upgrade.md).

## Dependency direction

Executors consume core configuration and component contracts; they do not import administration assembly,
upgradeexecutor, servercli, or Gateway. Component and health callbacks may import only the leaf `context` helper.

## Adding or changing an implementation

Run `go test ./apps/rlarkadm/... ./apps/rlark/pkg/testutil -short -count=1` and
`make -C apps/rlarkadm lint`. Preserve output summaries, configuration aliases, image selection, failure handling,
and ownership checks during package moves.
