# 节点执行作用域访问（概要）

英文 [README.md](README.md) 为权威合同。本包将可信 Store 适配为绑定 session 的 `NodeAccess` 和
`Authority`，并提供显式挂载的私有 HTTP handler/client；不实现注册、第二套 session 协议或生产 Agent 装配。
生产证书/Lease 与执行策略适配尚待接入；测试注入 session resolver 和独立 backend。

可信装配固定 session ID、Tenant/Cluster/Node 身份及 Runtime。resolver 每次访问校验当前权威状态，
session、Cluster UID、Node UID 或 Runtime 改变即拒绝，不隐式接管。session ID 在本包是身份而非 bearer token，
凭据留在 resolver，不进入分配记录。List 只返回本节点实例的 Runtime 目标；Get/Publish 独立校验归属，读取后重查 session。

有效 session 不授予执行权限。Execute 与 Cleanup 是默认 false 的独立当前授权，Check 校验停止意图与动作，
观察发布也要求对应权限。撤销启动权限不必撤销清理权限；不可调度规则由可信放置/策略适配负责，不从健康推断。

Publish 只接受观察及 CAS 前提，不接受整个 Assignment；重读作用域、校验分配 UID/目标版本/resourceVersion，
忽略节点时间戳，以服务端时间校验并发布。旧 token 的重复/迟到发布冲突；运行目标的 absence 不确认清理。
替换 session 需重新绑定访问对象，重建 Node 不继承旧目标，重建 Cluster 使用不同 key 空间。不实现迁移或记录接管。
权限校验不构成与 session 或 backend 的事务/fencing。

私有 HTTP 协议在显式选择的前缀下提供 `/v1/targets`、`/v1/target?key=...`、`/v1/check` 和
`/v1/observation`。AccessFactory 每次认证请求并返回绑定访问；客户端依赖注入 transport 负责 TLS、凭据和超时。
目标响应单独携带 resourceVersion，客户端完整校验目标；写请求拒绝未知字段/多余 JSON，大小限 1 MiB。
错误只返回领域 code，不泄露底层消息，取消保留错误链。HTTP 仅供隔离测试，部署必须提供认证保护传输。
生产 Server 路由/CLI 尚未启用该协议，测试认证不证明真实证书/Lease 验收。

核心不反向依赖本 shim，构造器不做 I/O。从 `apps/rlark` 运行 `go test -race ./pkg/agent/execution/...`。
跨层测试在 `kubernetesstoreshim`，包含实际 Host/Coordinator；不证明生产认证或真实 backend 支持。
