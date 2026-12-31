# Console Access and Navigation

## Signing In

RLark has two login entry points:

| Entry            | URL                        | Purpose                                                       |
| ---------------- | -------------------------- | ------------------------------------------------------------- |
| Platform Console | `http://<host>:5173`       | Job management, Workers, storage, SSH keys                    |
| Admin Console    | `http://<host>:5173/admin` | Cluster onboarding, nodes, certificates, system configuration |

### Login Steps

1. Open the console URL in your browser
2. Enter your username and password
3. Click Login
4. The Gateway issues a JWT access token (8 hours by default), and the browser sends it as a Bearer token on subsequent API requests

Platform administrators (operators) use `/admin` to provision tenants, create network domains and allocate resources. Tenant administrators and ordinary members sign in to the platform console at `/`. Enter `username@tenantname` to select a tenant. The form prefills `user` for compatibility with single-tenant installations. With tenancy enabled, the built-in default member can also use `user@default`. In MVP mode, all other members and tenant administrators enter the full account, even if they belong to only one tenant. Under **Users → Account Management**, copy the sign-in account for the current tenant. The built-in tenant uses the lowercase suffix `@default`. Tenant administrators manage members in their tenant. Both tenant administrators and members can submit Jobs using authorized resources.

If the account request fails, the console keeps your current URL and shows **Refresh**. Retry after connectivity or service recovers. An empty membership list or an explicit tenant requirement opens the no-tenant page.

## Console Navigation

### Platform Console Pages

| Page     | Purpose                                                        |
| -------- | -------------------------------------------------------------- |
| Overview | Dashboard summary of clusters, schedulable workload nodes, robots, and running jobs |
| Clusters | Browse and inspect onboarded data-plane clusters               |
| Nodes    | Filter and inspect node resources, scheduling, and health      |
| Jobs     | Create, monitor, and manage training jobs                      |
| Storage  | Browse storage classes and object storage                      |
| SSH Keys | Manage public SSH keys for Worker access                       |
| Users | [Account Management and Access Control](tenant-accounts.md) |

### Admin Console Pages

Open **Tenants** between **Dashboard** and **Clusters**. The first column contains the tenant ID and its copy button. Select the ID to open tenant details. The second column shows the tenant name.

The **Image Registries** page stores private-registry credentials and selects their distribution scope: store only, selected available clusters, or all available clusters. Only clusters with nodes allocated to the tenant can receive these credentials. Copies are withdrawn asynchronously when a cluster loses its last allocation. Choosing **All available clusters** automatically includes newly allocated clusters. Display names may be duplicated and edited; RLark uses an internal ID to identify each credential. Distribution and deletion are asynchronous. Each selected Kubernetes data plane places credentials in the workload namespace of the registry’s owning tenant (`ns-<tenant ID>` or `ns-default`).

> **Screenshot note:** Screenshots are from an example environment. Resource names and data are illustrative; your environment will differ.

![Console overview](../images/ui/console-overview.png)

### Finding the Right Page

| Question                                       | Go to                              |
| ---------------------------------------------- | ---------------------------------- |
| Is a cluster or node available for scheduling? | Clusters or Nodes page             |
| How to create a training job?                  | Jobs → Create Job                  |
| Which stage is a job stuck at?                 | Job Details → Workers tab          |
| How to find application errors?                | Job Details → Logs tab             |
| How to check resource usage?                   | Nodes page → Node detail           |
| How to open a terminal in a container?         | Job Details → Worker → WebTerminal |
| How to configure private image credentials?    | User Console → Image Registries   |

### Refreshing Console Data

Use **Refresh** to request the latest data without leaving the current page. While the request is in progress, the affected table or dashboard is dimmed, its controls are temporarily disabled, and a centered progress indicator is shown. Existing rows remain visible until the refreshed response arrives. This behavior is used consistently across overview dashboards, clusters and nodes, domains, jobs and Workers, storage and files, SSH keys, image registries, and system configuration.

If the **Access Control** member list fails to load, select **Refresh** beside the error to retry.

### Interface Language

The language switch in the header applies to both Chinese and English. Besides static labels, it also localizes values that the console derives from control-plane state: node status reasons, Addon phases, the CPU core unit, derived node kinds in Worker filters, and list separators. The login page and the WebTerminal page follow the same switch. Values passed through verbatim from the data plane — node labels, operating system and architecture identifiers, and other server-provided strings — are shown as reported and are not translated.

The tenant list, tenant details and member directory display creation times in Beijing time (UTC+8) regardless of the browser’s language or time zone.

### Long Values in Node Tables

In the node detail Worker table, long instance names are truncated with an ellipsis, and in the expanded Pod sub-table the network domain is truncated the same way. Hover over a truncated value to see the full text in a tooltip. This keeps the status column visible without horizontal scrolling. In the business console, the node detail page enables WebTerminal only for the Worker creator. For other users or when the creator is unknown, the button is grayed out and its tooltip explains that only the creator can open WebTerminal.

