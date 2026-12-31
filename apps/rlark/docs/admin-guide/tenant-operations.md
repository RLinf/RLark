# Tenant Lifecycle Operations

This page covers what a platform operator observes, decides, runs, and recovers from when the tenant system is enabled. For the data model, the identity matrix, the current-tenant resolution order, and the capability table see [Users, tenants, and workload namespaces](../developer-guide/tenancy.md).

In tenant MVP mode, provision a new administrator with an initial password when creating a tenant. The API procedures for suspending and resuming tenants, transferring ownership and reusing accounts below require the full API mode. See [Gateway configuration](../reference/configuration.md).

## Prerequisites

Gateway requires a connection to its application database through `--application-db-config` to initialize the tenant store at startup. The core control-plane database has separate configuration.

| Observation | Operator action |
| --- | --- |
| Managed Gateway exits before listening | Check the application database configuration, connectivity and migration privileges, then restart Gateway |
| Standalone Gateway returns 501 `NOT_CONFIGURED` for tenant writes | Configure the application database and restart Gateway to enable tenant management |
| Tenant requests succeed | Use the console to manage tenants, memberships and allocations in the database |
| A running Gateway returns 503 `SERVICE_UNAVAILABLE` with `details.reason=store_unavailable` for a tenant read | Restore connectivity and retry the request. The same Gateway process resumes service |

