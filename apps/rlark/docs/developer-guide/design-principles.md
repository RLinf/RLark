# Project Design Principles

This document defines the target design direction for the open-source RLark project. It is normative guidance for contributors and coding agents. Existing code is evidence of history, not automatically a precedent: the repository contains mature implementations, compatibility paths, prototypes, and patterns that predate these rules.

When existing code and this document differ:

1. preserve externally required compatibility;
2. avoid expanding the older pattern;
3. move new code toward these principles; and
4. document a deliberate exception when migration cannot be completed in the same change.

## 1. Design from state, not event history

RLark is a distributed control system. Watch notifications, HTTP requests, and connection events may be duplicated, combined, delayed, reordered, or lost.

- Treat an event as a trigger to inspect current state, not as the source of truth.
- Re-read the resource and its dependencies before deciding what to do.
- Do not depend on one controller running before another.
- Make reconciliation safe after process restart.
- Add periodic observation or repair when correctness cannot rely on event delivery alone.

A reconcile loop should normally follow this shape:

```text
read current resource
  -> handle deletion
  -> validate desired state
  -> observe dependencies and children
  -> calculate the difference
  -> perform idempotent effects
  -> patch status and conditions
  -> finish, retry, or requeue with delay
```

## 2. Make effects idempotent and recoverable

Every create, update, delete, persistence, and provider operation must be safe to repeat. A crash after an external action succeeds but before its result is recorded must not create duplicate resources or history.

- Use stable resource, run, and operation identifiers where appropriate.
- Observe before creating and observe again after uncertain results.
- Treat `NotFound` as successful cleanup when absence is the desired state.
- Do not equate acceptance of a delete request with completion of cleanup.
- Use bounded backoff and jitter for unavailable dependencies; do not create retry storms.
- Distinguish invalid input, unsupported capability, conflict, unavailable dependency, in-progress operation, external failure, and internal invariant failure.

Permanent errors should produce a stable condition and wait for relevant input to change. Conflicts should cause a fresh read and recalculation, not replay of a stale update.

### 2.1 Classify the outcome of a pass as data

A reconcile pass must report what happened as a value, not encode it in the
shape of its return. `(error, requeue)` conflates distinct situations: "nothing
left to do", "waiting for an input to change", "retrying a transient failure",
"teardown in progress", "blocked on a permanent condition" and "this
observation no longer applies" all collapse into a bool and a possibly-nil
error. Neither the shell that decides requeue timing, the metric that counts
passes, nor the reviewer can recover the distinction afterwards.

`apps/rlark/pkg/reconcile` provides the primitives every reconciler shares:

| Primitive | Role |
| --- | --- |
| `Outcome` | What the pass concluded, as one of a closed set |
| `RetryClass` and `RetryDirective` | Why the pass should be revisited, plus an optional delay hint the shell may clamp or jitter |
| `Result[Observed]` | The outcome, the retry directive, a bounded `Reason`, and an optional status intent |
| `StatusIntent[Observed]` and `MergeStatusIntents` | A declared status opinion plus the single deterministic merge of several opinions |
| `StatusWriter[T, Observed]` | The idempotent, identity-fenced publication of a merged intent |
| `ConditionMutation` and `ApplyConditionMutations` | A batch of set-or-remove condition edits, applied once and reported as changed or not |
| `HeartbeatState`, `HeartbeatLease`, and `HeartbeatObservation` | The pure classification of a heartbeat lease into fresh, stale, or never-seen, plus when to look again |
| `KeyedLocks` | Per-object serialization of passes within one process |
| `ValidateReason` | The bounded shape required of a reason |

The package is deliberately resource-neutral and sits at the top level rather
than under `controllermanager/` or `agent/`, because both planes import it.
Package dependencies between the two planes must not be inverted to share
these primitives.

`Observed` is a type parameter because the observed payload is the only
resource-specific part of a status intent: the data plane reports observed
nodes for a Task, while control-plane resources report their own shapes.
Parameterizing it keeps **one** merge implementation for every resource.
Resource-specific packages may define thin aliases over the generic types —
`host.StatusIntent` is `reconcile.StatusIntent[host.TaskObservation]` — but
must not define a second `Outcome`, `StatusIntent`, or merge function. Two
merge implementations drift, and the drift is invisible until two controllers
publish different status from the same inputs.