### Filtering Jobs by Tag

The tag filter in the job list combines the selection the same way the Gateway does: different tag keys are ANDed, and several values of the same key are ORed. A job is listed only when it carries every selected key, and for each of those keys at least one of the selected values. Selecting keys that no single job carries together therefore returns an empty list; this is the filter semantics, not a failed request. The popover states the rule above the columns, and the **All / None** shortcut applies to the values of the key currently in focus, never to the key list.

A key comes into focus when you click its row, and the value column keeps showing that key until you click another one. Hovering does not change the focus, so moving the pointer towards the values never replaces the list. The checkbox in front of a key is a separate control: it selects or clears all values of that key at once.

### Role Count in the Job List

The **Roles** column counts the distinct role names of the Job, the same names the job detail page and the job editor show. It is not derived from `Task.spec.role`, which is only a coarse grouping hint (`Actor`, `Rollout`, `Env`) and collapses several business roles into one value.

### Copy Buttons

Copy buttons report success inline instead of silently succeeding: the icon switches to a check mark for about 1.6 seconds and then returns to the copy icon. The image copy button in the job detail role runtime panel also turns green with a short pulse and changes its tooltip to **Copied**. A button that stays unchanged means the copy did not happen, usually because the browser blocked clipboard access.

Every copy button in the console shares one clipboard path. Browsers expose the async clipboard API only in a secure context (HTTPS or `localhost`), so when the console is served over plain HTTP the copy automatically falls back to a compatible path instead of failing. This covers the SSH key, SSH connect command, Worker SSH command, API example, deployment YAML, and job log copy buttons. Success feedback appears only after the copy actually succeeds.

### Closing Form Dialogs

When changing your password from your own row in **Access Control**, confirm the change in the console dialog. Select **Cancel** or press Escape to return to the completed form.

Dialogs that collect input — creating, cloning, editing, or restart-editing a job, creating or editing a storage class, adding or editing image registry credentials, adding an SSH key, creating a domain, and editing job tags — do not close when you click the dimmed area outside the dialog. Because the console cannot restore discarded input, these dialogs close only through their close button in the upper-right corner or their **Cancel** button; the job, storage class, and image registry dialogs also close with `Esc`.

Confirmation dialogs that collect no input, such as job lifecycle actions, job deletion, the restart mode choice, and cluster lifecycle actions, still close when you click outside them.

### Users

Open **Users** or the profile menu to reach **Account Management** (`/users/account`) and, when available, **Access Control** (`/users/access`). See [Using your tenant and account](tenant-accounts.md) for first sign-in, password resets, member management and Job actions.

New administrators and members enter the workspace on first sign-in with their initial password. An operator-issued temporary reset password opens a dedicated **Change password** form. After confirming the new password, continue in the same tab. Signing in as `username@tenantname` selects that tenant.

### Job creators

For the **Creator** column, search and filtering, see [Managing Jobs](jobs.md).

On another member’s Job details page, **Start** or **Stop**, **Restart**, and **Delete** are disabled and show a not-allowed cursor on hover. A wait cursor means an action is temporarily unavailable while an operation is in progress.

### Image registries

When registry self-service is enabled, open **Image Registries** in the user console to search by name, registry address or username. Members with write access can add, edit or remove credentials shared by their tenant’s Jobs. Leave the password blank when editing to keep it. Operators can filter the catalog by tenant and read details in the admin console. Passwords are never displayed.

In either console, select a credential to see its owning tenant, creator, creation time (UTC+8), and distribution mode. **All available clusters** lists the clusters available to the owning tenant, even when an administrator is viewing all tenants. **Selected clusters** lists the saved targets by name or client ID. **Stored only** has no targets. These lists describe the configured scope. Delivery is asynchronous and the password stays hidden.

To add a credential, enter the name, registry address, username and password. Select **Add Registry** to check the form. Each missing field shows a message and the first one receives focus. Whitespace alone does not count as a value.

When adding or editing a credential, choose **Selected clusters** under **Distribution Scope**. Check one or more clusters in the list below the mode selector. In a tenant workspace, choose clusters with nodes assigned to the current tenant.


## API Equivalent

Supported resource operations are available through the [Gateway API](../api/reference.md). The standalone Gateway defaults to `http://<host>:8080`; an `rlarkadm` deployment uses its configured Service and UI proxy. The API reference is authoritative because not every UI interaction has a one-to-one public endpoint.

## Tenant administration

For tenant creation, administrator accounts and node assignment, see [Tenant lifecycle operations](../admin-guide/tenant-operations.md).

In **Network Domains**, **Storage**, or **Image Registries**, open the tenant filter and search by tenant name or ID. Select **All tenants (read-only)** for a cross-tenant view, or select a tenant before writing.
