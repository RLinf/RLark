# Node metadata key boundaries

## Scope

This package defines write boundaries for the six Node maps without additional
source markers or API calls. Public write restrictions
are defined in the [API reference](../../docs/api/reference.md).

## Package map

- `keys.go`: finite discovery projections, management-description keys and write
  validation for management metadata and single-edit backend labels/annotations.
- `keys_test.go`: per-key set/change/removal, legacy preservation and input isolation.
- `read.go`: presence-aware description/category resolution and placement matching.
- `scope.go`: unique namespace-to-Cluster resolution and Kubernetes tenant/runtime checks.
- `owners.go`: independent persisted label/annotation owner validation.
- `preview.go`: read-only old/new selector diagnostics on supplied Node snapshots;
  it does not prove scheduling eligibility or perform migration.
- `testdata/compatibility.json`: language-neutral compatibility inputs/expectations
  consumed by Go tests; frontend resolver consumption is not implemented.

## Interactions and contracts

Kubernetes Node discovery calls `DiscoveryLabels` and `MergeDiscoveryLabels`.
Gateway resource writes call `ValidateManagementChange`; backend relays call
`ValidateRelayLabels` or `ValidateRelayAnnotations`. Gateway and Agent call
`ValidateBackendMetadataOwners` to validate both private records and reject keys
owned by the corresponding Spec map or pending release. Annotation relay input
uses the existing annotation validator and encoded-map budget, counting null
deletions as empty values; it does not impose label-value syntax. Relays do not
write Spec. Spec reconciliation remains in the Agent reconcilers.

## Key mechanisms

Discovery owns only `rlark.io/enabled` and `rlark.io/agent-type` in management
labels. The latter comes from configured Agent type, not a native label. Absent
owned keys are removed; every other management key is retained. Backend identity,
classification and arbitrary system labels remain observations, not metadata imports.

Management descriptions are a finite annotation-key list. Classification writes
validate the supported enum or `true`/`false` values. An unchanged invalid legacy
value is tolerated so unrelated edits do not demand cleanup. Other protected-domain
keys and the unqualified `skip-sync` control key reject changes and deletions.
Authenticated Gateway creation stamps tenant and creator separately.

## Design choices

Labels and annotations are not merged across metadata, Spec and Status. Key-specific
ownership is still necessary inside shared metadata maps. A prefix can restrict
ordinary edits but cannot grant a system writer authority over the whole prefix.
Unclassified legacy metadata is not deleted or converted into desired backend state.

Gateway aggregation and Job matching use the registered-description resolver;
arbitrary keys remain observed-native-label predicates. Public fallback and selector
contracts are authoritative in the [API reference](../../docs/api/reference.md).
This package does not normalize cached objects, mutate legacy maps or configure UI
editors. Native Pod constraint composition belongs to `nodeplacement`.

## Failure and recovery

Validators return errors without modifying inputs. They do not repair identity,
adopt foreign backend keys or clean ownership records. Conflicts require callers
to read current objects and reevaluate. Gateway validation is not admission for
direct management API writers; those need separately configured authorization.

## Dependency direction

This core package depends on API types and tenant constants. Agent and Gateway
depend on it; it has no dependency on either application's execution or routing.

## Adding or changing an implementation

Define the key's purpose, map, writer, readers and removal behavior before adding
it. Do not extend discovery by a prefix. From the repository root run
`go test ./apps/rlark/pkg/nodemetadata ./apps/rlark/pkg/agent/controllers/node ./apps/rlark-gateway/pkg/resources ./apps/rlark-gateway/pkg/httpapi`.