For a single-tenant deployment, follow the [tenant resource upgrade procedure](upgrade.md#upgrading-tenant-resources) to prepare the databases, roll out components and verify the existing `user` account’s data. See [External PostgreSQL](../deployment.md#103-external-postgresql) and the [Gateway application database](../reference/configuration.md#gateway-application-database) reference.

## Creating a tenant

1. Sign in at `/admin` with the platform operator account. Open **Tenants** and select **Create tenant**. Enter a name starting with an ASCII letter, up to 31 letters, digits or underscores.
2. Enter the first administrator’s member name and initial password. The username follows the same format as the tenant name. The form identifies invalid fields and counts up to 200 characters for the optional description. First administrators in different tenants may use the same member name. Each gets a separate user ID and password. If the tenant name is already in use, enter a different tenant name. Names differing only in capitalization conflict.
3. Give the first administrator the platform address `/` and their sign-in name, such as `AlexMorgan@RoboticsLab`. Deliver the initial password privately. After signing in, the administrator can add teammates from **Users → Access Control**. See [Using your tenant and account](../user-guide/tenant-accounts.md).

![Tenant list filtered to RoboticsLab with its administrator and status](../images/ui/tenant/tenant-administration-en.png)

![Create tenant dialog with the first administrator and initial password](../images/ui/tenant/tenant-create-en.png)

The newest tenant appears first. Select **Created at** to reverse the order. Search by name, then select the tenant ID in the first column or **Details**. The copy button copies the ID. Check the first administrator and the membership table before assigning resources. In **Allocated nodes**, filter by type or cluster to check the allocation.

![RoboticsLab details with its administrator, member and empty node allocation](../images/ui/tenant/tenant-detail-en.png)

Only the platform operator may create a tenant. The tenant ID is generated server-side as `te-` followed by 16 lowercase hex characters; a client-supplied `id` or `name` is rejected. The reserved ID `default` is never generated.

To create an account in either API mode, supply `ownerUsername` and `initialPassword`. This Bash example uses `jq` and reads the initial password without echoing it. Set `GATEWAY` to the HTTPS endpoint and `ADMIN_TOKEN` to the operator token.

```bash
read -rs -p 'Initial password: ' initial_password
printf '\n'
printf '%s' "$initial_password" | jq -Rs '{
  displayName: "VisionLab",
  ownerUsername: "VisionAdmin",
  initialPassword: .
}' | curl -fsS "$GATEWAY/api/v1/tenants" \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' --data-binary @-
unset initial_password
```

`ownerUsername` is required: the tenant and its first Owner membership are created in one transaction, so a tenant never exists without someone able to administer it. `settings` accepts only the documented keys; an unknown key is refused with 400 `INVALID_ARGUMENT` rather than stored and ignored.

Only in full API mode, omit `initialPassword` to reuse an account. Use its global directory username. If a short name identifies multiple accounts, the request returns a conflict.

Sign in as the first administrator. Confirm that `GET /api/v1/users/me` lists the tenant ID and expected capabilities.

## Granting and revoking access

In MVP mode, use [Access Control](../user-guide/tenant-accounts.md). A role change applies on the next request. A `last_admin` conflict requires another active administrator before you can step down.

The following examples require full API mode and an existing account. Set `TENANT` to the tenant ID and `TOKEN` to a token with membership management access. Read `MEMBER_ID` and `REVISION` from the member list before removal. Membership changes invalidate the local cache. Other replicas can cache memberships for up to two seconds.

```bash
# Grant
curl -sS -X POST "$GATEWAY/api/v1/tenants/$TENANT/members" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"username": "bob", "roles": ["Member"]}'

# Revoke
curl -sS -X DELETE "$GATEWAY/api/v1/tenants/$TENANT/members/$MEMBER_ID" \
  -H "Authorization: Bearer $TOKEN" -H "If-Match: \"$REVISION\""
```

Two refusals are expected and must not be retried blindly:

- 409 `CONFLICT` with `details.reason` `last_owner` — the write would leave the tenant without an active Owner. Add or promote another Owner first, or transfer ownership with `POST /api/v1/tenants/{id}/owner`.
- 409 `CONFLICT` without that reason — the `If-Match` revision is stale. Re-read the member list and reapply the intended change; do not strip the header to force the write, because that discards the concurrent change you did not see.

Gateway checks role capabilities on the server.

## Suspending and resuming a tenant

Only full API mode exposes suspend and resume. During suspension, reads remain available. Gateway returns 403 `TENANT_SUSPENDED` for otherwise authorized workload writes and execution requests, such as submitting a Job or opening a Worker terminal. The same check applies to tenant settings and membership changes such as adding a member.

If you need all changes to stop, coordinate account and allocation changes separately. Members can still change their own username through `PATCH /api/v1/users/me`. Platform operators can still create and release usage bindings. Account rules and allocation checks, including Node occupancy checks, still apply.

```bash
curl -sS -X POST "$GATEWAY/api/v1/tenants/$TENANT/suspend" \
  -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason": "quota review", "suspendPolicy": "LetRunningFinish"}'
```

Gateway records the chosen `suspendPolicy`. The default, `LetRunningFinish`, leaves running work in place. `StopRunning` records the intent to stop further derivation. The stock controller has no tenant gate configured, so inspect and stop running workloads separately when required.

Record the reason in `reason`. Operators can inspect `statusReason` on the tenant.

Resume accepts only a suspended tenant and takes no body:

```bash
curl -sS -X POST "$GATEWAY/api/v1/tenants/$TENANT/resume" -H "Authorization: Bearer $ADMIN_TOKEN"
```

Both routes answer 409 `CONFLICT` with `details.reason` `invalid_transition` when the tenant is not in a status the transition accepts — for example resuming an already active tenant. The transition is validated against the stored status rather than against what the caller last read, so a repeated suspend request cannot silently re-stamp the reason of an already suspended tenant.

There is no tenant deletion endpoint. The `Deleting` and `Deleted` statuses exist in the model and make a tenant unavailable to its members, but no supported API drives that transition; do not plan an offboarding procedure around deletion.

## Allocating infrastructure to a tenant

Which tenant may use a Domain, Node, or Device is a platform decision, so only the platform operator may create or release a usage binding — a tenant Owner cannot allocate capacity to their own tenant.

Open **Cluster Management** and select either a cluster’s node table or **Node Management**. The **Allocation** column shows the assigned tenant. Open its column filter and select **Assigned** or **Unassigned**. Changing this filter clears the node selection and returns to the first page. Reset it to include both allocation states. Use **Assign** or **Release** in the row’s **Actions** column. Select two or more nodes to open the batch action bar below the table. Review the eligible nodes, search active tenants by name or ID, and confirm the assignment. For release, verify each node and its current tenant before confirming. Each result is shown separately. Closing the results clears successful nodes from the selection. Failed or skipped nodes stay selected. A busy node keeps its allocation until its workloads are cleared. In the node detail overview, **Allocation status** shows the current state and, for an assigned node, the tenant name and ID. Use **Release node** or **Assign node** in the same panel.

For API access, use the tenant ID in `TENANT`. Verify the binding with `GET /api/v1/tenants/{id}/usage-bindings`. A `node_in_use` conflict can also indicate a pending Task that reserves the node. Check active Pods and pending Tasks before retrying release. For scheduling reader setup, see [Gateway configuration](../reference/configuration.md).

```bash
curl -sS -X POST "$GATEWAY/api/v1/tenants/$TENANT/usage-bindings" \
  -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{
        "resourceKind": "Node",
        "resourceName": "gpu-node-01",
        "bindingType": "exclusive",
        "allowedOperations": ["use", "schedule"]
      }'
```

Visibility and schedulability are separate decisions. A binding makes the resource visible to the tenant; only a binding that also grants `schedule` lets the tenant place Tasks on it. A Task that targets a resource the tenant may see but not schedule onto is refused at creation with 403 `FORBIDDEN` naming the resource, instead of being admitted and left pending — the failure arrives where the operator can act on it.

`bindingType` `exclusive` reserves the resource for one tenant; `shared` allows several tenants to use it. Releasing a binding is `DELETE /api/v1/tenants/{id}/usage-bindings/{bindingId}`; a repeat answers 404, which means "this binding is gone", not "the release failed". Verify with the binding list rather than by retrying the delete.

Business resources are not bound this way. A Workflow, Job, Task, or Pod is already isolated by its tenant label, so `resourceKind` accepts only `Domain`, `Node`, and `Device`.

## Observing a tenant

Only full API mode exposes the overview and event routes. Both modes support the current account query.

| Endpoint | Use it for | Caveat |
|----------|-----------|--------|
| `GET /api/v1/tenants/{id}/overview` | Aggregated counts for a tenant | Served from a 30-second in-process cache; it is a dashboard figure, not a settlement figure |
| `GET /api/v1/tenants/{id}/events` | Newest tenant audit records, `?limit=` to bound the page | Audit records, distinct from Kubernetes resource events and from logs |
| `GET /api/v1/users/me` | A user's tenants and effective capabilities as the server sees them | The authoritative answer when a user reports a missing tenant or a missing action |

## Troubleshooting

| Symptom | Check | Resolution |
|---------|-------|------------|
| Every tenant request answers 503 `SERVICE_UNAVAILABLE` | Database reachability from Gateway | Restore the database; Gateway recovers without a restart and never falls back to the built-in tenant |
| A user lands on the "no tenant" page | `GET /api/v1/users/me` as that user | Add an Active membership; 403 `TENANT_REQUIRED` means the subject has no tenant at all |
| A user reports a tenant "disappeared" | `GET /api/v1/tenants/{id}` as that user | A 404 with `details.reason` distinguishes `tenant_not_found`, `tenant_unavailable`, and `not_a_member`; all three are 404 by design so that probing cannot enumerate tenants |
| Writes refused with 403 `TENANT_SUSPENDED` | Tenant `status` and `statusReason` | Resume the tenant if the suspension is resolved; reads are expected to keep working |
| A list shows fewer objects than `kubectl` | Caller's current tenant | Lists are narrowed server-side and the envelope `total` matches the narrowed result; compare as the platform operator before suspecting data loss |
| A Job is refused naming a Node the tenant can see | The binding's `allowedOperations` | Add `schedule` to the binding, or target a resource the tenant may schedule onto |

## See also

- [Users, tenants, and workload namespaces](../developer-guide/tenancy.md) — data model, resolution order, capabilities
- [API Conventions](../developer-guide/api-conventions.md) — tenant scoping, error envelope, `If-Match`
- [Production Control Plane](control-plane.md) — control-plane topology and database deployment
- [Operations and Troubleshooting](operations.md) — platform-wide health checks
