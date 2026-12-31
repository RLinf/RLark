# Users, tenants, and workload namespaces

RLark separates three identities. A **user** is who performs an operation, a
**tenant** is who owns the resulting business resources, and a **namespace** is
where a workload is placed in a data-plane cluster. Keeping them separate is
deliberate: a user belongs to several tenants, a tenant spans several clusters,
and namespace placement is a deployment policy that must be free to change
without rewriting resource ownership.

RLark's core model therefore does not require Tenant and Namespace to be the
same concept. It also does not prevent an upper-layer product from configuring a
one-to-one Tenant-to-Namespace mapping. Keep that mapping in explicit tenant
configuration so it can evolve to cluster-specific or one-to-many placement
without changing ownership semantics.

The vocabulary — Tenant, User, Membership, role, capability, UsageBinding — is
defined in [Tenant, Membership, and Capability](../concepts.md#20-tenant-membership-and-capability).
This page documents the data model and the contracts a developer must satisfy
when touching a tenant-aware code path. The request and error contract is in
[Tenant scope enforcement](api-conventions.md#51-tenant-scope-enforcement).

For local accounts, custom identity providers and subject mapping, see [Integrating a user system](user-system.md).

## Identity matrix

| Identity | Source of truth | Carried on a request by | Decides |
| --- | --- | --- | --- |
| Platform identity (`admin` / `user`) | JWT issued at sign-in, with the platform role rechecked on each request in authoritative mode | `Authorization: Bearer` | Whether the caller may touch control-plane configuration, and whether cross-tenant reads are allowed |
| Current tenant | `tenants` and `tenant_memberships` in PostgreSQL | MVP member session, explicit selection or server fallback | Which tenant owns resources the request creates, and which tenant's roles and capabilities are evaluated |
| Subject | Stable user ID returned by the selected identity provider | Derived from the JWT subject | The stable ID recorded in `rlark.io/created-by` |

The header is advisory input only. Authorization is always decided server-side
against the membership store; a client that sends a tenant it is not a member of
is refused rather than narrowed.

## Data model

The Kubernetes Agent resolves the full stable tenant ID of a management Task or tenant Delivery to `ns-<tenant-id>` in each selected data cluster. For example, `te-0123456789abcdef` maps to `ns-te-0123456789abcdef`. Legacy objects with no tenant label belong to `default` and use `ns-default`. The data-plane `rlark-system` namespace contains RLark components and platform control records.

The Agent creates a namespace on first use. An immutable ConfigMap in the system namespace binds its UID to the tenant's placement. The Agent verifies this record, the tenant label and the namespace ownership annotation before using an existing namespace. A conflict or a terminating namespace blocks placement. Individual Task deletion leaves the namespace and the platform record available for the tenant's other workloads.

Management Tasks, Pod reports, DomainPeers and per-cluster Delivery declarations use the management API's cluster registration scope. The Pod report records the actual data-plane namespace for logs and terminal access. Reports and recovery scans verify the local Pod’s controller chain and UIDs against the Task in the cluster’s management scope. They check the tenant namespace ownership record. During maintenance a Pod in the shared system namespace can still report through a verified workload root carrying the current Task UID. Kubernetes CRD definitions, StorageClasses and PVs are cluster-scoped. See [tenant resource upgrades](../admin-guide/upgrade.md#upgrading-tenant-resources) for the maintenance procedure.

PostgreSQL is the source of truth for tenancy. The management API carries a
projection of it on each business object, so a reader of a Job never needs a
database round trip to learn who owns it.

| Table | Holds | Notable constraints |
| --- | --- | --- |
| `tenants` | ID, display name, description, status, status reason, settings, creator, parent, revision | Status is `Active` or `Suspended`; `revision` backs optimistic concurrency |
| `tenant_memberships` | Tenant, subject, subject type, member name, roles, status, join and expiry times, revision | A user’s member name is unique within the tenant and selects the account for tenant-qualified login. MVP mode preserves the last eligible administrator. Full API mode preserves the last active Owner |
| `users` | Subject ID, username, display name, platform role | The account ID is immutable and the directory username is globally unique |
| `user_credentials` | Password hash, must-change-password flag | Separate from `users` so a credential rotation never rewrites identity |
| `user_tenant_preferences` | Default tenant, last used tenant | Both are hints for resolution, never an authorization input |
| `tenant_quotas` | Per-tenant quota records | Writable only by the platform operator |
| `tenant_events` | Append-only tenant audit trail | Read through `GET /api/v1/tenants/{id}/events` |
| `resource_usage_bindings` | Infrastructure resource allocated to a tenant | A partial unique index admits one `exclusive` binding per resource |

Every migration is written with `IF NOT EXISTS` and every seed row with
`ON CONFLICT DO NOTHING`, so a migration that is replayed after a partial
failure converges instead of aborting.

## ID conventions

An ID is permanent; a display name is not. Never derive identity from a name, a
username, or a label value.

| Kind | Format | Reserved |
| --- | --- | --- |
| Tenant | `te-` + 16 lowercase hex characters | `default` |
| Human user | `u-` + suffix | `u-admin`, `u-user` |
| Service account | `sa-` + suffix | — |
| Membership | `m-` + suffix | — |

`tenant.NewID` generates an ID and `tenant.ValidateID` rejects a malformed one.
Generation collisions are resolved by the store, which retries at most three
times before failing the request; a handler must not implement its own retry.

## Current-tenant resolution

In MVP mode, Gateway binds a member session to the tenant chosen at sign-in. The tenant header, tenant path ID and terminal tenant parameter must agree with that selection. A conflicting selection returns 404. The fallback order below applies to unbound requests.

1. Read active memberships. MVP administrator management reads them directly. Full API mode caches them for up to two seconds with local invalidation on write.
2. If `X-RLark-Tenant` is present, validate its format. A malformed explicit
   selection is `400 INVALID_ARGUMENT` — never a silent fallback.
3. Read the named tenant live from the store. Tenant status is deliberately not
   cached, so a suspension takes effect on the next request.
4. Reject a tenant that is being deleted.
5. Require an Active membership in the named tenant. A platform `admin` may
   select any tenant without one.
6. Only when no header was sent, fall back in this order: the user's default
   tenant, the last tenant used, the only accessible tenant, then the first
   accessible tenant ordered by `(created_at, id)`. A platform `admin` without
   a header stays in a cross-tenant read-only view in which every write must
   name its tenant explicitly.

Steps 3 to 5 all answer `404` with `details.reason` — `tenant_not_found`,
`tenant_unavailable`, or `not_a_member` — so that probing the header cannot
distinguish a tenant that does not exist from one the caller may not use. A
caller with no membership at all is refused with `403 TENANT_REQUIRED`, which is
the signal the console uses to route to the no-tenant page.

Resolution emits `rlark_tenant_membership_cache_total` by result and
`rlark_tenant_resolution_rejections_total` by reason. Both labels are drawn from
a fixed set.

The tenant directory checks the request context and lists readable memberships. Tenant administration uses the path ID and checks permissions for that tenant. An MVP member session also enforces its sign-in tenant.

## Ownership and derivation

Ownership lives in Kubernetes metadata on the business object, so CRD specs and
stored payloads stay compatible:

```yaml
metadata:
  labels:
    rlark.io/tenant-id: te-0123456789abcdef
  annotations:
    rlark.io/created-by: u-9f2c1d
    rlark.io/created-by-username: alice
```

`rlark.io/created-by` records the stable subject ID. The username is an
additional annotation for display only; never authorize against it.

Tenant metadata is inherited through Workflow → Job → Task → Pod and onto the
data-plane workloads created for a Task. StorageClass and image registry
resources also expose their tenant ownership. Tenant-owned CSI and image pull Secrets are delivered to the resolved workload namespace.

The Gateway writes ownership on create and refuses a body that claims a tenant
the caller may not act in. On update it realigns the identity metadata from the
stored object instead of trusting the body, so a client cannot move an object
between tenants by patching a label, and the `created-by` annotations are
protected from being overwritten.

Ownership is inherited down the derivation chain Workflow → Job → Task → Pod and
onto the data-plane workloads created for a Task. A parent without a tenant
label — a resource written before tenancy existed — yields `default` for its
children. That fallback is computed in memory and never written back to the old
record.

## Membership and read scope

A subject may hold a membership in more than one tenant. Membership is recorded
per tenant, so the same subject can own one tenant and be a member of another;
the unique constraint is the pair `(tenant_id, subject_id)`, not the subject
alone. A user belongs to no tenant until a tenant owner or a platform
administrator adds a membership.

With the application database enabled, the selected workspace scopes both workload reads and writes. A member of another workspace must select it before accessing its workloads. The directory can list several memberships. In MVP mode, `GET /api/v1/users/me` reports the membership bound to the session. A platform operator has no member entries in that response.

## Isolation floor

Use the [Gateway scope rules](api-conventions.md#51-tenant-scope-enforcement) for resource checks, including shared Nodes and Domains. Verify that a named workload outside the selected scope returns 404, that out-of-scope list filters fail and that a platform operator cannot mutate or execute tenant workloads. The `default` fallback applies to unlabeled resources. A member without an available workspace receives `TENANT_REQUIRED`.

## Lifecycle

A tenant is `Active` or `Suspended`. `tenant.TransitionStatus` names the allowed
source states explicitly, so an unexpected current state fails loudly instead of
being coerced.

Suspension persists until the tenant resumes. Reads remain available. Test that
authorized workload writes and execution requests return `403 TENANT_SUSPENDED`.
Check account and allocation routes separately. A member can still change their
own username, and platform operators can still create and release usage bindings,
subject to the usual checks. See [Tenant lifecycle operations](../admin-guide/tenant-operations.md).

The suspension policy describes how controllers handle work already in progress.

| `suspendPolicy` | Effect |
| --- | --- |
| `LetRunningFinish` | Running work continues |
| `StopRunning` | Gateway records the switch; where a `tenant.WorkloadGate` is injected, the controller also stops further derivation and records a `TenantSuspended` condition on the affected Workflow |

The second row is split across two processes on purpose. Gateway owns the tenant
record and therefore the decision, but it does not derive Jobs. The core
controller exposes a narrow interface instead of reading the tenant store:

```go
// apps/rlark/pkg/tenant
type WorkloadGate interface {
	StopNewWorkloads(ctx context.Context, tenantID string) (bool, error)
}
```

The core binary does not configure this gate today: the controller manager
registers its Workflow reconciler with a nil `WorkloadGate`. A nil gate blocks
nothing, and neither does a gate that returns an error — a tenant-store outage
must not freeze every Workflow. Only a positive answer stops derivation. So on a
stock deployment `StopRunning` changes what the tenant console records; it does
not stop Jobs until whatever owns tenant administration injects a gate that
consults the store.

Resuming replays derivation idempotently: the controller reconciles from current
state, so an object already created is not created again. The condition is
withdrawn rather than set to `False`, so "no longer gated" stays distinguishable
from "gate evaluated and failed".

Gateway rejects unknown keys in `settings`. It validates and stores `defaultRuntime`,
`defaultLabels`, `defaultImageRegistryID` and `terminalStateRetentionDays` without
applying defaults or scheduling cleanup.

| Key | Accepted value | Behavior |
| --- | --- | --- |
| `defaultDomain` | String | Gateway checks this value for [Job network selection](../api/reference.md). Direct Task templates do not inherit it |
| `defaultRuntime` | String | No automatic runtime selection |
| `defaultLabels` | Map of strings to strings | No labels added to new resources |
| `defaultImageRegistryID` | String | No automatic registry selection |
| `terminalStateRetentionDays` | Positive integer | No retention or deletion policy for terminal records |
| `suspendPolicy` | `LetRunningFinish` or `StopRunning` | Records the suspension policy described above |

## Tenant store prerequisites for testing

Run Gateway end-to-end tests against a dedicated PostgreSQL application database using a signed-in client. Verify that managed startup without an application database fails before the HTTP listener opens. In standalone single-tenant mode, verify that tenant writes return 501. To exercise recovery, disconnect a running Gateway from its database, check that tenant reads return 503 with `store_unavailable`, then restore connectivity and read the same tenant using the existing session. See [Tenant lifecycle operations](../admin-guide/tenant-operations.md) for deployment prerequisites.

## Adding or changing a tenant-aware path

- Decide authorization with `tenant.Allows` against a capability. Do not compare
  role strings in a handler, and do not add a role-specific branch to the UI.
- Take the current tenant from the resolved request context. Do not read the
  header, and do not hardcode `default`.
- Write ownership through the shared create and update helpers so the stable
  subject ID and the `created-by` annotations stay consistent.
- Guard a mutation with `If-Match` on the resource revision and map a mismatch
  to `409 CONFLICT`.
- Add a failure-path test. Isolation is covered where the handlers live:
  `apps/rlark-gateway/pkg/httpapi/tenant_scope_test.go` exercises scope
  resolution, cross-tenant list filtering, foreign-object refusal, and the
  legacy unlabeled-object fallback; `apps/rlark-gateway/pkg/httpapi/tenant_admin_test.go`
  covers tenant creation, membership changes, the last-owner rule, suspension,
  and the not-configured answer. A new tenant-scoped entry point belongs in one
  of them. Run `make test-go` and, for the store and migration paths, `make
  test-tenancy`.

## User system SPI

See [Integrating a user system](user-system.md) for setup and legacy adapters.
The `access.UserSystemProvider` contract is defined as follows.

```go
type UserSystemProvider interface {
	ResolveIdentity(ctx context.Context, creds AuthCredential) (*User, error)
	GetUser(ctx context.Context, subjectID string) (*User, error)
	ListUsers(ctx context.Context) ([]User, error)
}
```

`ResolveIdentity` authenticates credentials and `ListUsers` provides the directory listing.
In authoritative mode, each protected request calls `GetUser` to verify the stable subject ID
and platform role in the JWT. Usernames may change. Legacy name-only tokens require a new sign-in.
A provider can mark an account with `User.Disabled = true` or return `access.ErrInvalidCredentials`
for a missing or disabled account. Invalid identities, ID mismatches and role changes return `401`.
A directory outage returns `503`. The next request retries the directory without a local account fallback.

A configured tenant store owns membership, tenant roles and tenant lifecycle.
`GET /api/v1/users/me` lists active memberships within the scope bound at sign-in.

`AuthCredential` keeps the identification fields separate:

```go
type AuthCredential struct {
	Type     string
	Username string
	Password string
	Token    string
}
```

A local provider may also implement `AuthenticateInTenant(ctx, username, qualifier, password)` to select an account within a tenant before verifying the password. The adapter preserves this optional method and its canonical tenant ID result across both read-only and account-management providers.

`CredentialTypePassword` is the type the built-in providers resolve. A plugin
may define further types and read `Token` for them. An unsupported type must be
reported as `ErrInvalidCredentials`.

At sign-in, return an error matching `access.ErrInvalidCredentials` for rejected credentials
(`401`). Other directory errors return `503`.