`RetryDirective.After` is a hint, not a schedule. The shell owns clamping and
jitter so that a fleet of objects failing on the same dependency does not
retry in lockstep.

## 3. Separate intent, observation, operations, and history

Each representation has one role:

| Representation | Role |
| --- | --- |
| Spec | Durable desired state owned by users or an upstream controller |
| Status | A controller's observation of the current generation |
| Condition | Machine-readable current state and reason |
| Operation | A one-shot action such as start, restart, restore, or purge |
| Resource event | A meaningful user-visible transition |
| Log | Component diagnostics |
| Audit event | Who performed an action, against what, and with what result |

- Do not store controller results in Spec.
- Do not model one-shot commands as indefinitely toggled Spec flags when an operation is the real concept.
- Use Phase for a concise lifecycle summary and Conditions for detailed, machine-readable state.
- Give conditions stable types and reasons, a useful message, and `ObservedGeneration` where generation semantics apply.
- Keep unbounded histories, logs, telemetry streams, and large payloads out of Status.

`ObservedGeneration` is a controller contract, not an automatic consistency guarantee provided by the Kubernetes API server. For a condition derived from Spec, a controller may set `ObservedGeneration` to the current `metadata.generation` only after it has observed that generation and produced the reported result. Consumers should treat such a condition as stale when its observed generation does not match the resource generation. Enforce this behavior with controller tests; schema presence alone cannot prove that the value is correct.

Apply generation freshness according to condition semantics. Conditions such as `Validated`, `Progressing`, `Scheduled`, and workload readiness are usually Spec-driven and should follow the rule above. Conditions based mainly on external facts, such as agent connectivity or infrastructure pressure, may remain meaningful across a Spec change. They should still record the generation observed when written when represented by `metav1.Condition`, but consumers must not assume that every generation mismatch invalidates every kind of external-health fact.

A boolean or switch in Spec is appropriate when it describes a durable desired state. For example, `enabled: false`, `suspended: true`, or `unschedulable: true` means the controller should continuously maintain that state and correct drift after a restart. Prefer state-oriented names such as `suspended` or `stopped` over command-oriented names such as `stop` when that is the intended meaning.

A switch is not appropriate when changing it means "perform this action once." Fields such as `restart: true`, `retry: true`, `purge: true`, or `rotateCredential: true` are ambiguous across retries and restarts: it is unclear who resets the value, whether the action already completed, and how a second identical action is requested. Model these as operations with their own stable identity, target, status, and result.

Use this test: if a controller sees the same value again after restarting, should it keep enforcing the state? If yes, it belongs in Spec. If repeating the effect would be incorrect and the value only represents an action edge, use an Operation. A word such as `stop` can represent either model, so its semantics must be explicit: "remain stopped until changed" is desired state; "stop this run once" is an operation.

Prefer status patches, merge patches, or server-side apply over whole-object updates. Each controller must modify only the fields it owns.

## 4. Use stable identity and prove ownership

Keep these concepts distinct:

- a stable business resource ID identifies a long-lived business object;
- a run or operation ID identifies one execution;
- a Kubernetes UID identifies one Kubernetes object instance;
- a display name or Kubernetes name is not a substitute for either identity.

Before adopting, changing, or deleting a child or external object, prove ownership using the strongest available evidence, such as UID, owner reference, stable parent identity, template identity, and scope metadata.

- Names and labels help locate candidates; they are not sufficient proof by themselves.
- Stop and report a conflict when authoritative metadata disagrees.
- Do not silently take over an unknown object.
- Derived resources must inherit stable tenant and owner identity from their parent.
- A namespace may be authoritative scope metadata when a trusted parent assigns it uniquely. For Cluster-to-Node membership, `Cluster.spec.agentNamespace` is the authority: aggregate only Node CRs in that namespace. Treat `rlark.io/cluster-id` as a compatibility lookup label, never as membership proof. Reject or surface a conflict if two parents claim the same authoritative scope.

