# Prometheus 指标

RLark 各组件通过 HTTP `/metrics` 端点暴露 Prometheus 指标。指标名统一遵循 `<namespace>_<subsystem>_<name>[_unit]`：`<namespace>` 为共享常量 `rlark`，`<subsystem>` 为每个包的固定字符串，`<name>` 为 `snake_case`，描述所度量的对象。Counter 以 `_total` 结尾，延迟直方图以 `_duration_seconds` 结尾，字节计数以 `_bytes_total` 结尾。

标签取值均来自 Go 源码中声明的闭集——HTTP 方法与路由模板、状态、outcome、retry class、reason 码、资源类型、phase 等有界维度。对象名、命名空间、UID、任务与运行 ID、原始错误字符串一律不用作标签，因此时间序列数量不会随对象数量或错误文本增长。要定位某个具体异常对象，应先读取指标，再按对象信息查询日志或追踪。

抓取端点以及可选的 Prometheus Operator 集成，详见[完整部署参考](../deployment.md#111-prometheus-metrics)。

## Gateway

子系统 `gateway`，暴露于 `:8090/metrics`。

| 指标 | 类型 | 标签 | 说明 |
|------|------|------|------|
| `rlark_gateway_requests_total` | Counter | `method`、`path`、`status`、`reason` | Gateway 处理的 HTTP 请求数，按 HTTP 方法、匹配到的路由模板、状态码以及闭集 reason（`success` 或错误码）划分。 |
| `rlark_gateway_request_duration_seconds` | Histogram | `method`、`path` | HTTP 请求时延。 |
| `rlark_gateway_in_flight_requests` | Gauge | `method`、`path` | 处理中的 HTTP 请求数。 |

## Server

子系统 `server`，暴露于 `:8888/metrics`。

| 指标 | 类型 | 标签 | 说明 |
|------|------|------|------|
| `rlark_server_proxy_requests_total` | Counter | `target`、`status` | Server 反向代理的 HTTP 请求数。 |
| `rlark_server_proxy_request_duration_seconds` | Histogram | `target`、`status` | 一次代理 HTTP 请求的实际耗时。 |
| `rlark_server_proxy_errors_total` | Counter | `target`、`reason` | 反向代理错误数，按 target 与分类后的失败原因划分。 |
| `rlark_server_peer_connections` | Gauge | — | 当前对端 Server 连接数。 |
| `rlark_server_ssh_connections_total` | Counter | `user`、`status` | 处理的 SSH 连接数。 |
| `rlark_server_provider_call_total` | Counter | `provider`、`operation`、`result`、`reason` | 对 Server 侧 Provider 边界（SSH relay 拨号与隧道连接）的调用次数。 |
| `rlark_server_provider_call_duration_seconds` | Histogram | `provider`、`operation`、`result` | 一次 SSH relay Provider 调用的实际耗时。 |
| `rlark_server_provider_health` | Gauge | `provider` | Provider 健康快照：1 健康，0 不健康。 |

## Controller Manager

暴露于 `:8080/metrics`。Controller Manager 发布三个名称族：`rlark_controller_*`（reconcile 过程与对 Provider 的调用）、`rlark_workload_*`（业务负载资源）、`rlark_sync_*`（持久化同步控制器）。

| 指标 | 类型 | 标签 | 说明 |
|------|------|------|------|
| `rlark_controller_reconcile_total` | Counter | `controller`、`outcome` | 已完成的 reconcile 过程数，按分类后的 outcome 划分。 |
| `rlark_controller_reconcile_failures_total` | Counter | `controller`、`reason` | 返回错误的 reconcile 过程数，按 reason 码划分。 |
| `rlark_controller_reconcile_duration_seconds` | Histogram | `controller` | 一次 reconcile 过程的实际耗时。 |
| `rlark_controller_reconcile_retries_total` | Counter | `controller`、`retry_class`、`reason` | 非错误但安排了后续访问的 reconcile 过程数，按 retry class 与 reason 划分；稳态（无需重试）的过程不计入。 |
| `rlark_workload_phase_duration_seconds` | Histogram | `resource`、`from`、`to` | 同一业务负载资源两次相邻 phase 变更之间的耗时；首次观测到的 phase 其 `from` 为空。 |
| `rlark_workload_terminal_result_total` | Counter | `resource`、`result` | 进入终态的业务负载资源数，按资源类型与终态 phase 名划分。 |
| `rlark_workload_node_online` | Gauge | `phase` | 当前各 phase 的 Node 数量，由周期性扫描重新计算。 |
| `rlark_sync_persist_duration_seconds` | Histogram | `resource`、`result` | 持久化后端保存一次最新快照的实际耗时。 |
| `rlark_sync_finalizer_blocked_total` | Counter | `resource`、`reason` | 同步控制器无法释放 finalizer 的次数（快照持久化失败或 finalizer 写入失败）。 |
| `rlark_sync_archive_backlog_count` | Gauge | — | 当前处于 TTL 窗口内、等待归档的终态资源数量。 |
| `rlark_controller_provider_call_total` | Counter | `provider`、`operation`、`result`、`reason` | 对控制面 Provider 边界（持久化、分发、inventory store）的调用次数。 |
| `rlark_controller_provider_call_duration_seconds` | Histogram | `provider`、`operation`、`result` | 一次 Provider 边界调用的实际耗时。 |
| `rlark_controller_provider_health` | Gauge | `provider` | Provider 健康快照：1 上次探测成功，0 失败；进程中未配置的 Provider 没有对应序列。 |

## Node Server

子系统 `nodeserver`，暴露于进程的 `/metrics` 端点（节点 Agent 为 `:8081/metrics`）。

| 指标 | 类型 | 标签 | 说明 |
|------|------|------|------|
| `rlark_nodeserver_connections_total` | Counter | — | nodeserver unix socket 接受的连接总数。 |
| `rlark_nodeserver_connections_active` | Gauge | — | 当前 nodeserver unix socket 上的活跃连接数。 |
| `rlark_nodeserver_dial_total` | Counter | `type`、`status` | 上游拨号次数，按类型（direct 或 ssh）与状态划分。 |
| `rlark_nodeserver_ssh_reconnect_total` | Counter | `domain` | SSH 隧道重连次数，按 domain 划分。 |
| `rlark_nodeserver_proxy_request_duration_seconds` | Histogram | `path`、`status` | 一次 nodeserver 代理连接从 accept 到 relay 完成的实际耗时。 |
| `rlark_nodeserver_proxy_errors_total` | Counter | `path`、`reason` | nodeserver 代理错误数，按上游 path 与闭集 reason 划分。 |

## SSH Dialer

子系统 `sshdialer`。该包被链接进 Node Server 与 Agent 进程，其序列与宿主组件出现在同一 `/metrics` 端点。

| 指标 | 类型 | 标签 | 说明 |
|------|------|------|------|
| `rlark_sshdialer_transport_establish_total` | Counter | `domain`、`status` | SSH transport 建立尝试次数，按 domain 与结果划分。 |
| `rlark_sshdialer_transport_establish_duration_seconds` | Histogram | `domain`、`status` | 一次 SSH transport 建立（拨号加握手）的实际耗时。 |
| `rlark_sshdialer_transport_bytes_total` | Counter | `domain`、`direction` | 经 SSH transport 通道转发的字节数。 |
| `rlark_sshdialer_pool_open_transports` | Gauge | `domain` | 当前每个 domain 打开的 SSH transport 数。 |
| `rlark_sshdialer_pool_active_channels` | Gauge | `domain` | 当前每个 domain 活跃的多路复用 SSH channel 数。 |
| `rlark_sshdialer_channel_dial_total` | Counter | `domain`、`status`、`reason` | SSH channel 拨号尝试次数，按 domain、结果与分类后的失败原因划分。 |
| `rlark_sshdialer_transport_reconnect_total` | Counter | `domain`、`reason` | SSH transport 重连尝试次数，按 domain 与触发原因划分。 |

## Agent

子系统 `agent`，集群 Agent 与节点 Agent 均暴露于 `:8081/metrics`。

| 指标 | 类型 | 标签 | 说明 |
|------|------|------|------|
| `rlark_agent_tunnel_connect_total` | Counter | `role`、`status` | Agent 注册隧道 WebSocket 连接尝试次数，按 role 与结果划分。 |
| `rlark_agent_tunnel_connect_duration_seconds` | Histogram | `role`、`status` | 一次隧道 WebSocket 连接尝试的实际耗时。 |
| `rlark_agent_tunnel_active` | Gauge | `role` | 当前活跃的隧道 WebSocket 会话数。 |
| `rlark_agent_tunnel_reconnect_total` | Counter | `role`、`reason` | 隧道重连尝试次数，按 role 与失败原因划分。 |
| `rlark_agent_provider_call_total` | Counter | `provider`、`operation`、`result`、`reason` | 对 Agent 侧 Provider 边界（镜像拉取运行时）的调用次数。 |
| `rlark_agent_provider_call_duration_seconds` | Histogram | `provider`、`operation`、`result` | 一次镜像拉取运行时调用的实际耗时。 |
| `rlark_agent_provider_health` | Gauge | `provider` | Provider 健康快照：1 镜像运行时可达，0 不健康。 |

## OpenTelemetry 追踪

RLark 通过 OTel 标准 `OTEL_*` 环境变量接入 OpenTelemetry。追踪**默认关闭**；运维通过导出 `OTEL_EXPORTER_OTLP_ENDPOINT` 开启。未设置时进程使用 OTel 的 no-op tracer provider — 无出站流量、不影响日志量。

追踪与上文 Prometheus 指标相互独立，各自写入不同存储，本节说明如何按组件开启追踪、RLark 会产出哪些 span，以及 trace 如何与 RLark 结构化日志关联。

### 配置

| 变量 | 默认值 | 说明 |
|------|--------|------|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | （无） | OTLP gRPC 端点（例如 `collector:4317`、`tempo:4317`、`jaeger-collector:4317`）。**设置后开启追踪。** |
| `OTEL_SERVICE_NAME` | —（`server` / `gateway` / `controller-manager`） | 覆盖每个二进制在 span 上打的服务名；未设置时 RLark 写入组件级默认值。 |
| `OTEL_TRACES_EXPORTER` | `otlp` | Exporter 类型；RLark 仅接入 OTLP gRPC。 |
| `OTEL_TRACES_SAMPLER` | `parentbased_always_on` | Sampler 类型；生产建议配合 `OTEL_TRACES_SAMPLER_ARG=0.1` 与 `traceidratio` 或 `parentbased_traceidratio` 进行降采样。 |
| `OTEL_RESOURCE_ATTRIBUTES` | — | 额外 `key=value,...` 资源属性（例如 `env=prod,deployment=rlinf`）。 |
| `OTEL_EXPORTER_OTLP_HEADERS` | — | 附加的 gRPC 元数据（例如 `Authorization=Bearer...`）。 |

上表所列是 RLark 启动时显式读取并校验的 OTel 标准变量。其他 OTel 标准变量（资源检测、额外 propagator、span processor 等）目前未接入——如果需要，应在 Collector 侧配置，而非期待 RLark 透传。RLark 不引入 RLark 专属配置项。

### 跨服务 Trace 传播

Gateway 和 Server 的 HTTP 入口通过 `telemetry.GinTracing()` 从入站请求头提取 W3C `traceparent` / `tracestate`。出站方向，Gateway 调用其他 RLark 服务的 HTTP 客户端（核心归档 API、核心安全 API、Agent K8s 代理、Agent Pod 日志代理）通过 `telemetry.InjectTraceContext` 注入当前 span 上下文。Server 自身的反向代理出站路径**尚未**注入 TraceContext——目前只有 Gateway 接入了出站客户端注入。因此界面发起的工作负载请求以及其他传递 W3C 头的同步 HTTP 调用，可在 Gateway 与 Server 之间形成一条端到端 trace。

Agent **暂未接入** OTel——Gateway 到 Agent 代理请求的 trace context 虽已注入，但 Agent 既不提取也不创建 span，trace 在 Server 代理 Agent 请求的位置终止。

Gateway 到 `kube-apiserver` 的调用对 OTel 是硬边界。controller-runtime 管理客户端把 span 上下文保存在 `context.Context` 中，但 `kube-apiserver` 不支持 OTel trace——它既不会在 watch 事件里转发 `traceparent`，也不会在入站请求里接受它。trace 会在 Gateway 返回 CRUD 响应时终止；后续 Controller-manager 收到 Kubernetes watch、队列 requeue 或定时 resync 触发的 reconcile 会以新 root span 启动，与原请求没有关联。RLark 目前既不会把 TraceContext 也不会把 `request_id` 序列化进 CRD annotation，也不会从 annotation 恢复，因此这条异步边界没有桥接。Kubernetes API 请求作为 Gateway 提交 span 的属性出现，不会拆成 Controller-manager 上的独立 trace 段。

### 产出的 Span

**HTTP gateway & server** — 每条请求创建一个 server span，名称为 `METHOD /匹配到的路由模板`（使用模板而非原始路径，避免 UI 因动态 id 产生过多分组）。属性包括方法、路径、状态码、时延、RLark 请求关联 id（`rlark.request_id`）、客户端 IP、主机和 User-Agent。

**Controller-manager reconcilers** — 每次 reconcile pass 创建子 span，名称 `reconcile/<controller>`，属性包括：
- `k8s.resource.group`、`k8s.resource.version`、`k8s.resource.kind`（来自 CRD GVK）
- `k8s.namespace.name`、`k8s.resource.name`（来自 reconcile 请求）
- `rlark.controller`（shell 标签值：`job`、`cluster`、`node`、`workflow`、`task`、`domain`、`resource-replication`、`orphan-sweeper`、`job-sync`、`task-sync`、`workflow-sync`、`node-sync`、`<kind>-archive`）

reconcile 中的错误会把 span 标记为 `ERROR`，并附带 classify reason 和 Go error（`span.RecordError`）。

### 与日志的关联

RLark 结构化日志同时打出 `request_id`、`trace_id`、`span_id`。典型访问日志：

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

把 `trace_id` 粘贴进 Tempo/Jaeger 可以看到 Gateway → Server 这条端到端同步调用链上的所有 span，或其他走 W3C TraceContext 的同步 HTTP 路径。Gateway 和 Server 的 span 上也会把 `request_id` 写入 `rlark.request_id` attribute，它通过 `X-Request-Id` HTTP 头和 `context.Context` 传播，可用来串联 Gateway 与 Server 之间那些由入站 `trace_id` 覆盖的同步 HTTP 跳跃。

对于 Gateway → kube-apiserver → Controller-manager 这条链路（CRUD、Job/Task 提交、reconcile 触发），**`trace_id` 和 `request_id` 都不会**跨越 Kubernetes watch 的异步边界——Controller-manager 稍后执行的 reconcile 会以新 root span 启动，与原始用户请求没有引用关系。RLark 目前也不会把任一标识符序列化进 CRD annotation。要把异步 reconcile 回溯到它的起始请求，需要用 Controller-manager reconcile span 属性中的资源名称、Namespace、UID 结合日志时间交叉比对。

### 优雅关闭

进程退出时用 10 秒的有界上下文 flush 未发送的 span。Collector 在关闭期间不可达时 RLark 记录 flush 错误并退出——不会无限阻塞，node liveness probe 可以终止挂起的 Pod。

### 部署示例

```yaml
# Helm values / 部署 spec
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
