# Task Execution Packages

## Scope

This directory contains RLark's shared runtime-neutral Task execution core. Control-plane and Agent assemblies depend on it; it has no dependency on Agent-private packages. It separates management Task lifecycle, Workload semantics, environment binding, Runtime operations, reconciliation hints, safety evidence, and diagnostics.

The code is internal implementation, not a stable public SDK. The design contract is documented in [Runtime boundaries](../../docs/developer-guide/runtime-provider.md).

## UniversalPod resource management

`workload/universalpod` compiles explicit replicas into stable, Task-UID-derived
container-group resources. `runtime/universalpod` implements the Provider seam
using typed management API storage, not Docker effects. A group can contain
multiple containers; member observations do not increase the Task replica count.
Control-plane placement resolves an explicit node and proves tenant, Cluster and
Node incarnation ownership. No node reads current Task Spec to execute a group.

The UniversalPod comparator accepts the Coordinator's execution revision but
compares only Task identity, unit identity, and the defaulted container-group
template. Provider run/version fencing is separate from this comparison;
Kubernetes workload delete-and-create revision comparison remains Runtime-specific.

Missing or stale observations are unavailable evidence, not running instances or
successful cleanup. Removed replicas receive stopped intent and a deletion
request; cleanup finalizers remain without matching backend absence. The
[node execution package](node/README.md) provides opt-in Docker lowering and
real Engine observations over scoped Server access; the resource Provider remains
effect-free. Control-plane child reconciliation advances finalizers only after
matching stopped-run absence.
See [UniversalPod contracts](../universalpod/README.md) and the
[API boundary](../../docs/api/reference.md#universalpod-control-plane-preview) for capability limits.

The control-plane assembly records the selected runtime ID in
`execution.rlark.io/universal-pod-runtime-id` before claiming the Task and uses
that frozen ID for deletion even when current runtime selectors are invalid.
Its independent replica roots opt into orphan pruning and issuing cleanup intent
to all roots in one pass. The default Coordinator keeps diagnostic-only orphans
and reverse-order cleanup for existing Kubernetes assemblies. Both paths require
exact inventory and Provider ownership checks before deletion.

## Independent target intent

Providers advertising `RuntimeIndependentTargetIntent` persist desired control objects
independently of backend effects and fence ownership and object identity on writes. For these
Providers only, Coordinator may execute an already calculated operation sequence when complete
object inventory and diff succeeded but instance observation returned `Unavailable`. Other
errors, inventory failures and Providers without this capability prevent writes as usual.
Evaluate still returns the observation error; its error-bearing result contains the object
inventory and operations, not a complete workload observation. Reconcile re-observes after
writes and preserves observation failure rather than passing invented empty instances to the
Adapter or reporting execution success. A pass without planned operations does not bypass the
error. This capability does not authorize backend execution, imply absence or complete cleanup.
The UniversalPod Provider and internal shared-control shim advertise it;
Kubernetes production assembly does not.

## Package map

| Package | Responsibility | Must not do |
| --- | --- | --- |
| `host` | Owns Task claim/finalizer entries, lifecycle dispatch, Agent-owned Task Status, and one-Task serialization | Directly mutate Runtime objects or infer cleanup permission from names/events |
| `coordination` | Defines immutable Task snapshots and Runtime/Workload selectors; contains registration helpers | Access any concrete Runtime implementation |
| `coordination/coordinator` | Selects an exact implementation, requests Adapter inventory, compiles and binds plans, observes current state, calculates diffs, and performs ordered Provider operations | Patch management Tasks or silently adopt/delete ownership conflicts |
| `workload` | Defines Runtime-neutral Workload Adapter, inventory, and observation contracts | Perform Runtime CRUD, provide a concrete Workload implementation, or make Runtime packages depend on Workload contracts |
| `binding` | Orchestrates unit projection, Runtime lowering, Environment handlers, and final Plan validation on a deep copy | Perform management or Runtime I/O or return a partially applicable Plan |
| `environment` | Defines requirements, Adapter-authorized mutation targets, concrete consumers, trusted profile metadata, and canonical non-secret binding revisions | Infer mutation locations, perform Runtime CRUD, or place raw credential material in portable/resolved values or diagnostics |
| `runtime` | Defines Provider, object candidates, object identity, ownership, lifecycle, owned-field projections, manifests, snapshots, and Runtime operation contracts | Interpret management API objects or infer Workload resources |
| `runtime/unit` | Reads and writes opaque JSON unit values at validated static field locators | Interpret Runtime schemas, unit semantics, arrays, or arbitrary JSONPath expressions |
| `trigger` | Coalesces typed desired-state, Runtime-state, and periodic hints in bounded process memory | Treat hints as authoritative state or persist correctness-critical facts |
| `evidence` | Defines canonical digests/revisions and the conservative fast-observation decision gate | Perform I/O or mutate metadata while evaluating a gate |
| `observability` | Records bounded, best-effort execution events through injected observers | Affect reconcile decisions, expose secrets, or become an authoritative history |
| `fault` | Classifies execution failures independently of transports | Flatten or discard underlying error chains |
| `runtime/universalpod` | Persists typed desired resources and reads aggregate observations | Execute Docker or infer backend absence |
| `workload/universalpod` | Expands a Task into node-bound container groups | Execute containers or read runtime APIs |
| `transport/grpc` and nested transport packages | Map typed execution contracts across gRPC boundaries | Introduce new business semantics in transport conversion |

## Interactions and contracts

### Host ownership and claim contract

The Runtime-neutral Task Host owns:

- reading and filtering management Tasks;
- claimant annotations and the cleanup finalizer;
- preserving claimed Runtime objects when a non-deleting Task cannot be decoded, validated, or matched to a registered implementation, and waiting for the original contract to be restored;
- identity-based cleanup for Task deletion and explicit Lifecycle cleanup;
- comparing the frozen claimed Workload and carrier selectors with the currently decoded selectors and rejecting in-place selector changes before Runtime-specific Lifecycle processing;
- dispatch of Runtime-specific Lifecycle decisions, including Task stop and deletion transitions;
- freezing the claimed Runtime, Workload, and carrier selectors and validating the exact Workload type, version, and Runtime-kind combination before claim; the Coordinator uses the same registry to select and execute the Workload Adapter;
- patching the Task phase, message, observed nodes, and compatibility conditions owned by the data-plane Agent. Both pull reconciliation and targeted Kubernetes observation use this status boundary.

For Kubernetes Tasks the control-plane Task controller owns only aggregated
`pullProgress` and `events`; the data-plane Host owns execution status. Docker
Tasks use the control-plane Host for admission, desired resources and execution
status, without a runtime consumer. Prototype distributed shims remain under
[Agent execution](../agent/execution/README.md).

Runtime-specific compatibility lifecycle code receives the external Task through an opaque lifecycle input; the generic Host does not inspect Kubernetes workload fields. Lifecycle code returns decisions and status intents and must not patch the Task directly. The Host serializes reconciliation by management Task namespace and name while allowing different Tasks to run concurrently.

#### Finalizer and claim scope

Finalizer ownership is entry-scoped, not ownership of the entire `metadata.finalizers` list. Claim appends only `rlark.io/agent-cleanup`; release tests and removes only that exact entry, so finalizers owned by other controllers are preserved. The same patch tests the Task `resourceVersion`, so a reordered or concurrently changed list is retried from a fresh read rather than removing an entry by a stale index.

The claim freezes the Runtime scope. A claimed Task cannot be moved to another Runtime by changing `runtime.kind` or `runtime.name`; the Agent leaves the existing Runtime untouched and waits for the original values to be restored or for the Task to be deleted and recreated. Decode, validation, or implementation-registration failures follow the same non-destructive rule for a non-deleting claimed Task.

The cleanup finalizer and claim annotations are released only after a complete Runtime snapshot confirms that every exclusively owned cleanup object is absent. An accepted delete request is not cleanup completion: if a delete response is lost, the next reconciliation re-reads Runtime state and confirms absence instead of trusting the previous response. If the management Task is already `NotFound`, the Host drops the reconcile request and never attempts name-only cleanup, because the Task UID and claimed identity can no longer be proven.

#### Selector immutability

For a claimed, non-deleting Task, the Host treats both the Workload selector and the carrier selector as immutable. A changed Workload selector reports `WorkloadSelectorChanged`; a changed carrier selector reports `CarrierSelectorChanged`. Neither path deletes the existing carrier, creates a replacement, or rewrites the frozen claim. The caller restores the original selectors, or deletes and recreates the Task with a new UID. Task deletion and suspension continue to use the frozen selectors and identity inventory, so cleanup stays recoverable even when the current Spec is invalid or has changed.

#### Outcomes and retry classes

The Host classifies each reconciliation as exactly one of `Succeeded`, `WaitingForChange`, `Retrying`, `CleanupInProgress`, `Blocked`, or `Dropped`. Retry behavior is typed (`None`, `OnChange`, `Conflict`, `Transient`, or `InProgress`) rather than inferred from error strings. Status intents carry the Task UID and generation so stale observations cannot update a recreated or newer Task incarnation.

These outcomes and retry classes are a Host-level scheduling vocabulary, not a complete end-to-end Provider-to-Host retry protocol. The Kubernetes production path actively uses success, waiting, retrying, cleanup-in-progress, and dropped outcomes. `Blocked` applies to a few stable post-claim contract errors and defensive lifecycle branches; the broader canonical ownership and policy conflicts are a later metadata and ResourcePolicy concern. Provider and Coordinator fault codes are preserved where defined, but not every fault maps to a distinct Host retry class.

An absent exact Workload type, version, and Runtime-kind registration is a `NotFound` execution fault. A registration that exists but has no usable Provider or Adapter is an invalid assembly and is `FailedPrecondition`.

#### Status intents

Status intents distinguish an omitted field from an explicitly empty value, so condition-only updates preserve phase, message, and observed nodes. Intents produced in the same reconciliation are fenced, merged by priority, and written once where the lifecycle permits it.

### Canonical identity and ownership

Keep these identifiers distinct:

- management namespace/name: stable logical queue key;
- management Task UID: Task object incarnation fence;
- Task generation: desired-state version;
- Runtime ID/kind: selected Provider identity;
- Runtime object UID: concrete object incarnation fence;
- digest/revision: evidence that compiled, bound, desired, and observed projections agree.

Names and labels locate candidates but do not prove ownership. Read compatible legacy metadata, write one canonical form, and leave ambiguous or conflicting objects untouched.

Adapters declare object candidates together with explicit ownership, lifecycle, update mode, dependencies, and optional typed reconcile profiles. The Coordinator validates the declared contracts and capability agreement but does not infer Workload roles from manifest kinds. Runtime-specific comparison is supplied through the registered effect-free `ObjectComparator`; nil uses JSON semantic equality. Providers must reject unsupported profiles and prove ownership before applying or deleting objects. Compatibility adoption, default-field projection, retained resources, and shared-field policies belong to concrete implementations outside this tree.

#### Canonical execution revision metadata

For a proven-owned workload root, normal Apply writes canonical root annotations for Runtime identity (ID/kind), Workload identity (type/version), compiled and executable digests, and the non-secret binding revision. Existing Task name, namespace, UID, generation, and domain annotations remain the ownership and lifecycle compatibility contract. The Job restart annotation is not copied to Runtime objects and is not interpreted by the Agent.

Metadata is written only on the root object's top-level annotations, not its Pod template, so metadata repair alone does not roll out Pods. Missing, malformed, or mismatched canonical revision metadata cannot authorize targeted observation and selects full reconciliation. Full Apply repairs the complete canonical execution revision only after Task ownership (including the Task UID annotation), the current object instance from the UID-fenced reference, and selector compatibility have been proved, which makes identifier normalization and digest-algorithm upgrades recoverable at the same Task generation. Execution revision annotations are ordering and optimization evidence, not ownership proof by themselves.

#### Snapshot atomicity

Runtime `ListCandidateObjects`, legacy `ListManaged`, and `ListInstances` are atomic full-snapshot operations. A Provider must return an error if it cannot produce the complete result set; a partial successful snapshot is not supported and must never drive cleanup or absence decisions. Candidate names and labels locate objects but never prove ownership: a Provider verifies canonical Task identity and object UID before returning an object, and a query failure fails the complete snapshot atomically.

## Key mechanisms

The sections below describe the core mechanisms in detail:

- [Coordinator paths](#coordinator-paths) -- full reconciliation, identity-only cleanup, targeted observation, periodic resync.
- [Full reconciliation](#full-reconciliation) -- the ordered current-state reconciliation flow and the Environment target and revision contract.
- [Triggers and fast observation](#triggers-and-fast-observation) -- hint coalescing and the evidence gate.
- [Observability](#observability) -- bounded, diagnostic-only event recording.

### Coordinator paths

The production Coordinator has three separate paths:

- `Reconcile` compiles and binds the desired plan, asks the selected Adapter for identity inventory, reads the complete candidate snapshot, computes a diff, applies ordered operations, and observes the result.
- `CleanupTask` selects the claimed Runtime and the Workload implementation frozen in claim annotations, asks the Adapter for identity inventory, and uses each exact candidate's declared lifecycle after Provider ownership proof. It never recompiles the current Spec, so Task deletion stays recoverable when that Spec cannot be decoded. Exact candidates declared `DeleteOnTaskCleanup` are deleted in reverse inventory order with object-UID fencing, independent of Runtime object kind.
- `ObserveRoot` gets one UID-fenced workload root, lists only its instances and relevant events, and calls the selected Adapter's `Observe`. It does not compile, resolve, bind, call `ListManaged`, compute a diff, or write Runtime objects.

Cleanup never depends on an in-memory cache. Targeted observation re-reads the current Task and Runtime root, and its optimization gate additionally requires revision evidence established by a successful full reconciliation in the current Agent process. The cache is not authoritative: a restart, missing entry, desired-state trigger, periodic trigger, legacy metadata, or conflicting evidence causes a full reconciliation.

Normal pull reconciliation does not stop merely because a Task is already `Running`. A later Task generation is compiled and diffed again so supported changes such as replicas, image, and Pod template updates converge through the same path. Generation metadata is an ordering fence, not proof that Runtime state still matches desired state: full reconciliation repairs out-of-band drift in controller-owned replicas and Pod-template fields even at the same Task generation, and stays zero-write when those fields and canonical metadata already match.

#### Periodic resync

A shared cluster-Agent resync starts immediately and scans management Tasks assigned or eligible for the same Host with pagination and a bounded 10,000-Task budget. Host claim and eligibility rules are shared with reconciliation rather than reimplemented by the scanner: an effective claim requires the Agent finalizer, and a claimed Task remains assigned to its owning Host despite selector drift or deletion. Subsequent scans use a jittered interval in the range 80–120% of `--task-runtime-resync-period`; the default is `15m`, `0` disables the scan, and a negative value is rejected at startup. A transient management API list failure is logged and retried after the next interval instead of terminating the Agent. Trigger-bridge pressure is summarized after the round and does not stop later Tasks or pages from being visited. The scan emits periodic full-reconciliation hints and does not treat its in-memory progress as desired state.

### Full reconciliation

A normal Task reconciliation follows current state rather than event history:

1. `host` serializes the management namespace/name and re-reads the Task.
2. It validates claim ownership, frozen Runtime/domain, deletion, and lifecycle state.
3. It decodes the Task and selects the exact `(Workload Type, Version, Runtime Kind)` implementation.
4. `coordinator` asks the Adapter to compile desired objects, portable Environment requirements, and explicit mutation targets.
5. The Environment Resolver validates the requirements against only those targets. A Binder works on a deep copy and produces a complete `ExecutablePlan`; a Resolve or Bind failure returns before any Provider snapshot or write.
6. `coordinator` computes the canonical non-secret binding revision and orders desired objects.
7. The selected Adapter derives bounded object inventory from the Task and implementation identity.
8. The selected `runtime.Provider` executes those candidates and returns complete object and instance snapshots.
9. `coordinator` calculates deterministic operations and executes them through the Provider.
10. It re-observes current state after writes instead of trusting operation responses.
11. `host` merges fenced Status intents and writes only Agent-owned Task Status fields.

#### Environment target and revision contract

`plan.Plan.Targets` is an allow-list of locations that a Binder may mutate. A target has a stable name, references a desired object by `LogicalName`, declares a closed target kind, and carries a Binder-defined static locator. Arbitrary JSONPath and scans by physical object name are not authorization. Requirements should reference exact target names. Older object/role/unit selectors remain compatibility inputs and must be normalized to concrete targets before a binding handler runs.

Mutation targets, `Plan.Units`, and final `RuntimeUnit` projections share the neutral `runtime.UnitKind` enum; they do not maintain parallel kind definitions. The enum currently defines `PodTemplate` and `Pod` but is not Pod-specific and may add other explicitly supported unit shapes later. Sharing the kind describes structure only and does not give a WorkloadUnit Environment mutation authority. Either current kind may use locator `.` when the typed desired object itself has that semantic, or a Runtime-defined static locator when the value is embedded in another object. A `Pod` target never represents a controller-created running Pod. Binding projects validated units onto their object, runs Environment handlers, then invokes an effect-free Runtime lowerer for final version/capability-aware manifest adaptation before validation. It retains read-only `RuntimeUnit` metadata on the final `DesiredObject` for the local Provider. Existing remote Adapter and Provider protocols reject non-empty units until an additive capability-negotiated wire contract is introduced.

The `runtime/unit` accessor treats located values as opaque JSON. It accepts `.` or dot-separated static object fields, requires every field to exist, and rejects array indexing and JSONPath operators. Concrete Runtime and Environment implementations remain responsible for interpreting and validating the located value's schema; the accessor does not make arbitrary JSON a valid unit.

Binding revisions are canonical `sha256:` digests of non-secret execution semantics: requirement identity, trusted profile identity and revision, sorted concrete consumers, ownership/lifecycle, source revision, handler algorithm, and typed value schema. Raw binding values and secret contents are excluded. `ResolvedBinding.Value` is only for controlled, serializable, non-sensitive options; raw credentials require a separate restricted in-process material mechanism.

Sensitive material uses a generic Binder-local mechanism. A trusted `MaterialProvider` acquires an opaque `MaterialLease` by Task and resolved-binding identity. `HandlerRequest.Materials` is always nil while handlers declare write intents; during `Apply` it is non-nil only when a valid Provider is configured, so handlers that require material must treat nil as unavailable capability. The framework closes every acquired lease after each handler, including error and panic paths. Material must not influence write intents or enter Plans, binding values/revisions, transport, Status, logs, traces, metrics, or errors. Concrete feature packages—not the Environment core—own their material names, delivery options, compatibility checks, and Handlers.

The neutral `execution/plan` package owns the shared portable `Plan`, Environment requirement/target data contracts, `ExecutablePlan`, and their deep-copy behavior. Callers reference those definitions directly rather than through aliases. `workload` owns Adapter contracts, `binding` owns cross-boundary binding orchestration, and `environment` owns resolution and handler contracts. The root `execution` directory is not a catch-all common-types package. Concrete workload implementations and production assembly live outside this tree. Peripheral `*shim` packages may live in this tree to adapt Runtime or storage interfaces; neutral core packages must not import shims or concrete implementations.

Handler ordering is configured by trusted Bundle code rather than a fixed list of Environment phases. Each registered handler has a stable ID and may declare mandatory `Requires` plus optional `Before`/`After` edges. `Requires` must refer to another handler selected by an explicit binding in the same request; the framework does not manufacture an empty binding. Missing optional ordering targets are ignored, cycles are rejected, and otherwise-unconstrained handlers are ordered by ID so registration order cannot change output. Registration copies ordering metadata so later handler mutation cannot alter the graph. Task and Adapter payloads cannot name handlers or provide ordering edges. Ordering never grants overwrite permission: all trusted handlers declare semantic write intents before mutation, equivalent values are idempotent, and conflicting values fail the whole Bind before any handler applies. The concrete Binder must still perform final Runtime-schema validation after mutation; intent declarations are not a substitute for validating the resulting manifest. The dependency seam is deliberately split: `binding.DesiredPlanValidator` applies `runtime.ValidateObjects` once for common logical identity, ownership, reference, and DAG invariants, then invokes a narrow, effect-free `DesiredObjectValidator` implemented by the selected Runtime for each declaration. Binding owns `BindRequest`/Plan knowledge; Runtime packages must not import binding contracts or repeat graph validation.

Deletion and explicit lifecycle cleanup select the claimed Runtime and the Workload implementation frozen in claim annotations. The Adapter derives identity-only inventory without recompiling the current Task Spec, and the Provider executes only those candidates. A legacy claim without a frozen Workload selector can recover it only from one canonically owned root with complete execution revision evidence; missing, ambiguous, name-only, or foreign evidence blocks cleanup. Delete acceptance is not cleanup completion; finalizers remain until every exclusively owned cleanup object is confirmed absent. A missing frozen Adapter registration also blocks cleanup rather than allowing the Provider to guess an inventory.

### Triggers and fast observation

Watch events and periodic scans produce `trigger.Trigger` values. UID, generation, Runtime ID, and root references are hints only. `trigger.Accumulator` coalesces storms while the controller queue carries only the Task key.

The `evidence` gate permits targeted `ObserveRoot` only when current Task, claim, Runtime, Workload, root UID/ownership, and revision evidence all agree. Missing, legacy, stale, or conflicting evidence falls back to a full Host reconciliation. A fast path must not compile, diff, write Runtime objects, or scan an entire namespace.

Accumulator contents are intentionally process-local. Losing them during a restart may delay reconciliation, but watch replay and periodic resync must restore convergence.

### Observability

`observability.Observer` is diagnostic only. The default observer is a no-op. Recording and future exporter adapters consume typed, bounded events without changing execution results.

- Dynamic payload selection uses an injected `ConfigSource`.
- Production sanitization cannot be disabled by runtime configuration.
- Payloads are bounded and truncation is explicit.
- Observer errors and panics are isolated from reconciliation.
- An unsafe sanitizer is compiled only with the non-default `rlark_execution_trace_unsafe` diagnostic build tag and must not be present in standard binaries or release images.

Do not put tokens, private keys, Secret values, sensitive environment values, or raw credentials in logs, events, metrics, traces, errors, or Task Status.

## Design choices

### Remote boundaries

The components that need external implementations have versioned remote protocol definitions; the protocol inventory is listed in [Runtime boundaries](../../docs/developer-guide/runtime-provider.md).

Workload Adapters may be built in or remote. Both implement the same internal `workload.Adapter` contract, return declarations only, and cannot access Runtime Providers or write Task status directly. This is the primary extension path for externally implemented Job types such as VolcanoJob or PyTorchJob.

Environment Resolver/Binder, Coordinator, Compatibility Mapper, and Instance Projection stay in-process so platform policy, final admission, and external API mutation remain in RLark Core. Logs, Exec, and Watch are not part of the current Runtime protocol version; they are optional services to be added when a real remote implementation requires them.

Shared Runtime operations are implementation reuse, not an additional Workload type. A Runtime boundary owns generic object and instance operations and must not absorb RLark-specific Task orchestration semantics. The Go interfaces here are internal implementation contracts: they are narrower than the service-based Runtime Provider contract and are not a stable public SDK or wire protocol.

## Failure and recovery

Reconciliation failure handling is typed rather than string-based: the outcome and retry vocabulary is defined in [Outcomes and retry classes](#outcomes-and-retry-classes), cleanup blocking rules in [Coordinator paths](#coordinator-paths), and restart convergence in [Triggers and fast observation](#triggers-and-fast-observation). The paths below cover the consolidated legacy-compatibility handling.

### Legacy compatibility

Legacy compatibility in this tree is deliberately narrow and consolidated here. Every path below reads older metadata forms, writes one canonical form, and refuses to act on ambiguous evidence.

- **Frozen selector recovery.** A non-deleting claimed Task whose frozen Workload selector annotations are entirely absent may have them written once, and only when the current Task decodes to exactly one registered implementation; the optimistic claim patch preserves the claimant, the finalizer, and all unowned metadata. A partially present selector is ambiguous and stays blocked; it is never completed from the current Spec.
- **Deleting-Task selector fallback.** A deleting Task whose selector fields are both absent may use the still-finalized Task only to decode and registration-check the Adapter selector. Cleanup still uses identity inventory plus Provider ownership and UID checks, and the recovered selector is not persisted. This lets a Job restart clean up an old Task even when deletion is the new Agent's first observation. A partially present selector, an undecodable Task, or an unavailable registration blocks deletion.
- **Revision-evidence recovery.** Outside that deleting-Task fallback, legacy selector recovery requires one uniquely owned workload root with complete execution revision evidence. Missing, ambiguous, name-only, foreign, or conflicting evidence blocks cleanup. A missing frozen Adapter registration also blocks cleanup rather than letting the Provider guess an inventory.
- **Workload adoption.** A narrowly compatible legacy workload may be adopted from its name, namespace, kind, and selector shape when no conflicting ownership metadata exists. Adoption writes canonical Task identity and revision metadata but preserves the Pod template, and repeated reconciliation at the adopted generation stays metadata-only, so an Agent upgrade does not silently roll out an existing Pod template. Desired fields begin converging at a later Task generation.
- **Compatibility selectors in Plans.** Older object, role, and unit selectors are accepted as inputs and must be normalized to concrete mutation targets before a binding handler runs.
- **Legacy claimed-Workload recovery capability.** Optional for ordinary execution. It is a recovery mechanism, not a new adoption policy.

Runtime-specific and version-specific compatibility (Kubernetes API decoding, carrier recovery, profile IDs) belongs to the controller-owned compatibility tree, not to this framework.

## Dependency direction

The intended dependency flow is:

```text
external Task representation
        │
        ▼
 injected decoder ──► coordination.TaskSnapshot
        │
        ▼
      host ──► coordinator ──► workload.Adapter
                         ├────► environment.Resolver / PlanBinder
                         └────► runtime.Provider

trigger ──► controller bridge ──► host or verified ObserveRoot
evidence ────────────────────────► fast/full-path decision
observability ◄── host / coordinator / provider diagnostics
```

Lower-level contracts do not import controllers or command assembly. External clients and diagnostics are injected. Constructors must not start hidden goroutines.

The peripheral [shared control shim](../agent/execution/sharedcontrolshim/README.md) and
[Kubernetes storage shim](../agent/execution/kubernetesstoreshim/README.md) adapt the
[distributed execution core](../agent/execution/distributed/README.md) without reverse imports from neutral
packages. They are explicitly composed internal implementations, not production Agent
registrations or Docker/Raw support. Test assembly uses the actual Host/Coordinator;
production node authorization, scheduling and backend integration remain external.

Production Kubernetes Task assembly lives in `controllers/task/assembly_kubernetes.go`, outside this neutral core. It reuses `host.Bundle`, builds complete Task wiring before manager installation, and leaves Start/cancel/join to the managers. Build may perform bounded metadata/permission queries but never workload effects or Task claim/Status writes. One-time Setup errors abort Agent startup; manager Add is not a reversible transaction. Task assembly does not own node-agent or Node/Pod reporting and does not require future Providers to execute on the Host's machine. No multi-Runtime registry, new claimant format, or Docker/Raw support is implied.

## Adding or changing an implementation

The Host Bundle's optional effect-free admission hook lets production Task wiring validate compilation/binding before normal lifecycle writes. Coordinator admission shares evaluation validation but does not observe workload snapshots; reconciliation re-evaluates current state before effects. Mandatory inventory advertisements/interfaces and requested owned-field/adoption/profile capabilities fail closed. Cleanup remains identity-only. `host/conformance_test.go` uses the actual Host/Coordinator, real Binder and a typed backend store independent of the Kubernetes management fake; it is not a supported backend or real-cluster acceptance.

Host owns `ExecutionAdmitted`: permanent rejection writes a generation-fenced, condition-only `False` intent and returns `Blocked` / `RetryOnChange` without an error; success writes `True`, not readiness. Status publication errors prevent claim/execution and preserve retry/error classification. Phase, observed nodes and other Conditions are untouched. `Bundle.AdmissionRequired` explicitly distinguishes cleanup/reset from execution, removing an inapplicable Condition rather than treating skipped compilation as success. Completed suspension removes it too; deletion adds no Status prerequisite. Transient admission errors retain their error chains. Existing periodic resync remains a recovery trigger.

Capability agreement is enforced before any lifecycle or Provider effect. A method being present does not imply protocol support:

| Required feature | Enforcement |
| --- | --- |
| Inventory | Correct advertisement and interface on each side, before any inventory call. The Adapter advertises `WorkloadInventory` and implements `InventoryAdapter`; the Provider advertises `RuntimeCandidateInventory` and implements `InventoryProvider` |
| Owned-field projection | Both sides advertise `OwnedFieldProjection`; shared resources require explicit `OwnedFields`, never whole-object fallback |
| Incarnation adoption | Both sides advertise `IncarnationAdoption` when inventory **or desired ownership** requests it; ownership proof remains mandatory |
| Reconcile profiles | Both sides advertise `ReconcileProfiles` when used; typed validators own profile, version, and manifest compatibility |
| Units, processes, Environment | Binder, mandatory assembler/lowerer, and handler validators reject unsupported required semantics |
| Observation | Paired capability/metadata, trusted profile, mapping, scope, and authorization checks |
| Legacy claimed-Workload recovery | Optional for ordinary execution; Provider ownership/revision recovery and remote transport checks apply unchanged |

Unknown optional advertisements never grant unknown required semantics. Deletion, suspension, Node Drain cleanup, and Stopped-to-Pending reset keep identity-only cleanup without compiling the current execution configuration, and an invalid Spec does not release existing claims.

Condition-only and message-only intents preserve top-level `status.observedGeneration` and do not perform Stopped-phase housekeeping. Only Phase/observed-payload intents report a workload/lifecycle conclusion and advance that generation, including unchanged observations. Each Spec-driven Condition has independent generation freshness: a current admission rejection cannot make an older Running observation current.

Status merge patches use optimistic resourceVersion locking. A conflict leaves the local snapshot unchanged and returns to Host for a fresh read and recomputation; the writer never retries an old intent with a new version. Successful CAS publication refreshes the local version used by claim. The read after a new claim must match its response UID/version and ownership and be non-deleting, otherwise Host returns Conflict before lifecycle/Provider effects. No cross-API/Provider transaction is implied.

When adding a Workload or Runtime implementation outside this tree:

1. define a typed, versioned contract;
2. explicitly register each supported Workload × Runtime combination;
3. have the Adapter declare bounded inventory, ownership, lifecycle, and any shared-object owned-field projection;
4. keep Provider effects idempotent, context-aware, and restart-recoverable, without inferring Workload names or roles;
5. prove ownership before adoption, mutation, or deletion;
6. return complete candidate and instance snapshots or an error, never a successful partial snapshot;
7. advertise every optional protocol capability that the implementation requires; the Coordinator currently gates incarnation adoption and typed reconcile profiles explicitly, while inventory, owned-field projection, and claimed-recovery capabilities still rely on interface selection and execution-time validation until capability composition is unified;
8. add duplicate/lost-event, conflict, capability-missing, projection, partial-success, deletion, and restart tests;
9. update the corresponding English and Chinese project documentation.

Scaffolding, enum values, or configuration options do not by themselves make a Runtime supported.

Validate changes from `apps/rlark`:

```bash
go test ./pkg/execution/... ./pkg/agent/execution/... ./pkg/universalpod/... ./pkg/controllermanager/task/...
go test -race ./pkg/execution/... ./pkg/universalpod/... ./pkg/controllermanager/task/...
```

Repository-wide lint and tests remain required before merge.
