# Jobs

A Job is the user-facing workload. Choose a template or define Task roles, images, commands, replicas, resource requests, storage, and scheduling requirements. After submission, use the Job detail page to follow state changes and inspect its Workers.

Before submitting, confirm that a compatible cluster and node resource are available. See [Core Concepts](../concepts.md) for the Job–Task–Worker relationship.

## Selecting infrastructure for a tenant

Sign in to the Platform Console with your tenant member account to create or start a Job. When Gateway uses a tenant store, select the workspace that owns the Job. Submit Task templates through a Job or Workflow. Direct Task creation, replacement, and patching return `403` in this mode.

For a named Domain, the Job's tenant must own the Domain or have an unexpired usage binding with the `schedule` operation. The same rule applies to Job templates in Workflows. Gateway checks the effective template on create, replace, and patch, and checks a live Job again on start.

With the tenant store enabled, automatic and explicit placement require a current `schedule` grant for the Job tenant, including `default`. After release, a Node label or historical assignment cannot authorize a restart. Select an allocated Node or ask an administrator to reassign it before starting the Job. Every Node matched by an explicit selector must be authorized. Automatic placement considers only authorized candidates.

## Using the UI

Platform Console → Jobs → Create Job. Enter a display name and define the Worker roles. Job display names and role names are limited to 50 characters. Role names must be unique ignoring case; RLark normalizes them into Kubernetes-safe Task resource names. Job display names may be reused because RLark assigns each Job a separate generated resource ID.

For each role:

1. Select the target cluster. Each option shows the cluster name, type label, and current status in one line.
2. Select a resource specification. For a GPU model, set **GPUs per worker**. Set it to `0` to keep the model's node pool for debugging. Check **Advanced → Device configuration** separately, even when the GPU count is zero.
3. Choose one scheduling mode:
   - **Automatic selection**: enter the desired Worker count. The console validates the total request against available capacity and selects nodes whose controller-written `Schedulable` condition is `True`.
   - **Select nodes**: click eligible nodes or drag across node cards. Each card shows the same availability judgement as the node list: **Available**, **Unavailable**, or **Service degraded**. **Available** and **Service degraded** nodes both have `Schedulable=True` and can be selected by automatic or manual placement; **Service degraded** is diagnostic because `Degraded` does not block placement. Only **Unavailable** nodes (`Schedulable` not `True`) are blocked and hidden by default; enable **Show unavailable nodes** above the grid to display them as non-selectable cards, and hover the availability badge or the alert icon beside the status to see the controller-written `Schedulable` reason, plus the `Degraded` reason for a service-degraded node. Each selected node creates one Worker; click or drag across selected nodes again to remove them. Changing the per-Worker resource request afterwards keeps every selected node that still has enough free capacity and only drops the nodes that no longer fit.
4. Review the shared placement summary, then configure the image, prepare script, environment variables, and storage mounts.

The selected scheduling mode is recorded on the Job object as the annotation
`rlark.io/placement-modes`, a JSON object that maps each role name to `model`
for automatic selection or `manual` for node selection. Both modes write the
same `spec.placement.nodeSelector`, so the annotation is what distinguishes
them. Cloning a Job or editing it before a restart restores the mode from this
annotation. A Job created before the annotation existed falls back to the
earlier inference, which reads a role without a pinned hostname as
automatic-selection mode. The annotation is informational for the console and
is not consumed by the control plane or the agents.

The last step shows a YAML preview of the Job that will be submitted. The preview is serialized against YAML 1.1, the version Kubernetes tooling reads, so it parses back into the same values the form captured and can be copied out and applied unchanged. Multi-line values such as a prepare script or a run command are rendered as literal block scalars, carrying an explicit indentation or chomping indicator (`|2-`, `|`, `|+`) when the value needs one to survive a round trip. A string that YAML 1.1 would otherwise read as another type — for example `true`, `1.0`, `1_000`, `2026-11-23`, or `1:2:3` — is quoted.

Submit the Job, then open Job details to verify the running state and inspect Workers.

