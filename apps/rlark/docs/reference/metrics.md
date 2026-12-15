# Prometheus Metrics

RLark components expose Prometheus metrics on an HTTP `/metrics` endpoint. Every metric name follows `<namespace>_<subsystem>_<name>[_unit]`: `<namespace>` is the shared `rlark` constant, `<subsystem>` is one stable string per package, and `<name>` is `snake_case` describing what is measured. A counter ends in `_total`, a latency histogram in `_duration_seconds`, and a byte counter in `_bytes_total`.

Label values come from closed sets declared in Go source — HTTP method and route template, status, outcome, retry class, reason code, resource kind, phase, and other bounded dimensions. Object names, namespaces, UIDs, task and run IDs, and raw error strings are never used as labels, so the number of series does not grow with the number of objects or with the text an error message can contain. To find a specific failing object, read the metric first and then query logs or traces for the object detail.

The scrape endpoints and the optional Prometheus Operator integration are described in the [Complete Deployment Reference](../deployment.md#111-prometheus-metrics).

## Gateway

Subsystem `gateway`. Exposed on `:8090/metrics`.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `rlark_gateway_requests_total` | Counter | `method`, `path`, `status`, `reason` | HTTP requests handled by the gateway, by HTTP method, matched route template, status code, and closed-set reason (`success` or an error code). |
| `rlark_gateway_request_duration_seconds` | Histogram | `method`, `path` | HTTP request latency. |
| `rlark_gateway_in_flight_requests` | Gauge | `method`, `path` | In-flight HTTP requests. |

## Server

Subsystem `server`. Exposed on `:8888/metrics`.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `rlark_server_proxy_requests_total` | Counter | `target`, `status` | HTTP requests proxied by the server. |
| `rlark_server_proxy_request_duration_seconds` | Histogram | `target`, `status` | Wall-clock duration of a proxied HTTP request. |
| `rlark_server_proxy_errors_total` | Counter | `target`, `reason` | Reverse-proxy errors, by target and classified failure reason. |
| `rlark_server_peer_connections` | Gauge | — | Current peer server connections. |
| `rlark_server_ssh_connections_total` | Counter | `user`, `status` | SSH connections handled. |
| `rlark_server_provider_call_total` | Counter | `provider`, `operation`, `result`, `reason` | Calls to server-side Provider boundaries (SSH relay dial and tunnel connect). |
| `rlark_server_provider_call_duration_seconds` | Histogram | `provider`, `operation`, `result` | Wall-clock duration of one SSH relay Provider call. |
| `rlark_server_provider_health` | Gauge | `provider` | Provider health snapshot: 1 healthy, 0 unhealthy. |

## Controller Manager

Exposed on `:8080/metrics`. The controller manager publishes three name families: `rlark_controller_*` for reconcile passes and outbound Provider calls, `rlark_workload_*` for workload resources, and `rlark_sync_*` for the persistence sync controller.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `rlark_controller_reconcile_total` | Counter | `controller`, `outcome` | Completed reconcile passes, by classified outcome. |
| `rlark_controller_reconcile_failures_total` | Counter | `controller`, `reason` | Reconcile passes that returned an error, by reason code. |
| `rlark_controller_reconcile_duration_seconds` | Histogram | `controller` | Wall-clock duration of a reconcile pass. |
| `rlark_controller_reconcile_retries_total` | Counter | `controller`, `retry_class`, `reason` | Non-error reconcile passes that scheduled another visit, by retry class and reason. Steady-state passes are not counted. |
| `rlark_workload_phase_duration_seconds` | Histogram | `resource`, `from`, `to` | Elapsed time between two consecutive phase transitions on one workload resource; `from` is empty for the first observed phase. |
| `rlark_workload_terminal_result_total` | Counter | `resource`, `result` | Workload resources that reached a terminal phase, by resource kind and terminal phase name. |
| `rlark_workload_node_online` | Gauge | `phase` | Current number of Node objects per phase, recomputed by a periodic scan. |
| `rlark_sync_persist_duration_seconds` | Histogram | `resource`, `result` | Wall-clock time the persistence backend takes to save one latest snapshot. |
| `rlark_sync_finalizer_blocked_total` | Counter | `resource`, `reason` | Times a sync controller could not release its finalizer (snapshot persist failed or finalizer write failed). |
| `rlark_sync_archive_backlog_count` | Gauge | — | Current number of terminal resources waiting to be archived within the TTL window. |
| `rlark_controller_provider_call_total` | Counter | `provider`, `operation`, `result`, `reason` | Calls to control-plane Provider boundaries (persistence, distribution, inventory store). |
| `rlark_controller_provider_call_duration_seconds` | Histogram | `provider`, `operation`, `result` | Wall-clock duration of one Provider boundary call. |
| `rlark_controller_provider_health` | Gauge | `provider` | Provider health snapshot: 1 last probe succeeded, 0 failed. Providers not configured in the process have no series. |

## Node Server

Subsystem `nodeserver`. Exposed on the process `/metrics` endpoint (`:8081/metrics` for the node agent).

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `rlark_nodeserver_connections_total` | Counter | — | Connections accepted on the nodeserver unix socket. |
| `rlark_nodeserver_connections_active` | Gauge | — | Current active connections on the nodeserver unix socket. |
| `rlark_nodeserver_dial_total` | Counter | `type`, `status` | Upstream dials, by type (direct or ssh) and status. |
| `rlark_nodeserver_ssh_reconnect_total` | Counter | `domain` | SSH tunnel reconnections, by domain. |
| `rlark_nodeserver_proxy_request_duration_seconds` | Histogram | `path`, `status` | Wall-clock duration of a nodeserver proxy connection from accept to relay completion. |
| `rlark_nodeserver_proxy_errors_total` | Counter | `path`, `reason` | Nodeserver proxy errors, by upstream path and closed-set reason. |

## SSH Dialer

Subsystem `sshdialer`. This package is linked into the Node Server and Agent processes, so its series appear on the same `/metrics` endpoint as the host component.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `rlark_sshdialer_transport_establish_total` | Counter | `domain`, `status` | SSH transport establishment attempts, by domain and outcome. |
| `rlark_sshdialer_transport_establish_duration_seconds` | Histogram | `domain`, `status` | Wall-clock duration of an SSH transport establishment (dial plus handshake). |
| `rlark_sshdialer_transport_bytes_total` | Counter | `domain`, `direction` | Bytes forwarded through SSH transport channels. |
| `rlark_sshdialer_pool_open_transports` | Gauge | `domain` | Current open SSH transports per domain. |
| `rlark_sshdialer_pool_active_channels` | Gauge | `domain` | Current active multiplexed SSH channels per domain. |
| `rlark_sshdialer_channel_dial_total` | Counter | `domain`, `status`, `reason` | SSH channel dial attempts, by domain, outcome, and classified failure reason. |
| `rlark_sshdialer_transport_reconnect_total` | Counter | `domain`, `reason` | SSH transport reconnect attempts, by domain and trigger reason. |

## Agent

Subsystem `agent`. Exposed on `:8081/metrics` for the cluster agent and the node agent.

| Metric | Type | Labels | Description |
|--------|------|--------|-------------|
| `rlark_agent_tunnel_connect_total` | Counter | `role`, `status` | Agent registration tunnel WebSocket connection attempts, by role and outcome. |
| `rlark_agent_tunnel_connect_duration_seconds` | Histogram | `role`, `status` | Wall-clock duration of a tunnel WebSocket connection attempt. |
| `rlark_agent_tunnel_active` | Gauge | `role` | Current active tunnel WebSocket sessions. |
| `rlark_agent_tunnel_reconnect_total` | Counter | `role`, `reason` | Tunnel reconnect attempts, by role and failure reason. |
| `rlark_agent_provider_call_total` | Counter | `provider`, `operation`, `result`, `reason` | Calls to Agent-side Provider boundaries (image puller runtime). |
| `rlark_agent_provider_call_duration_seconds` | Histogram | `provider`, `operation`, `result` | Wall-clock duration of one image puller runtime call. |
| `rlark_agent_provider_health` | Gauge | `provider` | Provider health snapshot: 1 image runtime reachable, 0 unhealthy. |

## OpenTelemetry Tracing

RLark binaries hook into OpenTelemetry through the OTel-standard `OTEL_*` environment variables. Tracing is **off by default**; operators enable it by exporting `OTEL_EXPORTER_OTLP_ENDPOINT`. When unset the process uses OTel's no-op tracer provider — no outbound traffic, no side effects on log volume.

Tracing is intentionally orthogonal to the Prometheus metrics exposed above; both write their own data plane and do not share storage. This section covers how to enable tracing per component, which spans RLark emits, and how the trace correlates with RLark's structured logs.

### Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | (none) | OTLP gRPC endpoint (e.g. `collector:4317`, `tempo:4317`, `jaeger-collector:4317`). **Set this to enable tracing.** |
| `OTEL_SERVICE_NAME` | — (`server` / `gateway` / `controller-manager`) | Overrides the service name each binary stamps on spans. RLark sets a component-specific default when the var is absent. |
| `OTEL_TRACES_EXPORTER` | `otlp` | Exporter kind; RLark wires OTLP gRPC. |
| `OTEL_TRACES_SAMPLER` | `parentbased_always_on` | Sampler kind. Set `OTEL_TRACES_SAMPLER_ARG=0.1` together with `traceidratio` or `parentbased_traceidratio` to sample down in production. |
| `OTEL_RESOURCE_ATTRIBUTES` | — | Extra `key=value,...` resource attributes stamped on every span (e.g. `env=prod,deployment=rlinf`). |
| `OTEL_EXPORTER_OTLP_HEADERS` | — | Additional gRPC metadata (e.g. `Authorization=Bearer...`). |

The variables listed above are the OTel-standard ones RLark explicitly reads and validates in its bootstrap. Other OTel standard variables (for resource detection, additional propagators, span processors, etc.) are not currently wired — if needed, set them on the collector side rather than relying on RLark to forward them. RLark does not introduce parallel RLark-specific env knobs.

### Spans emitted

**HTTP gateway & server** — each request creates a server span named `METHOD /matched/route` (the matched route template rather than the raw path keeps the UI grouped by endpoint). Attributes cover method, path, status, latency, the RLark request correlation id (`rlark.request_id`), client IP, host, and user agent. The W3C TraceContext and Baggage propagators are registered so upstream systems using OTel can link their spans into RLark's trace.

**Cross-service propagation** — Gateway and Server HTTP entry points extract incoming W3C `traceparent` / `tracestate` headers via `telemetry.GinTracing()`. Outbound, Gateway's HTTP clients that call other RLark services (core archive API, core security API, Agent Kubernetes proxy, Agent pod log proxy) inject the current span context via `telemetry.InjectTraceContext`. Server's own outbound reverse-proxy path does **not** yet inject TraceContext; Gateway is the only RLark component with outbound client injection wired today. The result is a single end-to-end trace across Gateway and Server for UI-initiated workload requests and other synchronous HTTP calls that propagate W3C headers.

Agent does **not** currently wire OTel — trace context injected into gateway-to-agent proxied requests is neither extracted nor turned into spans on the agent, so the trace ends at the Server boundary for agent-proxied paths.

Gateway-to-`kube-apiserver` calls are a hard boundary for OTel. controller-runtime's managed client carries the span context on the `context.Context`, but `kube-apiserver` does not speak OTel trace — it neither forwards `traceparent` headers on watch events nor accepts them on inbound requests. The trace therefore ends at the Gateway when the CRUD call returns; the reconcile that runs later on the Controller-manager (triggered by a Kubernetes watch, by queue requeue, or by resync) starts a fresh root span with no link back to the originating request. RLark does not currently serialise TraceContext or `request_id` into CRD annotations, nor recover them, so there is no bridge across this asynchronous boundary. Kubernetes API requests appear as attributes on the Gateway's submission span, not as separate trace segments on the Controller-manager.

**Controller-manager reconcilers** — every reconcile pass creates a child span named `reconcile/<controller>` with:
- `k8s.resource.group`, `k8s.resource.version`, `k8s.resource.kind` taken from the CRD GVK,
- `k8s.namespace.name`, `k8s.resource.name` from the reconcile request,
- `rlark.controller` set to the shell label (`job`, `cluster`, `node`, `workflow`, `task`, `domain`, `resource-replication`, `orphan-sweeper`, `job-sync`, `task-sync`, `workflow-sync`, `node-sync`, `<kind>-archive`).

Errors inside a reconcile pass mark the span `ERROR` with the classify reason and the Go error captured via `span.RecordError`.

### Correlation with logs

RLark's structured log stamps `request_id`, `trace_id`, and `span_id` together. A typical access log line becomes:

```json
{
  "msg": "HTTP request",
  "method": "POST",
  "path": "/api/v1/rlinf.io/v1alpha1/jobs",
  "status": 201,
  "duration_ms": 142,
  "request_id": "9b3c5a2e-3f4a-4b8e-...",
  "trace_id": "0afd7412b31840f492bc...",
  "span_id": "12f590a3c91ef421"
}
```

Paste `trace_id` into Tempo/Jaeger to drill the Gateway → Server path of a UI-initiated request, or to inspect any synchronous HTTP call that propagates W3C TraceContext headers. `request_id` is also stamped as the `rlark.request_id` span attribute on Gateway and Server spans; it propagates through `X-Request-Id` HTTP headers and `context.Context`, so it can correlate the synchronous HTTP hops between Gateway and Server that the inbound `trace_id` covers.

For Gateway → kube-apiserver → Controller-manager flows (CRUD, Job/Task submission, reconcile triggers), **neither** `trace_id` nor `request_id` survives the asynchronous Kubernetes watch boundary — the Controller-manager reconcile runs later under a fresh root span that carries no reference to the originating user request. RLark does not presently serialise either identifier into CRD annotations. To trace an async reconcile back to its originating request, cross-reference by resource name, namespace, and UID from the Controller-manager's reconcile span attributes, combined with log timestamps.

### Graceful shutdown

Every binary flushes pending spans with a bounded 10-second context on exit. If the collector is unreachable during shutdown RLark logs the flush error and exits — it does not block indefinitely so node liveness probes can still terminate a hung pod.

### Example deployment

```yaml
# Helm values / deployment spec
env:
  - name: OTEL_EXPORTER_OTLP_ENDPOINT
    value: "otel-collector.monitoring:4317"
  - name: OTEL_RESOURCE_ATTRIBUTES
    value: "env=prod,deployment=rlinf"
  - name: OTEL_TRACES_SAMPLER
    value: "parentbased_traceidratio"
  - name: OTEL_TRACES_SAMPLER_ARG
    value: "0.1"
```
