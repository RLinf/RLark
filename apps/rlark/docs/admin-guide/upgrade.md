# Cluster Upgrade

RLark supports batch upgrades of data-plane clusters. By creating an upgrade job, you specify the target image and configuration, and the system automatically performs the upgrade on selected clusters with automatic rollback on failure.

This page covers the operator workflow. For the resource model and component boundaries, see [Cluster Upgrade](../architecture.md#34-cluster-upgrade). To upgrade a single Agent by hand instead of through an upgrade job, see [Agent Installation and Upgrade](agent.md#upgrade).

## Upgrading tenant resources

### Before the upgrade

1. Record the management API, namespace and database targets. Back up both the core and Gateway databases, management resources and relevant Secrets. Verify the recovery procedure and retain the data volumes. As the existing `user`, record Job IDs, storage declarations and registry credential names for comparison. Omit passwords and key material.
2. Compare the deployed values with the [Helm example](../examples/control-plane-values.yaml). Set `nodeAllocationDB` for allocation-based scheduling and `tenantNetwork` for automatic tenant domains. Both default to null. For external PostgreSQL or an existing volume, provision separate scheduling reader and domain writer roles in the Gateway database before enabling these features. Grant both CONNECT on the database and USAGE on schema public. See the role grants under control-plane storage and recovery below.
3. Check the platform range and tenant pool against [existing networks](network-security.md). Reserve one free /24 per active tenant, including `default`. Pause affected submissions and writes and follow the shared namespace and volume procedure below.

### Switching components and resuming scheduling

1. Upgrade the Agents in each data cluster first. Verify that both cluster and node Agents are ready. Cluster Agents deliver workloads and credentials. Enable business tenants only once all affected clusters enforce tenant ownership when selecting credentials. For Server storage or bastion changes, also follow the core archive and security rollout procedures on this page.
2. Upgrade Controller Manager, Gateway and then the UI. Gateway initializes tenants, memberships and credentials at startup without a separate migration Job. Keep scheduling paused until Gateway creates the scheduling view and the reader has access. For external PostgreSQL, have the database administrator grant SELECT on the view. Wait for every Gateway replica to become ready before switching the UI.
3. Verify node assignments in the admin console. With tenant networking enabled, check that `dm-default-default` is ready for tenant `default`. Keep domains referenced by existing Jobs and verify connectivity between Workers of a new Job.
4. Sign in to the [user workspace](../user-guide/tenant-accounts.md) as `user@default` with the existing password. Compare Jobs, storage declarations and registry credentials with the inventory. Business objects without a tenant label resolve to `default`. A Job with creator marker `user` maps to the built-in account `u-user`. Jobs without a recorded creator do not automatically grant that account edit rights. Verify SSH public keys separately by personal ownership.
5. Run a small Job to verify image pulls, mounts, data reads and writes, logs and terminal access. Resume scheduling one tenant at a time. If verification fails, keep writes paused and check connection targets, initialization logs and ownership. Rolling back images leaves database changes in place. Reconcile writes since cutover before restoring backups.

### Historical node assignments

On first Gateway startup with the node allocation import, the built-in `default` tenant receives exclusive use and scheduling grants for its historical nodes. Check **Cluster Management → Node Management** for the resulting assignments. Both the Node and its registered Cluster must have existed when the default tenant was created. The Node must have a default or missing tenant label, a globally unique name, and an unambiguous agent namespace in a listed cluster. The import skips deleting objects, nodes with any existing binding, and objects whose timestamps cannot prove they predate the default tenant (including registration in the same second). An eligible node released before the import is included. Nodes released afterwards stay available for manual assignment, and later registrations require an operator allocation. A management API or database failure delays Gateway startup until a retry completes the import.

### Shared namespaces and volumes

Before switching the Agent, inventory the shared-namespace workload roots (including legacy DaemonSets), Pods, Services, Secrets, ConfigMaps, PVCs, their PVs and StorageClasses in each data cluster. Record the management Task UID and tenant, volume retention policy, and a verified backup. Block new scheduling for the affected workloads and stop the old writers while the old Agent is available. Wait for all old Pods to exit. Leave objects with uncertain ownership in place for operator review. After switching, resume one tenant at a time and verify placement, workload status and data. For rollback, stop the new writers, copy back and verify any new writes, and restore the old workload and Agent before reopening scheduling.

For a registry credential in `rlark-system`, Delivery writes a tenant copy first. A Pod still referencing the old pull Secret blocks pruning its copy. Stop old workloads and wait for their Pods to exit before restarting them in the tenant namespace.

For a CSI StorageClass that refers to `kube-system`, Delivery reports `TargetPlacementFailed`. StorageClass parameters and existing PV volume sources are immutable. Keep the original declaration and credential available while migrating. Create a separate tenant storage declaration for the same backend, pause writers, and back up and verify each volume. Recreate claims using the new class in the tenant namespace, restore or reattach the data using the storage provider’s supported procedure, then verify the application’s data, mount, and read/write operation. Keep a verified rollback path. Retire the old declaration only after every consumer has switched. Check all PV references, including released volumes with the Retain policy, before explicitly removing the legacy CSI credential. Delivery keeps that credential until an operator removes it after verification.

The rclone provisioner needs `patch` on PersistentVolumes to reconcile its deletion finalizer. If a released volume remains Terminating and the provisioner reports a forbidden PV patch, apply the catalog RBAC and wait for reconciliation before retiring the CSI credential.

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
password settings block startup and require operator correction. Gateway copies each fixed account's stored application
hash into a missing tenant credential row. Login then uses the tenant credential. Restarts and concurrent initializers
preserve password changes and the existing requirement to change a password. Both the versioned `bcrypt-sha256:`
format, including long passwords, and existing raw bcrypt tenant credentials support login.
Implementation details are in the
[application data package](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/appdata/README.md).

!!! warning "Rollback requires data review"
    Removing the flag or running a Secret-only binary resumes reads from retained Secrets, which are stale after
    database writes. Stop all Gateway replicas and reconcile settings/accounts into the selected authority before
    rollback. Database password hashes are not reversible; retain a secure pre-migration backup or reset account
    passwords explicitly. Reusing old Secrets alone does not preserve post-migration changes.

## WebTerminal rollout

Upgrade all Gateway replicas before publishing the console. For rollback, restore the console first. Use HTTPS/WSS and configure proxies to forward the WebSocket upgrade, query parameters and `Sec-WebSocket-Protocol` without logging its value. See the [Pod terminal handshake](../api/reference.md). Verify that a Worker owner can open a terminal while another tab is signed in to the admin console.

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

**Tenant node allocations** use `node-allocation-db` (`nodeAllocationDB` in Helm) from the [configuration reference](../reference/configuration.md#managed-control-plane-storage). Keep it in upgrade inputs because a deployment can replace manually patched arguments.

1. A fresh installer-owned PostgreSQL instance creates the dedicated login. An existing volume skips bootstrap SQL. Provision the role first with CONNECT on the Gateway database and USAGE on schema public. Gateway grants SELECT on the scheduling view through its initialization connection at each startup. If the role is missing, create it and restart Gateway.
2. For external PostgreSQL, have the administrator provision the same login and connection privileges. Start Gateway to create the view, then have the administrator run `GRANT SELECT ON public.rlark_node_scheduling_v1 TO rlark_node_reader` with the configured role name. Keep base tables private.
3. As the reader in the Gateway database, run `SELECT 1 FROM public.rlark_node_scheduling_v1 LIMIT 1`. An empty result is valid. If Jobs wait with zero Workers, check the Controller Manager argument, read-only mount and view privileges. Reconciliation retries after access is restored. Restart Pods using a changed credential file. Have the administrator revoke obsolete grants when retiring or replacing the reader.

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
When upgrading a Gateway that sends the preview `restoreCreatorId` field, roll out the Gateway that sends only the snapshot preconditions first. The Server strictly decodes restore requests and returns `400` for unknown fields.
See [snapshot and restore contracts](../api/reference.md).

### Core security storage rollout

1. Back up the core database, `rlark-ssh-keys` and the business tenant key Secrets in the management namespace. Pause registration changes. Drain every old Server/bastion replica before enabling business tenant keys. An old SSH listener can authenticate keys without checking their tenant.
2. Start the tenant-aware Server. Existing rows keep their IDs, tenants, comments and registration times. Unscoped rows belong to `default`. If the key table is missing, the Server also imports the old default Secret. It imports business registration Secrets once, using their purpose label, canonical name and matching tenant label. Duplicate or malformed keys, conflicting ownership and read failures roll back the transaction. Correct the source and restart. A successful restart preserves subsequent deletions.
3. After Server initialization succeeds, deploy all Gateways with `--core-security=true`. Verify list and authentication using the intended tenant and SSH registration name before resuming writes. Database-backed deletion uses a stable `sk-...` ID. A database-free Server supports a limited set of security services. Certificate revocation through Gateway requires core storage.
4. Before rolling back, stop SSH listeners and registration writers, back up current registrations and reconcile changes into the intended data source. The schema downgrade requires an empty registry. Restore the pre-upgrade backup after reconciling changes. Route traffic to an unscoped Server only after verifying its data contains default-tenant keys exclusively.

Deleting a bastion key blocks new authentication and new Pod channels on an existing connection. Open streams and injected keys remain. Certificate revocation applies on subsequent authentication checks. Core database outages deny certificate/key authentication;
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
- Batch upgrades support only Kubernetes data planes and a `kubernetes` DeployConfig. Batch upgrades are unavailable for Docker and Raw nodes. The control-plane deployment environment does not expand this support boundary.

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

### Assigning legacy SSH registrations to personal accounts

Stop key writes and drain old bastions. Back up the database and all registration Secrets. Remove Server’s `--ssh-membership-url`, Gateway’s `--ssh-membership-addr` and internal Service port 8091. Start Server first, then roll out Gateway and the UI. Avoid mixed-version writers. For rollback, stop listeners and writers, reconcile new changes and restore the pre-upgrade database, Secrets and deployment configuration.

Compare stable IDs and SHA256 fingerprints per tenant. Bound devices use manager configuration and the full login supplied by the console. Their old aliases are unavailable. Historical authentication times and source IPs remain empty. In the Core list, unbound `managedBy=legacy-unverified` records have no Pod grants. Verify the directory and device inventory independently. Aliases and comments cannot prove ownership. For a database catalog belonging entirely to one verified account, run the [binding script](https://github.com/RLinf/RLark/blob/main/hack/bind-ssh-key-owners.sql) with `psql -X` on the core database. Supply `tenant_id`, `owner_id` and `approved_keys` using `-v`. The JSON array includes every `id`, `alias`, `fingerprint` and optional unique `name`. A mismatch rolls back. For mixed catalogs or Secrets, verify each key and use conditional [Core updates](../api/reference.md), keeping the deny policy until Gateway verifies membership.

Gateway reconciles personal policies at startup, on membership or tenant changes and every 30 seconds. Directory errors trigger an attempt to deny access. During Gateway or write outages Server retains the last applied policy, so revocation may lag. Inspect Gateway synchronization errors and the effective policy in Core. Before reopening traffic verify that owners of selected keys can log in and that unselected devices and ordinary forwarding are denied. For emergency revocation delete the registration and drain open sessions if needed.