After selecting a role, its resource summary shows the GPU or embodied-device model configured on the assigned node and its requested quantity, such as `NVIDIA RTX 4090 · 1 GPU`. If the Worker has not reported its assigned node yet, the console resolves the model from the role's selected hostname candidates.

When a Worker is Pending, hover or focus the information icon beside that Worker's status. RLark reads the related data-plane Pod, Task, or node events and converts recognized Kubernetes events into concise pending reasons in the current UI language. The mapping covers common scheduling, node pressure and availability, image-pull, volume, runtime environment, container-creation, and health-check issues. Unrecognized events use a generic pending label instead of exposing raw runtime messages. Image-pull progress remains separate and shows byte or percentage progress only when the runtime reports it; it is limited to the images this Job declares, so pulls owned by other Tasks on the same node are never shown. The hint reflects only pulls a node still observes: when a node sees no pull activity for 30 minutes — for example because the Pod was scheduled elsewhere or removed — it drops the entry, so the hint disappears instead of accumulating an ever-growing waiting time. Click the information icon to pin the tooltip: it stays open while you move the pointer into it to read or copy the contents, and closes when you click the icon again, click elsewhere, or press `Escape`.

The tooltip reports the current blocking reason rather than a raw event log:

- `Pulling` and `Pulled` are per-container, per-image point-in-time events, and a Worker Pod also pulls platform-injected sidecar/init images. Pull progress for those platform images is filtered out and never shown. Of the remaining pull progress for the Job's own images, only the newest event stays in the current reasons; older ones move to the **Earlier Events** section. If the image pull failed, or a warning event is at least as recent as the newest progress event, every pull-progress event moves there too, so a successful pull can no longer read as "Image pulled" next to a failing Worker.
- kubelet reports both image-pull failures and container start failures as `Failed`. RLark narrows that reason using the event message, so an unusable image reads as "Invalid image name" or "Image pull failed" instead of "Worker startup failed".
- Repeated events are collapsed by reason, keeping the most recent occurrence, and the list is ordered newest first. The **Earlier Events** section keeps superseded entries visible, dimmed and struck through, for troubleshooting.


## Job Types

RLark supports the following job types, each pre-configured with default roles tailored to the workload:

- **Reinforcement Learning** — Designed for distributed RL training workflows. Default roles include Actor, Rollout, Environment, and Learner.
- **Data Collection** — Optimized for collecting training data from embodied agents or sensors. Default roles include Collector and Storage.
- **Evaluation** — Runs evaluation and benchmarking against trained models. Default roles include Evaluator and Monitor.
- **Custom Job** — Full flexibility to define your own roles and topology. No default roles are pre-configured.

Each job type pre-configures a set of default roles. You can add, remove, or customize roles to fit your specific training pipeline. Roles define the worker groups that collaborate during training, and each role can have its own container image, resource requirements, and command.

The selected job type is recorded on the Job object as the label `rlark.io/job-type`, whose value is one of `RL`, `DataCollection`, `Evaluation`, or `Custom`. The UI reads this label to render the job type. Jobs created before this label existed do not carry it; for those, the UI infers an approximate type from `spec.tasks[].role`, which can misreport a custom job as a reinforcement learning job. The label is informational for the console and is not consumed by the control plane or the agents.

For built-in job types the console normalizes each role name into the coarse `spec.tasks[].role` grouping (`Actor`, `Rollout`, or `Env`). For custom jobs the role name you type is written to `spec.tasks[].role` verbatim, because `TaskRole` is not restricted to a closed set of values. The original role name is always available in the `RLARK_TASK_ROLE` container environment variable regardless of job type.

## Worker Configuration

For each worker role, configure the following:

- **Cluster and Node** — Select the target cluster and optionally a specific node. Worker Pod templates include required node affinity that excludes nodes labeled `rlark.io/unschedulable=true`. Use the **Node Selector** to filter nodes by attributes such as:
  - Node type: cloud, edge, or robot
  - GPU model (e.g., A100, H100, RTX 4090)
  - Physical location or zone