## 5. Design deletion as a recoverable workflow

Deletion is state reconciliation, not a single API call.

- Give each finalizer one clear owner and responsibility.
- Do not depend on finalizer array order.
- Make finalizer work repeatable after restart or partial completion.
- Verify that children and external resources are actually gone before completing cleanup.
- Expose blocking reasons through conditions and bounded-cardinality metrics.
- Preserve an auditable manual recovery path for stuck cleanup.

Separate responsibilities such as workload cleanup, persistence, and credential or external-resource cleanup. Required persistence must complete before the active resource is removed. Forced deletion is best-effort and must not be described as lossless.

## 6. Evolve contracts conservatively

Use this migration strategy:

```text
detect legacy form
  -> prove its meaning from authoritative state
  -> normalize at the boundary or backfill safely
  -> write only the canonical form
  -> leave ambiguous data untouched and report it
```

- Preserve compatible reads while converging new writes on one representation.
- Deep-copy informer or lister objects before response normalization; never mutate cache objects.
- Avoid broad historical backfills when read-time normalization is sufficient.
- Deprecate old fields with migration guidance and tests; do not maintain two equally authoritative fields indefinitely.
- Add defaults, schema validation, conversion rules, and compatibility tests before stabilizing an API.
- Reject invalid selectors and unknown enum values rather than silently ignoring them.

An advertised enum, route, runtime, or driver is a contract. Do not publish a stable capability that is not implemented. Mark genuinely experimental surfaces clearly or keep them private until their semantics are ready.

## 7. Prefer native and typed contracts

Reuse Kubernetes conventions and types where they already express the requirement: owner references, finalizers, conditions, status subresources, leases, `PodTemplateSpec`, resource quantities, merge patches, and server-side apply.

This preference extends to the control plane itself: RLark uses kcp as its Kubernetes-compatible API server because it reuses Kubernetes API semantics without requiring a full Kubernetes cluster, which lowers control-plane resource and operational cost, and its logical-cluster model leaves room for future multi-tenant scenarios.

