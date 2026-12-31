# Native node placement

## Scope

Compilation and matching for existing Task placement and Pod templates, plus current-state Job placement preflight.
Public semantics and limitations are in the [API reference](../../docs/api/reference.md).

## Package map

- `native.go`: native selector compilation, required-affinity conjunction and matching.
- `eligible.go`: shared Cluster lifecycle and observed runtime/device gates.
- `job.go`: shared management API preflight for Gateway Job writes and core archived Job restoration.

## Interactions and contracts

Job candidate resolution uses registered descriptions from `nodemetadata`, tenant
and unique Cluster scope, scheduling conditions and native Pod constraints. Generated
Tasks carry candidate names in the existing Pod template's required `metadata.name`
affinity. Agent compilation and image pre-pulling read native constraints only.

## Key mechanisms

`AndRequired` keeps common expressions and accepts OR groups of field requirements.
Each group becomes a term; these terms are ANDed with each original OR branch.
Empty selectors and terms retain match-none semantics. `RestrictNames` builds one
single-value `metadata.name` group per candidate node. There is no automatic
field-value normalization.
Same-key selector conflicts are kept as AND constraints. Requirements are
deduplicated within each term and copied; OR branches are not simplified.
Legacy comma lists already
on Pod NodeSelector are translated to native In requirements, not overwritten.

## Design choices

Native names avoid assuming hostname labels equal Node names. Names cannot fence
UID replacements; the native API/scheduler and fresh discovery remain distinct
boundaries. Matching covers nodeName, labels and required node affinity, not taints,
capacity, topology or inter-Pod affinity. Pre-pull matching is not schedulability.

## Failure and recovery

Invalid or unresolved direct-Task placement fails compilation. Empty candidates
block dispatch. Lookup failures skip pre-pull until reevaluation instead of broadening
the match. Running Tasks keep resolved placement on metadata/health updates;
pending dispatch and explicit resume/restart reevaluate. Cross-resource reads are
not an atomic scheduling reservation.

Job preflight lists current Clusters and, for each nonempty management selector, current Nodes.
With a tenant store, Gateway considers only current scheduling grants. An empty snapshot permits no Nodes. Only an absent provider selects the ownership fallback.
A name-only grant resolves only when one management Node bears that name across all namespaces.
The core archive preflight has no allocation provider and considers the Job tenant's own Nodes.
It matches tenant and observed descriptions, native Pod constraints, unique Cluster namespace ownership,
Cluster lifecycle, Node scheduling conditions and task capabilities. It neither resolves candidates into
the Job nor mutates the source objects. Empty management selectors defer placement to the controller.
`JobPlacementError` distinguishes placement rejection from wrapped API lookup errors; callers can retry
after placement changes or dependency recovery without a target being created by a failed preflight.
A zero-match outcome is ambiguous, so `Reason` names the cause: `unreported` when Nodes carry no
`status.observedNodeLabels` and the selector needs a native label, `nomatch` when no candidate Node
satisfies the selector, and `excluded` when the selector matched Nodes that native Pod constraints then
rejected. Each reason reports the candidate, matched, and rejected Node counts the message needs.

## Dependency direction

Depends on API contracts, `nodemetadata` and Kubernetes scheduling helpers. No
dependency on Gateway or controller execution.

## Adding or changing an implementation

From the repository root with the checked-in Go workspace enabled, run:

```bash
go test -short ./apps/rlark/pkg/nodeplacement ./apps/rlark/pkg/archive ./apps/rlark-gateway/pkg/httpapi ./apps/rlark/pkg/controllermanager/job ./apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes ./apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes ./apps/rlark/pkg/agent/imagepull
```

Include empty-branch, conflicting same-key, missing-label,
candidate-recheck and running-placement recovery cases.
