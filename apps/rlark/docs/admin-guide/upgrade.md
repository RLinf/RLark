# Cluster Upgrade

RLark supports batch upgrades of data-plane clusters. By creating an upgrade job, you specify the target image and configuration, and the system automatically performs the upgrade on selected clusters with automatic rollback on failure.

This page covers the operator workflow. For the resource model and component boundaries, see [Cluster Upgrade](../architecture.md#34-cluster-upgrade). To upgrade a single Agent by hand instead of through an upgrade job, see [Agent Installation and Upgrade](agent.md#upgrade).

## Gateway application data migration

The application database stores Gateway system settings and default login accounts, not Job/Task/Node/
Workflow snapshots, SSH public keys, certificate revocations, registry credentials, or StorageClass declarations.
Connection fields and supported modes are listed in the [configuration reference](../reference/configuration.md#gateway-application-database).

1. Back up `rlark-system-config`, `rlark-ui-auth`, and any existing application database securely. These copies
   contain credentials; do not print them into logs. Provision a Gateway database/account and mount its connection
   file with restricted access. Existing core databases and `--db-config` remain unchanged.
2. Stop all Gateway replicas and prevent application-setting/password edits through other tools. Do not run
   Secret-backed and database-backed replicas simultaneously: they would read different authorities. Deploy all
   replicas with the same `--application-db-config` and management API endpoint/namespace.
3. When its settings table is absent, Gateway startup imports only known fields from the `ssh`, `log`, and `deployment` JSON categories.
   Unknown fields remain in the unmodified source Secret but are not imported or guaranteed to survive category updates;
   existing database rows are not cleaned up at startup. Flat `sshJumpHost`/`sshJumpPort` keys fill only an absent `ssh` category. A missing settings Secret becomes
   empty settings. The `rlark-ui-auth` Secret must contain nonempty `admin-password` and `user-password`; existing
   usernames, roles, default tenant, and password trimming semantics are preserved, including long passwords.
   JWT signing keys remain in the Secret and are not rotated by this import.
4. Managed serving starts only after initialization succeeds. Verify both accounts can log in and system settings
   and historical log configuration match the expected values. Failed import rolls back; fix the source or
   connection problem and rerun initialization. Malformed recognized JSON or field types, unsupported Secret types, and
   invalid password hashes require operator correction rather than automatic data replacement.

Initialization is transactional and serialized across replicas. An existing settings table is used unchanged and
do not reread old application data, except the separately loaded JWT signing key. Original Secrets are retained;
database-backed writes do not update them. Settings and login database outages return `503`, not Secret fallback.
Historical log requests that cannot read log configuration also return `503`; an actual backend-query failure
retains the documented Pod-log fallback. Even an empty existing table skips import; missing or malformed fixed-account
password settings block startup/login and require operator correction, not automatic Secret merging.
Implementation details are in the
[application data package](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/appdata/README.md).

!!! warning "Rollback requires data review"
    Removing the flag or running a Secret-only binary resumes reads from retained Secrets, which are stale after
    database writes. Stop all Gateway replicas and reconcile settings/accounts into the selected authority before
    rollback. Database password hashes are not reversible; retain a secure pre-migration backup or reset account
    passwords explicitly. Reusing old Secrets alone does not preserve post-migration changes.

## Create an Upgrade Job

### Control-plane storage deployment and recovery

Formal control-plane deployment uses independent core/Gateway PostgreSQL databases and four distinct application
accounts: two schema owners for initialization and two DML-only serving accounts. Configuration and defaults are in
[managed control-plane storage](../reference/configuration.md#managed-control-plane-storage). A shared PostgreSQL
instance is supported; authorization policy redesign and PostgreSQL replication management are outside this scope.

Deployment provides database connections and starts services; no separate storage migration command or Job is required.
Server and Gateway initialize their own databases before serving:

| Existing deployment | Startup behavior |
| --- | --- |
| No database | Core and Gateway initialize separate databases and import their own legacy Secret data if present |
| Existing database | The existing database remains the core database; Gateway initializes a separate application database and imports legacy settings/accounts |
| Already initialized | Persisted data is used; legacy imports are not repeated |

Gateway uses a Recreate rollout so its old Pods stop before replacement Pods start; this does not cover the
preceding Server authority switch. During the storage switch, operators must ensure no legacy-store writes
occur or explicitly accept losing changes made during that window. The old Gateway process need not be fully
stopped under this constraint; deployment tools do not verify write quiescence. After import, the database is
authoritative and subsequent Secret changes are not merged. Lost changes can include key deletion/revocation,
password updates and settings edits; repeat and verify required changes through the new services after rollout.
Missing legacy data produces fresh state; read failures or conflicting
data fail startup and can be retried after correction. Successful phases persist across retries.

Keep existing core endpoint/database names. External PostgreSQL must have available databases and owner/runtime grants;
installer bootstrap only provisions fresh data directories. Owner accounts need permission on existing objects, and
runtime accounts need DML/sequence grants and matching owner default grants. Database provisioning is not data copying.
Take the usual backup before deploying over persistent data. Check service readiness, retained history and account login.

Helm's KCP management-API bootstrap still uses a post-install hook. Fresh KCP installs cannot use `--wait`/`--atomic`
because services require that hook's kubeconfig. Kubernetes management mode has no storage-hook readiness dependency.

Database outage makes configured `/readyz` probes fail; liveness does not force restart and retained Secrets are not a
fallback. Recover database connectivity/credentials first. Runtime accounts lack DDL: missing migration state requires
restarting the owning service with valid initialization credentials, not elevating runtime accounts. Rotating credentials requires changing
PostgreSQL roles and the matching Secret; generated connection files use `subPath`, so roll out serving Pods afterward.

Rollback changes application images, not database history, imported authority or account hashes.
Use only binaries compatible with the persisted schema and managed-storage contract. A downgrade to Secret-only behavior
requires a maintenance window and explicit data reconciliation; retained Secrets alone are stale. Restore a database backup
only with coordinated writers stopped and an explicit review of data written since that backup. Do not delete key,
snapshot, revocation or application setting rows merely to make an upgrade pass.

### Core archive and restoration rollout

Back up the core database, start the database-configured Server and verify synchronous Job restoration.
Existing snapshot/history tables remain in place. Configure Gateway `--core-archive=true` and a
reachable admin-mTLS Server. Legacy nonempty Gateway `--db-config` selects the same service without reading
the file; Gateway `--enable-secret-backend` is rejected. No new history is manufactured from old observations.
Keep application-database configuration separate. Core database outages report unavailable, not an active-only
list. Archived starts return the created Job directly. After an uncertain response, inspect the active target
before retrying; no restore worker or operation record is maintained.
See [snapshot and restore contracts](../api/reference.md).

### Core security storage rollout

Securely back up the core database and `rlark-ssh-keys`. An existing `ssh_user_keys` table is used unchanged,
without reading or merging Secret data. Only a missing table is created and populated from the legacy Secret
in one transaction. Duplicate key content or malformed data rolls back creation; correct the source and restart.
Do not edit the legacy Secret during this import. Successful restarts do not reload it, even if the table is empty.

Deploy all Gateways with `--core-security=true` only after Server initialization succeeds. The updated UI uses
stable `sk-...` IDs; the core-backed API requires stable IDs for deletion and does not accept numeric indices.
Legacy Secret writes follow the maintenance-window constraint above. Rolling back requires reviewing database changes and
reconciling them into the chosen authority. Database-free Server and Secret-backed Gateway remain compatibility
modes, not equivalent durable security services. Gateway revocation forwards to Server and requires core storage.

Deleting a bastion key or revoking a certificate affects subsequent authentication checks, not existing
connections or workload-injected authorized keys. Core database outages deny certificate/key authentication;
HTTP credential checks report `503` and SSH authentication fails. Restore database service to recover.
See the [security package](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/security/README.md).

Navigate to **Admin Console → Cluster Upgrades** and click **Create Upgrade Job**.

### Basic Configuration

| Field | Description | Required |
|-------|-------------|----------|
| Description | Purpose of this upgrade, for easy identification | No |
| Upgrade Image | rlarkadm image containing the upgrade worker, e.g. `registry/rlarkadm:v0.0.10` | Yes |
| Target Clusters | Select clusters to upgrade, supports multiple selection | Yes |

Upgrade Jobs use the supplied image reference unchanged and explicitly run `/usr/local/bin/rlark-upgrade`.
Use the `rlarkadm` image only after the running cluster Agent creates Jobs with that explicit command.
Existing dedicated worker images remain usable if they contain that executable; running Jobs are not rewritten.

#### Migrating an Agent that relies on the image entrypoint

Older Agents create upgrade Jobs without a `command` and rely on the image entrypoint.
Do not submit the unified `rlarkadm` image to those Agents: its default entrypoint runs the administration
CLI, not the worker, and a successful CLI exit can be mistaken for a successful upgrade.

1. Keep an existing dedicated worker image whose default entrypoint runs `/usr/local/bin/rlark-upgrade`.
2. Use that worker with a complete DeployConfig whose `agent-image` selects the new core image, or
   [roll out the Agent manually](agent.md#upgrade). Keep the worker image and Agent image distinct.
3. Verify both Agent workloads have rolled out. Inspect a Job created by the updated cluster Agent and
   confirm `spec.template.spec.containers[0].command` is `["/usr/local/bin/rlark-upgrade"]` before relying
   on the unified image. A Job created before the rollout remains unchanged and is not evidence of the new behavior.
4. Use the unified `rlarkadm` image for subsequent upgrades. After an Agent rollback to an older version,
   use the dedicated worker again until the explicit-command capability is restored.

The worker uses in-cluster credentials. Ordinary Docker execution with only a mounted kubeconfig is
not supported; see the [executor contract](https://github.com/RLinf/RLark/blob/main/apps/rlarkadm/pkg/upgradeexecutor/README.md).

### Advanced Configuration

| Field | Description | Default |
|-------|-------------|---------|
| Concurrency | Number of clusters to upgrade simultaneously | 1 |
| Failure Tolerate | Fraction of clusters allowed to fail (0-1) before aborting | 0 |
| Timeout (seconds) | Timeout per cluster upgrade | 600 |
| Auto Rollback on Failure | Whether to automatically rollback to the previous version on failure | Enabled |

### Deploy Config

This is the `rlarkadm` **DeployConfig** contract, not the Agent startup file (`version: v1` + `options`). Upgrade regenerates the separate cluster Deployment and node DaemonSet from DeployConfig and restarts their processes; it does not reload Agent startup files, preserve custom embedded topology, or implement `node-startup=managed`. Manually added arguments or configuration-file mounts are not preserved by generated workload replacement. Keep custom startup-file/embedded deployments under their own rollout procedure. See [Agent startup configuration](../reference/configuration.md#agent-startup-file-and-validation).

To modify the agent image or other deployment configurations, fill in the complete YAML in **Deploy Config**.

You can think of the upgrade process as analogous to a Helm Chart deployment:
- The **Upgrade Image** (rlarkadm, containing rlark-upgrade) is equivalent to the Chart package
- The **Deploy Config** is equivalent to `values.yaml` for customizing deployment parameters

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://rlark-server.rlark-system.svc:8443
kubernetes:
  agent-image: registry/rlark:v0.0.67
  image: registry/rlark:v0.0.67
  image-pull-policy: Always
```

**Notes**:
- Must be a **complete configuration** including `apiVersion`, `kind`, `plane`, and other required fields
- `control-plane-address` is required
- `cert` fields are not required (certificates already exist in the cluster during upgrade)
- Leave empty if no configuration changes are needed (uses current configuration)
- Batch upgrades support only Kubernetes data planes and a `kubernetes` DeployConfig. Docker/Raw workload runtimes and upgrade drivers are not implemented. The control-plane deployment environment does not expand this support boundary.

## View Upgrade Jobs

### Job List

The job list is sorted by creation time (newest first) and displays:

- **Name**: Auto-generated unique ID (e.g. `up-xxxxx`)
- **Phase**:
  - **Pending**: Job created, not yet started
  - **Upgrading**: Currently upgrading
  - **Succeeded**: All clusters upgraded successfully
  - **Rolled Back**: Some clusters failed but were rolled back successfully
  - **Failed**: Some clusters failed and could not be rolled back
- **Progress**: Shows succeeded/failed/rolled-back cluster counts, e.g. `2/4 (1 failed, 1 rolled back)`
- **Created**: Job creation time

### Filter and Search

- **Phase Filter**: Click the filter button in the Phase column to show jobs with specific phases
- **Search**: Search by job name or description

### Job Detail

Click a job name to enter the detail page:

- **Progress**: Bar chart showing cluster status distribution
- **Job Info**: Description, upgrade image, target clusters, concurrency, timeout, auto-rollback setting
- **Deploy Config**: Configuration content for this upgrade
- **Cluster Details**: Status, completion time, and details for each cluster

## Job Status Reference

### ClusterUpgradeJob (per-cluster execution status)

| Status | Description |
|--------|-------------|
| Pending | Waiting to execute |
| Upgrading | Currently upgrading |
| Succeeded | Upgrade succeeded |
| RolledBack | Upgrade failed but rollback succeeded |
| Failed | Upgrade failed and rollback failed (or rollback not enabled) |

### UpgradeJob (overall job status)

| Status | Description |
|--------|-------------|
| Pending | Waiting to execute |
| Upgrading | Some clusters are upgrading, or some completed but others are not yet created (concurrency limit) |
| Succeeded | All clusters upgraded successfully |
| RollingBack | All clusters completed; some failed but were rolled back successfully |
| Failed | All clusters completed; some failed and could not be rolled back; or failure tolerance exceeded |

**Status priority**:
1. Any cluster upgrading → **Upgrading** (even if some have failed)
2. All completed → **Succeeded** / **RollingBack** / **Failed** based on results
3. Not all created (concurrency limit) but some completed → **Upgrading**

See the cluster details in the detail page for per-cluster status.

## Copy and Create

To quickly create a new job based on a previous one:

1. Click **Copy & Create** in the job list or detail page
2. The form is pre-filled with the previous job's configuration
3. Modify the required fields and submit

## Delete a Job

Only completed jobs (not Upgrading/RollingBack) can be deleted:

1. Click the **Delete** button in the job row
2. Confirm the deletion

**Note**: Deleting a job will not rollback completed upgrades.

## Automatic Rollback

When **Auto Rollback on Failure** is enabled and a recorded rollback configuration is available, a cluster that fails during upgrade or verification is restored in place using that configuration; the cluster then reports **Rolled Back**. Initialization/configuration failures exit before automatic rollback. If the restore itself fails, the cluster reports **Failed** and needs manual recovery. With the option disabled, a failing cluster reports **Failed** and may be left on a partially upgraded version.

Operational consequences:

- Rollback runs inside the upgrade workload, not as a separate job you can trigger or cancel from the console.
- The recorded state only advances after a confirmed success, so repeated failed attempts always roll back to the same known-good version.
- Clusters that have never completed an upgrade job have no recorded state to restore; upgrade a non-critical cluster first.
- If the rollback configuration cannot be loaded, the worker falls back to the requested configuration;
  a rolled-back result then does not prove restoration to the prior version. Check worker logs and
  the actual deployed images/configuration before accepting recovery.

See the [rlark-upgrade package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlarkadm/pkg/upgradeexecutor/README.md) for why rollback is performed this way.

## FAQ

### Q: Upgrade failed, how to check the reason?

Enter the job detail page and check the **Message** field for failed clusters in **Cluster Details**. You can also check the upgrade Pod logs:

```bash
kubectl logs -n rlark-system <upgrade-pod-name>
```

### Q: Can I cancel an in-progress upgrade?

Cancellation is not currently supported. You can delete the UpgradeJob, but already started upgrades will continue to execute.

### Q: Will rollback restore the configuration?

Rollback uses the configuration recorded from the last successful upgrade, including images and deployment configuration.

### Q: How to change the control plane address?

Fill in the new address in **Deploy Config**:

```yaml
control-plane-address: https://new-server:8443
```

### Q: What if multiple clusters fail simultaneously?

Each cluster executes upgrade and rollback independently. Failed clusters will decide whether to rollback based on configuration. Check the detail page for specific status of each cluster.
