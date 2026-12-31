# Tenant identity

## Scope

This package owns the tenant identity that RLark core and the user-platform extension both depend on: the
`default` tenant identifier, the core `Tenant` view, the data-plane namespace resolution contract, and the
Kubernetes metadata helpers that put tenant placement and creator provenance onto managed objects. It
contains no SQL, no HTTP, no reconciliation, and no administration lifecycle: tenant records, status,
members, roles, settings, and usage bindings belong to the
[user-platform extension](../../../rlark-gateway/pkg/tenant/README.md), which owns both their model and
their persistence. The cross-component model is in
[Users, tenants, and workload namespaces](../../docs/developer-guide/tenancy.md).

## Package map

| File | Contents |
| --- | --- |
| `tenant.go` | Identifier and annotation constants, the core `Tenant` view, `Provider`, `StaticProvider`, `DefaultTenant`, `ResolveNamespaceFor`, and the `IDOf` / `SetIdentity` / `Inherit` metadata helpers. |
| `tenant_test.go` | Metadata helper, default-tenant, and static-provider behavior. |

## Interactions and contracts

`Provider` is the only contract a caller needs to read tenants and resolve a data-plane namespace. Core
code consumes it through the interface, so the built-in `StaticProvider` and an extension-supplied
implementation are interchangeable without changing callers. The single core consumer is the agent's Task
pull path; controllers read placement and provenance directly from object metadata with `IDOf`, `Inherit`,
and `SetIdentity`.

A missing tenant is reported with an error that satisfies `errors.Is(err, tenant.ErrNotFound)`, whatever
the implementation; any other error means the provider could not answer and must not be read as an absent
tenant. An empty identifier always resolves to `default`. `ResolveNamespaceFor` holds the namespace
precedence — per-cluster override, then the tenant default namespace, then the workload namespace
derived from the tenant ID (`ns-default` or `ns-<business-tenant-id>`) — so every implementation resolves identically instead of restating the order. `DefaultTenant`
is the single definition of the built-in default view that every provider serves for `default`.

`Tenant` is a deliberately small read view: identity, display name, and namespace placement. Fields that
describe administration state are not part of this type, because a core component must not depend on a
lifecycle that a different component owns.

## Key mechanisms

**Identity is the `rlark.io/tenant-id` label.** `IDOf` reads the label and falls back to `default` for an
object that predates tenant metadata. `SetIdentity` normalizes an empty tenant to `default` before writing,
so every object that passes through it carries an explicit tenant.

**Placement and provenance are recorded separately.** `SetIdentity` writes the tenant label plus the
`rlark.io/created-by` annotation holding the creator identifier passed in by the write path, and the
`rlark.io/created-by-username` annotation holding a readable display snapshot when the caller supplies one.
This package does not resolve an authenticated session into a user record; mapping a login name to a
stable user ID belongs to the layer that owns the request, so what `created-by` holds depends on that
caller. The username snapshot is never the authorization input and is not rewritten when an account is
renamed. `Inherit` copies both the tenant and the original creator from a parent to a derived child, so a
Task created by a Job controller keeps the human author rather than attributing the object to the
controller. When the parent lacks either creator annotation, inheritance removes that annotation from the child.

**Tenant identity is independent of namespace placement.** `DefaultNamespace` and `ClusterNamespaces` are
fields of the record, so one tenant can map to different namespaces per cluster; a one-to-one mapping is a
configuration choice of an upper layer rather than a property of the model.

## Design choices

The core type keeps its original `Name` field and JSON shape. Extensions that need a display name, a
lifecycle status, and settings define their own richer record and adapt it to this view, instead of
pushing administration fields down into the contract that agents import.

## Failure and recovery

`IDOf` reads an object with no tenant label as `default`. This is an in-memory reading only — the helper
never writes the label back — so an object that predates tenant metadata stays visible in a single-tenant
deployment without a migration mutating stored data, and an ambiguous legacy object is never adopted into a
tenant it may not belong to.

`StaticProvider` fails a lookup for any identifier other than `default` instead of inventing a tenant, so a
deployment without persistence cannot appear to serve multiple tenants. The failure is
`tenant.ErrNotFound`, so a caller distinguishes "no such tenant" from "the backend could not answer"
without importing the implementation. Distinguishing an unconfigured backend from a configured but
unreachable one is the responsibility of the layer that owns the connection; this package exposes no
fallback for a store error.

## Dependency direction

This package depends only on the standard library and Kubernetes `metav1`. It imports no persistence or
transport package, so the identity contract stays importable from the control plane, the Gateway, and the
data-plane agents without a cycle, and an extension may depend on it while this package never depends on
the extension.

## Adding or changing an implementation

A new identifier or annotation constant is added here only when core code writes or reads it. A change to
namespace resolution goes into `ResolveNamespaceFor`, which every implementation calls, and must keep an
unknown tenant and an empty identifier behaving as documented. Run `go test ./pkg/tenant/... -count=1`
from `apps/rlark`, and `go test ./pkg/tenant/... -count=1` from `apps/rlark-gateway` when the extension view
changes. Keep `README.zh-CN.md` beside this page consistent with it.