- **Container Image** — Specify the container image for this role. You can select one of the 10 most recently used images, with its last-used time and Job usage count, or enter an image tag (for example, `myimage:latest`) or digest (`myimage@sha256:...`). Using a digest is recommended for reproducibility and auditability. For private images, configure credentials under **User Console → Image Registries** and distribute them to the target cluster. RLark matches both normal and init-container images by registry prefix and appends every matching delivered Secret to `imagePullSecrets`; duplicate credentials for the same registry are supported. Check that delivery has finished in the workload tenant’s namespace before submitting a private-image Task.

- **Resource Requests** — Set the CPU, memory, and GPU resources required per worker:
  - CPU: specified in cores (e.g., `4`)
  - Memory: specified in GiB (e.g., `16Gi`)
  - GPU: number of GPUs (e.g., `1`, `2`, `8`)

- **Init Scripts** — Commands that run before the main entrypoint. Useful for environment setup, dependency installation, or data preparation.

- **Storage Mounts** — Attach storage to worker containers. The Job editor can create two types:
  - **hostPath**: Mount a directory from the host node's filesystem. Its data is not deleted by Job lifecycle actions.
  - **PVC** (PersistentVolumeClaim): Mount Kubernetes storage using the selected storage class. The current Web UI writes `ephemeral.volumeClaimTemplate`, so these PVCs are Pod-scoped and are deleted and recreated with their Pods. Imported or older Tasks using `persistentVolumeClaim` and the deprecated PVC maps follow the retained Task-managed compatibility lifecycle instead.

  Jobs submitted through the API may use other Kubernetes-native volume types, such as `emptyDir`, `configMap`, or `secret`. The Job editor cannot create or modify these volumes, but it lists them read-only in the role's mount list and on the Job detail page and preserves their original definitions when you edit or clone the Job. Removing the mount is the only change the editor supports for them.

