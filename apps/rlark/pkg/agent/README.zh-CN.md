# Agent Startup and Role Supervision

Docker node 模式可显式启用 UniversalPod 执行 preview，装配 Server 限域访问、共享
Runner 和本机 Driver，不读取 Task Spec 重新编译。执行 worker 与心跳分离，释放或
替换会话前取消并等待退出。Raw 不提供执行，详见 [英文文档](README.md)。

> 本页描述数据面 Agent 入口包：类型化启动配置、角色构建、隧道监督与本地 HTTP 接口面。英文版 [README.md](./README.md) 为权威版本；若有歧义，以英文版为准。

本目录包含数据面 Agent 的入口点：类型化启动配置、角色构建、隧道监督以及本地 HTTP 接口面。该实现所服务的设计契约记录在 [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../docs/developer-guide/runtime-provider.md)。

## Scope

Agent 将环境变量、文件和 CLI 输入一次性解析为类型化配置，然后构建所选模式需要的角色。它不支持 Runtime 热切换或 Raw Driver；Docker Driver 要求显式启用 preview。

规范化的 `kubernetes` 映射到现有的 `Kubernetes` AgentType、Provider kind 和 claimant 作用域。持久化的 Runtime 选择器从不被转为小写。`cluster`+`external` 与 `cluster`+`embedded` 构建同一套单一的 Kubernetes Task 装配，并注入可信执行选项。`node`-only 模式没有 Task 装配和 assignment controller；embedded 节点服务独立于 cluster 的 leadership 运行，共享同一个 cancel/join 边界。

## Package map

| File / package | Responsibility | Must not do |
| --- | --- | --- |
| `config.go`, `config_load.go` | 将 CLI、文件和环境变量输入解析为一份类型化启动配置 | 在每次 reconcile 时重新读取输入，或将枚举可识别当作能力 |
| `startup.go` | 编排本地预检、bootstrap 注册、管理面预检以及角色的 Build/Setup | 在所有业务角色完成 Build/Setup 之前启动 worker |
| `agent.go`, `cluster_agent.go`, `node_agent.go` | 为所选模式构建角色集合 | 让一个角色依赖另一个角色的 leadership 状态 |
| `tunnel.go` | 监督 Server 的 WebSocket/remotedialer 隧道 | 依赖 `Serve` 能观察到 context 取消 |
| `supervisor.go` | 在致命错误时取消并 join 各角色的 supervisor | 重放清理命令，或在退出时放弃持久化 Workload 的所有权 |
| `local_http.go` | 提供节点本地的健康与指标端点 | 充当认证或授权边界 |

## Interactions and contracts

### Startup field consumption

每组启动输入都恰好有一个消费边界：

| Input group | Current consumer / boundary |
| --- | --- |
| mode、node-startup、agent-type | Agent 监督与角色选择；显式类型化映射保留 eligibility/claimant Kind |
| Server 端点、TLS 凭证/信任 | 公共 Server 客户端、管理 API 和各角色的隧道；证书 namespace 提供管理作用域，而非 kube-namespace 或节点名 |
| kubeconfig/master/in-cluster、QPS/burst/timeout | 共享的本地 Kubernetes 客户端配置；cluster 的 direct/cache 客户端与 proxy、node 的事件/预拉取读取 |
| image、tensorboard-image、sidecar-containers | cluster 的单一类型化 Task 装配输入；启动时冻结，从不从 Task 或每次 reconcile 的环境中读取。`--sidecar-containers` 在启动时解析为一个类型化能力，因此自动模式只查询一次数据面 API Server 版本，而不是每次 reconcile 都查询 |
| controller workers、Task resync、Pod sweep/TTL | cluster 控制器；历史共享标志在 node-only 模式下被接受但不使用 |
| node-name、NodeServer socket/drain、SSH/direct 路由、kubelet 目录 | node/embedded 本地服务；配置的名称不是认证凭据 |
| image-pull-enabled、containerd socket/namespace | node/embedded 预拉取器；不会启用 Docker Workload Driver |
| metrics 绑定地址 | cluster manager 或独立 node；embedded node 使用其单独的地址 |
| leader-election、key、participant ID | 仅解析配置。当前 Agent manager 接线不消费它，也未实现任何选举行为；安装器输出不是选举已生效的证明 |

Embedded 模式对两个角色使用同一个本地 API 和同一个由证书派生的作用域。它保留现有的共享协调行为，不建立多节点 owner/fencing 协议。

## Key mechanisms

### Docker/Raw 节点服务组合

Linux Docker/Raw node 模式使用独立认证服务循环，不构建 Kubernetes 客户端、
NodeServer 或业务执行装配；凭据要求显式 NodeOnly 集群。标签和注解分别使用私有持久化
与进程锁，后端探测只读且不授予执行能力。完整的权限拒绝、重试、文件归属／
权限限制、原子写入和失败恢复合同以[英文说明](README.md)为准。

### Startup sequence

`startup.go` 将本地预检、bootstrap 注册和管理面预检分开：