- Prefer typed APIs and explicit discriminators over `any` or loosely structured maps.
- Put mechanically enforceable constraints in CRD, protobuf, or request schemas, not only in comments or UI validation.
- Keep quantity and size quotas out of the CRD schema. Enums, list semantics, required fields, types, and formats are structural and belong there; "at most N items" or "at most N characters" is product policy and is enforced on the write path by the Gateway or the writing controller. See [API Conventions](api-conventions.md#7-schema-validation-boundary).
- Distinguish a valid zero value from an absent value.
- Design numeric wire fields for the full JSON consumer path, not only the Go or database type. JavaScript numbers and generic JSON decoding through `float64` cannot preserve every integer outside `[-(2^53-1), 2^53-1]`. If a new field requires exact values and may exceed that safe range (for example, nanosecond epoch timestamps or large numeric identifiers), represent it as a string with a defined format and validation, or use an existing native string representation such as Kubernetes quantities. Test boundary values through serialization, archive reads, Gateway responses, and clients. A Go `int64` or PostgreSQL `bigint` alone does not guarantee end-to-end precision. Do not change existing numeric fields to strings without an explicit compatibility plan.
- Keep generated code generated; change source definitions and regeneration tooling instead.
- Keep unsupported runtime variants out of stable schemas until an implementation and conformance tests exist.

## 8. Keep API and persistence boundaries explicit

The Kubernetes API is the declaration and active coordination interface. The REST API is a stable business view and operation boundary. Persistence is an implementation of durable business data and querying, not a public contract. Provider protocols are independently versioned boundaries.

- Do not expose database rows or raw stored CR JSON as a long-term public API.
- Keep stable business identity separate from Kubernetes runtime metadata.
- Use Kubernetes resources for active reconciliation, not unbounded business history.
- Support direct Kubernetes API operations where the resource API promises them; correctness must not depend on every request passing through the Gateway.
- Give REST APIs consistent errors, filtering, sorting, and pagination.
- Use stable machine-readable error codes and request IDs without leaking sensitive implementation details.
- Represent long-running cross-component actions as observable asynchronous operations.

## 9. Enforce tenancy and security at trusted boundaries

Tenant is a stable business scope, not merely an arbitrary label and not necessarily a Kubernetes namespace. Namespace placement may be resolved from tenant and cluster context, but must not define tenant identity. RLark does not forbid an upper-layer product or deployment from defining a one-to-one Tenant-to-Namespace mapping; it only avoids making that mapping an invariant of the core model. Such a policy should be implemented through explicit configuration or a resolver so the core remains compatible with one-to-many, cluster-specific, or otherwise evolving placement rules.

- A core resource has one primary owning tenant; sharing requires an explicit binding.
- Tenant and owner metadata are set or validated by trusted server or admission paths.
- Derived resources inherit tenant ownership; downstream controllers do not change it.
- Authentication, authorization, and admission/policy are distinct responsibilities.
- Model authorization as subject, action, resource, scope, and context, with deny as the safe default.
- List filtering does not replace authorization at Get, logs, exec, proxy, terminal, or SSH time.
- Do not trust client-supplied headers, labels, annotations, names, IDs, paths, or tunnel origin as proof of authorization.
- Apply equivalent isolation to Gateway and direct Kubernetes API paths.
- Audit sensitive allow and deny decisions without recording secrets.

## 10. Model lifecycle and capabilities explicitly

Do not collapse independent dimensions into one phase. For example, a node's connection, readiness, schedulability, resource pressure, and lifecycle are distinct.

- Treat infrastructure resources as long-lived; temporary offline state is not deletion.
- Use lease-like mechanisms for high-frequency liveness instead of repeatedly rewriting a large Status.
- Use server time, configurable timeouts, and hysteresis for connection state.
- Advertise runtime, workload, network, storage, operation, and device capabilities explicitly.
- Do not infer all capabilities from a broad runtime type.
- Validate task requirements against available capabilities before dispatch when possible.

Capability declarations should include availability and version where compatibility depends on them.

## 11. Use explicit dependencies and lifecycle

Business logic belongs in testable packages; command entry points should primarily assemble and run components.

- Inject external clients through constructors and small interfaces based on real substitution points.
- Accept `context.Context` for blocking or remote work and honor cancellation and deadlines.
- Validate configuration before starting background work.
- Make background worker start and stop behavior explicit.
- Avoid package globals, hidden service locators, untyped placeholder dependencies, and constructors that start goroutines unexpectedly.
- Do not create speculative abstractions with empty implementations merely to imply future backend support.

Long-running managers should observe drift and self-heal. They should define concurrency and lock ownership clearly and be testable with fake clients or injected clocks.

## 12. Standardize configuration and errors

Long-running components should converge on:

```go
DefaultConfig()
SetupFlags(...)
Validate()
```

- Provide conservative defaults.
- Validate ranges and cross-field relationships.
- Keep configuration values immutable after startup unless the component explicitly supports reload.
- Keep environment-variable interpretation at configuration boundaries.

In Go, wrap errors with operation context and `%w`. Preserve typed error semantics with `errors.Is`, `errors.As`, and `errors.Join`. Do not ignore an error without an explanation. HTTP and RPC boundaries should map domain errors consistently rather than expose arbitrary internal strings.

## 13. Give each observability signal one job

- **Conditions** answer what the resource state is now.
- **Resource events** explain meaningful transitions.
- **Logs** provide diagnostic detail.
- **Metrics** show aggregate health, performance, and capacity.
- **Audit events** record security-relevant actions and outcomes.
- **Traces** connect selected cross-component operations.

Propagate useful request, correlation, tenant, resource, run, task-run, and operation context across components. Do not use unbounded resource IDs, usernames, or error text as routine metric labels. Rate-limit repeated logs and events. Observability failures must not block core reconciliation. See §17 for the canonical log field vocabulary and the metric label contract.

Never put tokens, private keys, secret values, or sensitive environment variables in logs, events, metrics, traces, or errors returned to users.

Keep liveness and readiness separate: liveness answers whether the process must be restarted; readiness answers whether the component can safely accept work.

## 14. Keep the UI typed and layered

- Route business requests through the shared transport and domain API layers.
- Convert wire DTOs into typed page or domain models at a boundary; do not spread `any` through components.
- Extract parsing, normalization, validation, and state-transition logic into pure utilities with focused tests.
- Separate data hooks, form models, and presentation components as pages grow.
- Centralize refresh behavior, pause when hidden where appropriate, cancel stale requests, and prevent older responses from overwriting newer state.
- Install mocks at the transport boundary rather than adding mock branches throughout business components.
- Keep UI and API semantics aligned, but never rely on the UI for authorization or validation that protects the system.

## 15. Test failure and recovery semantics

Tests for controllers and distributed components should cover more than the successful path:

- duplicate reconciliation and lost notifications;
- stale update conflicts;
- restart and reconstruction from observed state;
- partial external success;
- dependency outage and recovery;
- delayed deletion and already-absent resources;
- ownership conflicts and ambiguous legacy objects;
- cache immutability during response normalization;
- cancellation, timeout, and concurrent shutdown;
- tenant and authorization denial paths;
- configuration drift and self-healing.

Prefer fake clients and small injected interfaces for deterministic unit tests, then add integration or conformance tests where behavior crosses a real API boundary.

## 16. Contribution and compatibility gates

All user-visible changes require tests and English and Chinese documentation. Public functions and types need useful documentation. Production code uses structured logging. Follow repository linting, Conventional Commits, and sign-off requirements.

Changes to stable contracts should include the applicable checks:

- CRD schema and old-object compatibility;
- generated clients and manifests;
- protobuf compatibility;
- OpenAPI and route consistency;
- database forward migration;
- provider conformance;
- REST and UI behavior alignment.

## 17. Standardize observability fields and labels

Observability is only useful across components when the same concept is recorded under the same name. A log line from the agent and a metric from the controller that describe the same Task must agree on what the resource is called, so that a query or dashboard can join them. Define the vocabulary once in this section; every component writes it. Existing call sites that predate this rule use inconsistent keys (for example `WithValues("task", req.NamespacedName)` in one place and `WithValues("task", name, "namespace", ns)` in another); new code must follow the canonical names below, and touched call sites should be normalized as part of the same change. Sections §17.3 and §17.4 state the target contract for metrics; existing collectors are migrated incrementally, so a metric definition that predates this rule is not evidence that the rule is optional.

### 17.1 Canonical log field vocabulary

All Go components emit structured JSON through the shared logger in `apps/rlark/pkg/log` (zapr over zap). Every log line carries the encoder fields `level`, `time`, `caller`, and `msg`; component and request identity is added as structured fields. Record the fields below with these exact names — do not invent synonyms (`ns` vs `namespace`, `kind` vs `resource`) and do not omit a field whose value is known at the log site.

| Field | Type | Meaning | Present when |
| --- | --- | --- | --- |
| `component` | string | The binary or long-lived process emitting the line: `server`, `gateway`, `controller-manager`, `agent`, `network-sidecar`, `rlarkadm`, `rlark-upgrade`, `rlark-tools`. Set once at process entry and inherited through context. | always |
| `controller` | string | The resource kind owned by a reconcile loop (`task`, `node`, `job`, `domain`, `workflow`, `addon`). Set in the shared reconcile shell once per pass; helpers must not re-stamp it. | reconciling a resource |
| `operation` | string | The discrete action in progress (`reconcile`, `sync`, `pull`, `push`, `dial`, `renew`, `restore`, `purge`). A closed vocabulary; object identity never goes in the value. | an action is in progress |
| `resource` | string | The canonical Kubernetes kind being acted on (`Task`, `Node`, `Job`). Capitalized kind, distinct from `controller`. | a resource is involved |
| `namespace` | string | Kubernetes namespace of the target resource. | the resource is namespaced |
| `name` | string | Kubernetes name of the target resource. | a resource is involved |
| `agent_namespace` | string | The management namespace a Cluster claims (the agent/cluster ID it authenticates with). It is a field of the Cluster's Spec, not the namespace of the Cluster object, and must never be recorded as `namespace`. | a Cluster or agent identity is involved |
| `tenant` | string | Stable business tenant identity. Never the namespace string when a real tenant ID exists. | known |
| `cluster` | string | Stable data-plane cluster identity. | known |
| `domain` | string | Domain identity for networking paths. | relevant |
| `request_id` | string | Per-request correlation id generated at the entry boundary (Gateway HTTP, SSH handshake, API) and propagated through context. | entry points and the downstream work they trigger |
| `error` | error | On `.Error(...)`, the error is passed as the first argument so logr records it under `error`; structured fields follow. | error logs |
| `duration_ms` | number | Elapsed wall time of a significant operation, in milliseconds. | timing matters |

Rules for applying the vocabulary:

- Identify a resource with **two separate fields**, `namespace` and `name`. Do not use the kind as the field key and do not pack `namespace/name` into a single string: a query filtering by `namespace` must not have to parse a compound value, and the resource kind is carried in `resource`, not in the field name.
- When a line also references a **second** resource, qualify the identity with that resource's kind (and optionally a role), for example `taskName`, `taskNamespace`, `jobName`, `podName`, `managementPodName`. Never overload `namespace`/`name` for the second object.
- Free-form supplementary fields such as `gvk`, `rv`, `target`, or `image` may add context, but they must not stand in for the concepts above (in particular, they must not replace `resource`/`namespace`/`name`).
- `component` is set once at process entry (`log.GetLogger().WithValues("component", "agent")`) and propagated with `log.WithLogger(ctx, logger)` / `log.FromContext(ctx)`. Do not re-add it at every call site. zapr's `WithName` additionally populates the `logger` field; `component` is the queryable contract, and `logger` may remain as supplementary context.
- Carry correlation through context, not by re-stamping fields. Add `request_id` at the entry boundary; every downstream log inherits it from the context logger.
- Put the human-readable summary in `msg` and the machine-joinable facts in fields. `msg` should read identically for the same operation across objects; object identity lives in `namespace`/`name`, never interpolated into the message.

### 17.2 Emit logs by the same rules everywhere

- Use only the structured logger (`logger.Info`, `.Error`, `.V(n).Info`). No `fmt.Printf` to stdout/stderr and no `klog` in production paths; the production encoder is JSON.
- Levels: `Info` for normal lifecycle and decisions; `V(1)` for per-object reconcile progress that is useful at scale but noisy by default; `V(2)` for raw wire or debug detail. `Warn` for recoverable anomalies; `Error` only when a pass failed or an external effect did not succeed.
- On error, call `logger.Error(err, "reconcile task", "namespace", ns, "name", name)` — error first, then fields. Do not `fmt.Sprintf` the error into the message; preserve the typed error chain (`%w`) separately from the log.
- Rate-limit or sample logs from hot loops (packet forwarding, connection tracking). A per-packet `Info` log is a denial-of-service against the log pipeline; use counters and gauges there instead.
- Never emit tokens, private keys, certificate bodies, passwords, credential-bearing connection strings, or raw request bodies that may contain them. Mask at the producer; the shared logger masks credential-bearing field keys before encoding, and `apps/rlark/pkg/logquery/sensitive.go` protects the query/export path, but neither is a license to emit secrets upstream.

### 17.3 Keep metric labels bounded

Prometheus labels are indexes: every distinct combination of label values is a stored time series. A label whose value set grows with the fleet — or with the text an error or user can produce — turns the `/metrics` endpoint into an unbounded memory leak and makes the series unusable for alerting.

- A label value must come from a **closed set declared in code**: an enum, a constant, or a bounded business dimension whose size is known and small. Document the allowed values in a comment next to the metric definition, as `apps/rlark/pkg/controllermanager/controller/metrics.go` does for `controller`/`outcome`/`reason`.
- Forbidden as routine metric labels: resource names, namespaces, UIDs, task/run/operation IDs, raw error strings, free-form user input, fleet-growing hostnames, and any value a user or attacker can make unbounded. Per-object detail belongs in logs and traces; aggregates belong in metrics.
- Use a stable label for the component/subsystem and a closed-set label for outcome, reason, type, protocol, direction, or status. To investigate a specific failing object, first read the metric (which combination is elevated), then read logs filtered by `namespace`/`name`/`operation`.
- A bounded business dimension such as `domain`, `cluster`, or `tenant` may be a label only when the deployment model guarantees a small, slowly growing set — and the metric comment must say so. If the set can grow per-object, move the breakdown to query-time aggregation or to a label drawn from a fixed registry.
- Never derive a label from an error message. Classify failures into a bounded `reason` code (the controller's `Reason*` constants are the model) and record the raw error in logs.

### 17.4 Name and register metrics consistently

- Every metric uses the shared `rlarkmetrics.Namespace` constant (`"rlark"`), never a hardcoded prefix. Build the name as `<namespace>_<subsystem>_<name>[_<unit>]`:
  - `subsystem` — one stable string per package (`controller`, `server`, `sidecar`, `nodeserver`, `tun`, `gateway`, `agent`), not varied per call site.
  - `name` — snake_case, describing what is measured.
  - `unit` — the unit suffix (`_seconds`, `_bytes`); a counter ends in `_total`, a latency histogram in `_duration_seconds`.
- Register collectors through an injected `prometheus.Registerer` passed to the constructor (as the controller does), so tests use a throwaway registry and exactly one place in the process owns publication. Avoid package-level `prometheus.MustRegister` singletons: they cannot be tested in isolation and turn registry collisions into a startup panic.
- Provide a `Help` string on every collector and document label values and the closed set in the adjacent comment.
- Use Histograms with considered buckets (not always `prometheus.DefBuckets`) for latency and size, Gauges for current counts, Counters for monotonic totals. Do not use a Gauge where a Counter plus `rate()` is correct.

### 17.5 Keep signals correlated and distinct

- Generate a `request_id` at each entry boundary (Gateway HTTP, SSH handshake, API request) and propagate it through `context.Context` into logs, and into traces where tracing is wired. The same `request_id` lets an operator follow one request from Gateway to controller to agent.
- Keep the signal roles separate (see §13): a Condition is not a log line, a log line is not a metric, an audit event is not a trace. Do not smuggle per-object detail into Status to make it "observable"; use the right signal.
- Observability failures — a blocked log write, a failing metrics scrape, an unavailable trace exporter — must never block core reconciliation. Degrade gracefully.

## 18. Keep remote endpoints out and keep personal data on the device

- Do not commit remote configuration, telemetry, analytics, or "phone-home" service endpoints into the repository. Any outbound destination must be supplied by the operator through a configuration boundary (flag, config file, environment) whose default contacts no vendor service. Documentation, tests, and sample manifests may use example addresses (`*.example.com`, `localhost`, RFC 5737 documentation ranges); a real vendor or personal endpoint must not be committed.
- Do not collect usernames, device-side user identity, personal hostnames, or other personal information from the data plane for telemetry. Agents report only the operational facts the control plane needs to reconcile and diagnose: resource identity, observed state, health, and bounded metrics. If a datum is not required for operation or diagnosis, do not gather it.
- Do not make usage reporting a hidden built-in behavior. If a deployment needs it, it is explicit, opt-in, documented, and sent to an operator-supplied endpoint.
- Diagnostic collection (support bundle, log export) is operator-initiated and limited to the requested scope. `apps/rlark/pkg/logquery/sensitive.go` masks credential fields on the export path, but masking is not a substitute for not collecting personal data in the first place.
- Enforce this in review and, where practical, with a repository check that rejects committed non-example endpoints and embedded collection of personal fields.

## Agent design checklist

Before implementation, work through the per-change checklist in the repository [`AGENTS.md`](https://github.com/RLinf/RLark/blob/main/AGENTS.md). If those items do not have clear answers, the design is not ready to implement.