- **Advanced** — Optional runtime capabilities for the role. Currently supported:
  - **Device configuration** — Check the robots, cameras or other devices requested by this role. See [Request devices for Workers](#request-devices-for-workers).
  - **Shared memory (shm)** — Mount a memory-backed `emptyDir` as `/dev/shm` into every regular container. Specify the size limit (e.g. `512Mi`, `1Gi`) to cap the shared-memory filesystem capacity. The default Kubernetes `/dev/shm` is only 64Mi, which is insufficient for multi-process data loaders (e.g. PyTorch `DataLoader` with `num_workers > 0`), shared-memory object stores (e.g. Ray Object Store), or high-throughput IPC.

    **Resource semantics**: `sizeLimit` is a filesystem capacity cap, not a memory reservation. All regular containers in the same Pod share one volume and capacity limit; different Pods do not share. Actual usage counts against container memory consumption and can trigger OOM. Configure appropriate memory `requests`/`limits` for your containers. This option applies only to Kubernetes workloads.

    **Conflicts**: If `/dev/shm` is already mounted by a non-equivalent mount (e.g. `readOnly: true` or `subPath`), the handler returns a conflict error instead of overwriting. An equivalent mount uses the same volume name, mount path, is writable, and has no sub-path.

> **Screenshot note:** Screenshots are from an example environment. Resource names and data are illustrative; your environment will differ.

![Worker configuration](../images/ui/create-job-worker-configuration.png)

### Request devices for Workers

For a Kubernetes Job, first check that the target nodes have [Embodied Runtime configured](../admin-guide/embodied-runtime.md). Request supported devices by role. You can leave `hostNetwork` off and omit manual init containers.

1. Choose a specification and scheduling mode. **Automatic selection** looks for the same free device resource on enough eligible nodes to cover the Worker count. With **Select nodes**, the console only suggests a device if it is available on every selected node.
2. Expand **Advanced → Device configuration** for the role. Change or remove the suggested device as needed. For GPU-only work, remove any unwanted devices. If there is no suggestion, click **Add device** and choose a resource reported by this cluster. Select each resource only once.
3. Check the free and total counts by node. These counts reflect resource requests and cannot tell you whether the hardware is online. Manually adding a device leaves the candidate pool unchanged. Check that a single node can meet all the requirements of one Worker together.
4. Before submitting, check `resources.requests` and `resources.limits` on the role's `main` container in the YAML preview. Each suggested, added or replaced resource requests one unit per Worker with no quantity to enter. For example, two Workers with `rlinf.io/device-camera` request one unit each, two in total.

**When copying or editing a Job**, review the saved devices and quantities. The console preserves manual edits, including an empty list. If a device is unavailable after switching clusters, replace or remove it. Clearing shared memory settings leaves device requests intact.

**If scheduling stalls**, check Worker events and remaining capacity on the selected nodes. Try other nodes or fewer Workers. If the device list is empty, ask the administrator to check device plugin registration. If an allocated device is unreachable, check its power and network connection. For macvlan initialization, have the administrator verify the Embodied Runtime webhook and host network settings.

## Shared Configuration

Configure settings that apply to all workers in the job:

- **Header Role** — Select one role as the Header role. For Ray workloads, configure this role with exactly one Worker; it coordinates distributed training and its IP address is communicated to all other Workers. Roles whose replica count is greater than 1 are disabled in this selector. If you later raise the replica count of the selected Header role, the console falls back to the first single-Worker role so the wizard stays correctable.

- **Cross-Cluster Network Domain** — Check **Network domain** on the Job detail page before running Ray across clusters. With tenant networking enabled, new and copied Jobs use the current tenant’s ready default network, including for a single role and the built-in `default` tenant. A copy does not inherit a custom network from the source Job. Editing a Job retains its saved network, including for archived Jobs. If the default network is not ready, multi-role Ray Jobs must wait for provisioning before submission. Single-role Jobs can proceed without a network. Confirm the network on the **new** Job before testing Ray connectivity. If the Job shows **Not configured**, ask an administrator to confirm the [tenant default network](../admin-guide/network-security.md), then select **Edit and restart** to apply it. A restart alone keeps the saved configuration. A missing or unauthorized domain can block the edit. Check with the administrator before retrying.

- **SSH Public Keys** — Only personal keys are available. See [SSH keys](ssh-keys.md) for selection rules when creating and copying Jobs. Built-in Ray-on-Kubernetes workloads deliver it through a Task-owned Secret mounted at `/var/run/rlark/ssh/authorized_key` in each worker main container and start an optional `rlark-tools sshd` service. SSH failure does not fail the Task. Other workload implementations do not gain SSH merely by setting this field.

- **Runtime Mode** — **Persistent Task** keeps the Ray cluster running after the Header command succeeds, until the Job is stopped or deleted. **Ephemeral Task** exits automatically when the script finishes and is reclaimed after a retention period, which suits data processing, evaluation scripts, and batch inference.

- **Run Command** — The main training script or entrypoint command, executed on the Header after preparation scripts complete. Select the runtime mode according to whether the Ray cluster should remain available after the command succeeds.

- **TensorBoard** — Enable TensorBoard monitoring for the job. Configure the log directory path and the port on which TensorBoard will be served.

## Inspecting Workers and Pods

### Job Overview

Open the Job Details page from the Jobs list to see a high-level summary:

- **Name** — The user-facing display name. It may be reused; RLark assigns a separate `jo-<16 hexadecimal characters>` resource ID.
- **Type** — The job type (Reinforcement Learning, Data Collection, Evaluation, Custom)
- **Status** — Current state: Pending, Running, Stopping, Stopped, Succeeded, or Failed. `Stopping` is the transitional state while RLark waits for the Job and all child Tasks and Workers to stop.
- **Worker Count** — Total number of workers across all roles
- **Creation Time** — When the job was submitted
- **Header Role** — The role designated as the coordinator

### Worker List

Below the overview, the worker list shows every worker instance with:

- **Instance Name** — Auto-generated name (e.g., `myjob-actor-0`)
- **Role** — The role this worker belongs to
- **Node** — The physical node hosting this worker. A disk reminder appears
  beside the node name when that node has `ResourcePressure=True`, reports
  `status.diskPressure=true`, or has monitored filesystem usage of 90% or more.
  It applies the same rule as the node detail page, so the two pages agree; see
  [Find Compute Resources](clusters-nodes.md).
- **Cluster** — The data-plane cluster that owns the Worker; the node name is a
  link to that node's detail page
- **IP** — The Pod IP address
- **Status** — Per-worker status (Pending, ContainerCreating, Running, Terminated)

Use **Refresh** in the list header to update Task, Pod, placement, IP, and status information without reloading the page.

The Job list refreshes every 10 seconds while the tab is visible. If a request is still running, automatic and manual refreshes share that request. Changing the tag filter starts a new request and discards the old results.

On both the Jobs page and the Worker list, **Refresh** updates only the corresponding data region. While the request is in progress, existing rows stay in place under a dimmed loading mask with a centered spinner, and actions in that region are temporarily disabled. The rest of the page remains available.

Click any worker to see its runtime details, including container status, resource usage, and events.

### Per-Role Configuration

Expand a role section to view the configuration that applies to all workers in that role: image, resource requests, init scripts, and storage mounts.

![Job details - Workers and Pods](../images/ui/job-details-worker-and-pod.png)

## Viewing and Exporting Logs

The **Logs** tab aggregates the main container logs from all workers in the job.

Use the same controls for live Pod logs and WebTerminal in either access mode. Standard access requires the cluster Agent tunnel. If only the node Agent is connected, wait for the cluster Agent to reconnect and click **Refresh**. If both operations fail on one cluster, give the administrator the cluster, Job and Worker names to check [service access](clusters-nodes.md#service-access-for-logs-and-webterminal). Worker events still require the cluster Agent. Historical logs for stopped Jobs depend on the log backend.

### Log Features

- **Default selection and refresh** — The first role is selected by default. Logs refresh only when you click **Refresh**.
- **Aggregated View** — Logs from the selected role or Worker appear in one stream. After a Job stops, only Workers with [indexed logs](../deployment.md) in the selected time range remain available. Select a range that covers the run.
- **Time Range** — Select 15 minutes, 1 hour, 6 hours, 24 hours, 7 days, or a custom interval.
- **Ordering** — Sort log entries in ascending or descending time order.
- **Search** — Search for complete words or phrases; partial-word matching is not performed.
- **Log-backend pagination** — When a log backend is configured, each page contains at most 99 entries and additional pages are retrieved with a cursor.
- **Pod fallback** — If the log backend is disabled or a query fails, RLark reads up to the last 1,000 lines from each Pod. For a running Job, an empty first page without search text also triggers a read from running Workers. Only lines from the selected role, Worker and time range appear in this case. This fallback cannot recover older lines or logs from deleted Pods.

### Exporting Logs

Click **Export** to download the current log view as a CSV file. The CSV contains three columns:

- `worker` — The worker instance name
- `role` — The role of the worker
- `message` — The log message content

![Job logs](../images/ui/first-login-job-logs.png)

## WebTerminal Access

You can open an interactive terminal directly into the main container of any running worker. This is useful for debugging and inspection without needing SSH access.

### Opening a Terminal

The terminal uses the account and tenant of the console tab that opens the Worker. Signing in to the admin console in another tab does not change that identity. If the session expires, sign in again in the user console and reopen **Terminal** from the Worker list.

From the Worker list, click **Terminal** on any running Worker. This opens `/bin/bash` by default in the Worker's main container. The browser establishes a WebSocket to Gateway, which proxies the session through Server to Agent and then execs into the container. The user does not need to log in with SSH.

If the Cluster Agent is reconnecting, WebTerminal waits briefly before opening the shell. If you see close code `1013`, reopen the terminal once the Agent is connected. If an active session drops, open a new session and check the result of your last command before running it again.

### Diagnostic Commands

Once inside the terminal, you can run diagnostic commands to inspect the container environment:

```sh
pwd                     # Check the current working directory
id                      # Verify the user identity
ls -la                  # List files in the working directory
df -h                   # Check disk usage and mount points
cat /proc/mounts        # Inspect all mounted filesystems
env                     # View environment variables
nvidia-smi              # Check GPU status (if GPU is allocated)
```

### File Transfer

On each running Worker, use the key button to copy the SSH command for your account. An available bastion and a match between your personal keys and the Worker’s injected keys enable this action. All your selected devices use the same command, which includes the Worker’s SSH port. See [SSH Keys](ssh-keys.md).

The WebTerminal supports file upload and download:

- **Upload** — Upload files from your local machine to the container's default working directory. File names must match the pattern `[A-Za-z0-9._-]+`.
- **Download** — Enter the path of the file inside the container, then download it to your local machine.

Wait for the upload to finish before typing commands. Changing directories in the shell does not change the upload destination. In Direct mode use an absolute download path, for example `/workspace/output.log`, and keep each file within 16 MiB. A missing file or invalid filename does not close the Direct terminal. Tenant suspension or loss of execution permission ends the session when detected at a periodic check or before a file operation.

## Managing Jobs

With tenant accounts enabled, members can inspect the Jobs and logs in their tenant. Selecting a tenant also scopes log searches, Worker filter values and terminals for users with multiple memberships. Search text is matched literally. Historical log ingestion must index the trusted Job name and tenant ID as `content.job` and `content.tenant` alongside the task, pod and container fields. Records without those fields are excluded from Job queries. Only the original creator can edit, start, stop, restart or delete a Job, or open its Worker WebTerminal. This also applies to tenant owners. A copied Job belongs to the user who submits the copy. Starting a stopped Job checks its current node allocations. An archived Job retains its creator when restored and checks the same placement for the saved revision. An object without a recorded creator cannot be modified through these tenant routes. For default-tenant Jobs created with the original built-in accounts, the stored `admin` and `user` creator IDs identify `u-admin` and `u-user` respectively.

### Lifecycle Actions

In the platform console, tenant members can view or clone Jobs in their tenant. Starting or stopping a Job requires its creator’s account. Check the **Creator** column as shown in [Using your tenant and account](tenant-accounts.md).

After a member changes their username, refresh the Job list. The **Creator** column, search and creator filter use the current username in the Job’s tenant, including for Jobs submitted before the rename. An existing creator selection stays with the same account. If the console cannot find the member or read the member list, it shows the username saved at submission, then the creator ID if no name was saved. Renaming an account does not change Job ownership.

The detail-page action bar supports the full Job lifecycle:

- **Stop** sets a running Job to `Stopping`, deletes its child Task CRs, and waits for their Workers to be cleaned up. It preserves the Job configuration and referenced external PVCs untouched; Pod-scoped ephemeral PVCs are deleted with their Pods.
- **Start** starts a `Stopped` Job with the same configuration. An explicit `persistentVolumeClaim.claimName` continues to reference the same external PVC, while a Pod-scoped ephemeral volume receives a new PVC.
- **Restart** opens a choice: restart immediately with the current configuration, or edit the Job and restart after the updated configuration is saved. The Job controller deletes each old Task, waits for its Agent cleanup finalizer to release after Runtime cleanup, and only after the old Task object is absent creates a same-name Task with a new UID from the current template. Repeated reconciliation or a controller restart resumes from the observed Task deletion state rather than creating overlapping runs. `Succeeded` and `Failed` Jobs therefore recreate their Tasks and Workers, leave referenced external PVCs untouched, and replace Pod-scoped ephemeral PVCs.
- **Delete** opens a danger confirmation that identifies the target Job and warns that the operation cannot be undone before permanently removing it.

Lifecycle actions require confirmation. While an action is in progress, the
other action buttons are disabled; failures are shown in the same action area.
After a successful action, the console returns to the Jobs list and shows a
completion notice.

Deletion is synchronous from the console's perspective: RLark first stops the
Job, waits until all child Tasks and Workers reach a terminal state, deletes the
Job, and then waits until the Job and child Tasks are gone before updating the
list.

Each Jobs table row directly exposes Clone, Restart, and Start/Stop text buttons, while Delete remains in the adjacent more-actions menu. Restart uses the same immediate-restart or edit-and-restart choice as the detail page. Expanded Worker details focus on cluster, role, node, and GPU information without CPU or memory request cards.

### Changing the Configuration of an Ephemeral Task

When you edit a running ephemeral task and save, RLark does not modify the running Workers; it starts a fresh execution from the new configuration. A successful save only means the configuration was recorded. To confirm the new execution actually started, check the detail page and verify the status goes back through `Pending` and new Workers appear.

To deliberately run again with the saved configuration, use **Edit and Restart**, which also applies after success or failure. The earlier result stays visible until the new execution begins. The replacement and cleanup sequence is described under **Lifecycle Operations**.

Always change execution configuration through RLark: editing the underlying Kubernetes Job has no effect and is not corrected automatically. For how this works, see the [Task controller README](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/README.md#batchjob-configuration-replacement).

### Sidecar Requirements for Ephemeral Tasks

Whether an ephemeral task finishes cleanly depends on its declared sidecars stopping once the main script exits. On clusters with native sidecar support this needs no extra work. On older clusters, or when that capability is turned off, the Agent asks auxiliary containers to exit after the main container ends; their images must then accept and handle the exit signal, or the task can stay stuck.

To see which path your cluster takes and how to add signal handling to an auxiliary container, see [Agent sidecar containers mode](../reference/configuration.md#agent-sidecar-containers-mode).

### Head Aliases for Ephemeral Tasks

Ephemeral tasks give the Head a stable alias, `<head-task-name>-0`. Workers connect to the Head through `<head-task-name>-0.rlark-domain`, so they do not depend on a Pod name or domain IP that changes when the Head Pod is recreated.

The alias is only assigned when the task has a domain configured. It resolves inside the domain network, not through Kubernetes Services or CoreDNS; it works only from containers managed by RLark and is not reachable from outside the cluster.

After a Head replacement the alias follows the new Pod, but the switch happens asynchronously: wait until the new Pod has started and network synchronization has completed before connecting, to avoid reaching the old address during the switch.

If a Worker cannot reach the Head through the alias, check in order:

1. The Head shows as running on the task detail page and is not failing or being deleted.
2. The domain's published Pod list on the network page includes this alias.
3. The Worker's `/etc/hosts` contains `<alias>.rlark-domain` pointing to the same domain IP.

The platform generates the alias from the task name. For custom aliases, use hostname-compatible names without commas or whitespace, keep them unique across the domain including real Pod names, and note that custom aliases require a trusted Pod-template author. For how this works, see the [network package README](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/README.md#key-mechanisms).

### Completing and Retaining Ephemeral Tasks

An ephemeral task exits automatically once its script finishes, so it does not hold resources the way a long-running service does. After the task ends, its Pods are retained for **1 hour** by default for inspection and then reclaimed. To keep results longer or shorter, set a retention in seconds on the resource at `carrier.parameters.ttlSecondsAfterFinished`; for example, two hours:

```yaml
carrier:
  type: rlinf.io/kubernetes-batchjob
  version: v1
  parameters:
    completions: 1
    ttlSecondsAfterFinished: 7200
```

Tasks created in the console use the default hour. A custom retention window is currently available only through the resource API; the console does not expose this field.

While resources are retained you can inspect status, logs, and results, and export logs. Once reclaimed, logs must be read from the external storage you wrote them to. Pod-scoped ephemeral PVCs are deleted with the Pods; external PVCs the task mounts are unaffected.

Reclaiming removes only the running instance; the task configuration and reported results are retained. A finished ephemeral task never reruns on its own. To run it again, use **Restart**; **Stop** and **Delete** clean up resources immediately.

Retention starts when the task actually finishes, so a script that never exits is never reclaimed and must be stopped or deleted. Avoid a very short window as well: if the execution environment goes offline before it elapses, the final completion state may not be reported.

### Stop a Running Job

Stopping a Job first changes its displayed state to `Stopping`. RLark deletes all child Task CRs and waits for their Worker Pods to be cleaned up. Job configuration, logs, metadata, hostPath data are preserved, and referenced external PVCs remain outside RLark management. Pod-scoped ephemeral PVCs are removed with their Pods.

The time at which a manually stopped Job enters `Stopped` is recorded and shown in the Jobs table.

When a Node or Cluster Drain stops every Worker of a running Job, the Job transitions to `Stopped` on its own and publishes the `Evicted` condition with `Reason=Evicted` and the bilingual message `所有 Worker 已被驱逐 / All workers were evicted`. The Job returns to `Pending` once the Workers are rescheduled.

### Resume a Stopped Job

Starting a stopped Job recreates the Tasks and Worker Pods from the same configuration. A Task that explicitly references the same existing PVC continues to see its data; RLark does not provision that claim. Pod-scoped ephemeral volumes receive new PVCs. HostPath data remains available.

### Delete a Job

With Job archiving enabled, a stopped Job stays in the list so you can start it again. Choose **Delete** to remove it from the list on the next refresh and prevent a later start. This also works for an already archived Job. If a conflict or service error occurs, refresh and verify the Job before retrying. Worker cleanup may already be in progress.

Deleting a Job cleans up its active workload resources, with these storage exceptions:

- Worker Pods are terminated
- referenced external PVCs are not created or deleted by RLark
- Pod-scoped ephemeral PVCs are deleted with their Worker Pods
- Job metadata and logs may be retained for a configurable retention period

> **Note:** Data stored on hostPath mounts is not deleted when the job is removed. You must manually clean up hostPath directories if needed.

> **Existing PVCs:** RLark does not own PVCs referenced through `persistentVolumeClaim.claimName`. Before deleting one, verify that no workload references it and account for the bound PV's reclaim policy.

### Edit or Clone a Job

- **Edit** — Modify a stopped job's configuration (roles, resources, commands) and resubmit.
- **Clone** — Create a copy of an existing job configuration to use as a template for a new job.

When you clone your own Job, the form preselects the public keys from that Job that are still available. When you clone another member’s Job or the console cannot verify the creator’s ID, the selection starts empty. To use SSH, select your own keys before submitting the copy. Changing the selection leaves the source Job unchanged.

Both actions prefill the editor from the source Job and keep its roles, including custom roles that are not part of the selected job type's default roles. For each role the editor restores the container image, run command, prepare script, environment variables, replica count, CPU, memory and device requests, scheduling mode, and storage mounts; volume types the editor cannot edit keep their original definitions. Changing the job type after prefilling only updates the job type label and leaves the role list untouched: the prefilled roles are configuration you already confirmed, so add any default roles of the new type manually.

The source cluster is not stored on the Job itself. The editor resolves it from each role's node selector, and only does so while the role has no cluster of its own: a cluster you selected explicitly is never overwritten, and when the selector matches nodes in more than one cluster the editor does not guess. If the resolved cluster no longer exists or has stopped scheduling, the editor keeps your previous selection, marks that role as unavailable, and blocks the next step until you choose a cluster again. Nodes that are no longer schedulable (offline, cordoned, delisted, or no longer part of the selected cluster) are deselected and removed from the draft as well, so the submitted Job and the YAML preview never keep a node that cannot host a Worker. In node-selection mode the Worker count follows the remaining nodes. When the removed nodes leave a role without any selected node, the editor blocks the next step and asks you to choose nodes again.

## Preflight Checklist

Before submitting a job, verify the following:

| Item                  | Description                                                                                                                              |
| --------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| Cluster Resources     | The target cluster has sufficient CPU, memory, and GPU capacity for all workers                                                          |
| Node Compatibility    | Nodes matching your selector (type, GPU model, location) are available and schedulable                                                   |
| GPU / Embodied Device | If requesting GPUs or embodied devices (robot, camera), confirm the required models are present on the selected nodes                    |
| Container Image       | The specified image is accessible from the target cluster. If using a private registry, ensure image pull secrets are configured         |
| Storage Paths         | hostPath directories exist on the target nodes and have correct read/write permissions. PVC storage classes are available in the cluster |
| Cross-Cluster Network | If the job spans multiple clusters, the network domain is configured and DomainPeer relationships are established                        |
| SSH Keys              | SSH public keys are valid and correctly formatted                                                                                        |

## API Equivalent

All job management operations can be performed programmatically via the REST API:

```
POST /api/v1/rlinf.io/v1alpha1/jobs
```

This endpoint accepts a `Job` CRD object in the request body. For complete request examples and status query patterns, see [API Examples](../api/examples.md).