1. 本地读取在打开任何连接之前运行。
2. `runWithRegistration` 监督第一个角色隧道，并等待 WebSocket 升级成功。Server 在升级之前注册 namespace、ServiceAccount 和 RBAC。
3. 随后的管理面读取在一个截止时间内重试与传播相关的拒绝、资源缺失和 API 不可用错误。
4. `buildRoles` 构建角色。

本地检查、注册等待和管理面检查各自有 30 秒的截止时间。所有业务角色在 worker 启动之前完成 Build 和 Setup，bootstrap 隧道在整个执行过程中保持受监督。

Cluster 的 Build 安装控制器但不启动 manager。Node 的 Build 准备带作用域的 informer 依赖，但不启动 watch、不打开 Runtime 连接；Run 在另一个 30 秒截止时间内注册 handler 并同步 informer。

### 普通 Job 容器收尾

cluster 角色仅在解析出的 `NativeSidecarContainers` 为 false 时注册独立的本地
`pod-signal` 控制器，当前配置为 `batch/v1 Job`。该判断通过
`SignalControllerConfig.Enabled` 传入，原生 sidecar 模式不注册控制器。
同一启动能力决定 Task lowering：auto 按 API Server 版本解析，disabled 强制降级；
legacy `KUBERNETES_SUPPORT_SIDECAR_FEATURE=false` 仅在 auto 模式下选择 disabled，
显式 enabled 优先于 legacy 开关。原生模式下也不处理已有普通容器 Pod。
符合条件时，所有非 main 普通容器都按跟随 main 收尾的辅助容器处理，不协调
需要独立完成的工作容器。管理 Pod 状态上报不阻塞收尾；原生 init sidecar 和
StatefulSet / Deployment 不参与。

`controllers/pod/signal.go` 在目标筛选入口忽略 RLark Task 注解不完整的 Pod，
不查询管理 Task；适用条件和容器状态判断集中在目标筛选中，
与 owner / Task 所有权验证分开。owner 读取与 GVK / UID 验证复用
`ObservationProfile.OwningRoot`，使用 `PartialObjectMetadata`；Pod、owner 和管理
Task 身份必须匹配当前 Agent 作用域；先验证 Task claim，不属于当前 Agent 时不读取
本地 owner。只处理未删除、`Never`、私有 PID namespace
的 Pod；main 当前已终止后，仅通知 `spec.containers` 中仍 Running 的非 main 容器。

`controllers/pod/signal_exec.go` 通过 `pods/exec` 执行固定的
`sh -c 'kill -TERM 1'`，单次超时十秒，完整保存 stderr，不截断。镜像必须提供 `sh` / `kill`；
Agent 需要本地 Pod / Job 读取、`pods/exec create` 和管理 Task 读取权限。每次发送前
重新获取 Pod，复核 UID / resourceVersion；任何更新（包括无关元数据）都推迟本轮
剩余通知，下一轮重新验证。exec 没有 UID / resourceVersion 前置条件，仍有残余竞态。
单个目标失败不阻塞其他目标；失败时仅返回聚合错误，由 controller-runtime 退避重试，
无错误时才在两秒后重新观察。程序自行处理 TERM
和退出码，不自动 KILL、不强制成功、不修改 Pod / Job 状态。真实低版本集群完成行为
仍需端到端验证。

### Cluster upgrade pull controller

cluster 角色在 Build 期间安装 `ClusterUpgradeJob` 拉取控制器，使用规范的 API Runtime kind（`Kubernetes`）和由证书派生的管理作用域。管理面预检在 `cluster`+`external` 与 `cluster`+`embedded` 下包含该资源，`node`-only 下不包含。Server 注册在 bootstrap 握手成功之前授予其读取和 Status 权限。基于 DeployConfig 的升级是独立的发布机制，既不是 Agent 启动文件的重新加载，也不是受管节点组合。

## Failure and recovery

- 管理面预检在其截止时间内重试与传播相关的拒绝、资源缺失和 API 不可用错误，而不是在第一次读取失败时就终止。
- 准备阶段失败会取消并 join bootstrap 隧道，但不会回滚 bootstrap 期间创建的注册对象。
- 角色出现致命错误时，supervisor 取消并 join 各角色 supervisor；退出时不重放清理命令，也不放弃持久化 Workload 的所有权。
- 隧道取消会主动关闭 WebSocket，从而中断空闲的 mux accept 和被阻塞的传输 I/O。每连接的取消 worker 在每次连接退出时都会被 join。

## Dependency direction

```text
CLI / file / environment inputs
        │
        ▼
 typed startup configuration ──► role construction (cluster / node / embedded)
        │                                   │
        ▼                                   ▼
 bootstrap tunnel supervision        Build ──► Setup ──► manager start
```

启动配置单向流入角色构建。角色从不再次读取原始输入，也没有角色观察另一个角色的 leadership 状态。

## Adding or changing an implementation

修改本包后，在 `apps/rlark` 下执行以下测试验证：

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/...
```
