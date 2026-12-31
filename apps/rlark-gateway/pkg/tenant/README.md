# Tenant domain model

## Scope

This package owns the business tenant domain of the user-platform extension: the tenant record with its
lifecycle status, status reason, settings document, and revision; the built-in role-to-capability mapping;
the membership, user, preference, usage-binding, and event value types; business identifier formats; and the
store interfaces that persistence implements. It also adapts a store to the read-only provider contract the
core defines.

It contains no SQL, no HTTP, and no transaction handling; persistence lives behind the store interfaces. The
core identity contract this package targets is
[apps/rlark/pkg/tenant](../../../rlark/pkg/tenant/README.md); the dependency direction is extension to core
and never the reverse.

The package is delivered in-process with the Gateway: it is a Go package with constructors and explicit
wiring, holds no background goroutines, and starts no work at package initialization. It does not import
Gateway internals, so a different host could inject the same stores.

## Package map

| File | Contents |
| --- | --- |
| `tenant.go` | The business `Tenant` record, display-name validation, and the `CoreView` projection onto the core view. |
| `id.go` | Business identifier prefixes, reserved subject identifiers, generation, and validation. |
| `roles.go` | Capability enumeration, built-in roles, and the single role-to-capability mapping with `Allows` and `CapabilitiesOf`. |
| `status.go` | Lifecycle statuses and allowed transitions, plus the settings document and its whitelist validation. |
| `store.go` | Sentinel errors, value types, listing options, and the store interfaces split by responsibility. |
| `provider.go` | `StoreProvider`, which implements the core provider contract on top of a `TenantStore`. |

## Interactions and contracts

The store interfaces are deliberately narrow and split by responsibility — tenant entities, memberships,
usage bindings, preferences, events, user directory, and credentials — so a consumer injects only what it
needs and a single persistent type may implement all of them. Sentinel errors (`ErrNotFound`, `ErrConflict`,
`ErrLastOwner`, `ErrInvalidTransition`, `ErrInvalidArgument`) are comparable with `errors.Is`, which lets a
transport layer map a domain failure to a response code without matching strings.

`StoreProvider` is the bridge to the control plane. It reads through `TenantStore` and projects every record
onto the core view with `CoreView`, so the control plane and the data-plane agents never observe
administration fields. A missing tenant is reported as the core `tenant.ErrNotFound`, which keeps the error
detectable for callers that never import this package, and namespace resolution delegates to the core
`ResolveNamespaceFor` so both implementations share one lookup order.

Invariants the stores must uphold, enforced by the implementation rather than by callers:

- Tenant creation writes the tenant and its first `TenantOwner` membership in one transaction.
- Removing or demoting the last active owner fails with `ErrLastOwner`.
- A tenant update is a read-modify-write under a row lock with an optional revision precondition; a mismatch
  fails with `ErrConflict` and never overwrites a concurrent writer.
- Status changes only move along the declared transition table and record an event in the same transaction.
- At most one exclusive usage binding exists per resource, and `(resource, tenant)` pairs are unique.

## Key mechanisms

**Identity is server-generated and validated on read.** Business identifiers are a prefix plus sixteen
lowercase hexadecimal characters from `crypto/rand`; a caller never supplies one. `ValidateID` accepts only
the reserved identifiers registered for a prefix or a correctly formed generated value, so an identifier
arriving from a request is rejected rather than trusted.

**Roles are code, not rows.** The capability set of each built-in role is a single table in this package.
Handlers ask `Allows` for a capability and never compare role strings, so a new capability forces an explicit
mapping decision in one place.

**Settings are a whitelist, not a free-form document.** Every key is validated at write time and an unknown
key is rejected with `ErrInvalidArgument` instead of being stored and ignored, so a typo cannot silently
disable a setting. A value also has to be usable: `terminalStateRetentionDays` is a positive integer, since
zero and negative retention would describe a policy the controller cannot act on.

**The lifecycle is an explicit transition table.** Each target status declares its legal predecessors;
validation rejects an illegal move rather than clamping it. `Deleting` and `Deleted` cannot be reverted.

## Design choices

The business record is a separate type from the core view instead of an extension of it. A tenant in this
package carries administration state that core code must not depend on; keeping two types makes that
boundary a compile-time fact and lets `CoreView` state exactly which fields cross it.

The default tenant stays readable through `StoreProvider` even when the store holds no row for it. Callers
that predate tenancy send no identifier, and the control plane must keep serving them; the built-in view is
returned only for `default` after a not-found answer, never for a store failure, so a persistence outage
cannot masquerade as a platform with a single tenant.

Store interfaces are declared here rather than next to their implementation. The domain must not depend on a
database driver, and a test can substitute a fake store for one interface without opening a connection.

## Failure and recovery

A store that loses its connection returns a driver error unchanged; it is never converted into `ErrNotFound`,
so an unreachable backend cannot be mistaken for an empty tenant. Only the store's own not-found answer is
translated, and only into the equivalent core sentinel. Distinguishing an unconfigured backend from an
unreachable one belongs to the layer that owns the connection.

An optimistic-concurrency conflict is surfaced, not retried, because only the caller knows whether its
mutation is still valid. Identifier collision on insert is the one retried case: the store regenerates the
identifier and retries a bounded number of times, and it fails rather than mapping the conflict to success.

A failed transition or membership write leaves the row and its audit event in the previous state, because
both are written in one transaction.

## Dependency direction

This package imports only the standard library and the core tenant package. It does not import the Gateway
router, handlers, access control, or any database driver, so it can be tested and reused without a running
Gateway, and the core package it depends on never imports it back.

## Adding or changing an implementation

A new capability needs an entry in the enumeration, an entry in the role table for every role that should
hold it, and a test that iterates the enumeration so a missing mapping decision cannot pass silently. A new
settings key needs a validator in the whitelist. A new invariant belongs in the store contract comment here
and in the transaction that enforces it behind the interface.

Run `go test ./pkg/tenant/... -count=1` from `apps/rlark-gateway`. Keep `README.zh-CN.md` beside this page
consistent with it.
