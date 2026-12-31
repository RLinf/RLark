# Kubernetes Task Controller and Assembly

> 本文为英文 [README.md](README.md) 的中文镜像；若有歧义，以英文版为准。

本目录包含生产环境的 Kubernetes Task 装配（wiring）：assembly 构建、Task pull controller、carrier 兼容性解码，以及 observation/environment/runtime 子树。其服务的设计契约记录在 [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../docs/developer-guide/runtime-provider.md)；其消费的 Runtime 无关框架记录在 [`pkg/execution/README.md`](../../../execution/README.md)。

## Scope

本目录树只拥有 Task 执行装配。它不拥有 node-agent 服务、跨集群网络，也不拥有 Node/Pod 上报。单 Runtime 装配并不意味着每个集群只有一个物理 Node，也不意味着每个 Host 都有本地后端。Docker 和 Raw workload runtime 尚未实现；工厂及其测试夹具都不会宣告支持它们。

## Package map

| 包 | 职责 |
| --- | --- |
| `assembly_kubernetes.go` | `BuildKubernetesTaskAssembly`：生产环境 Kubernetes Task 装配入口 |
| `controller.go`、`pull.go`、`resync.go`、`trigger.go`、`push_runtime.go` | Task pull controller、周期 resync 扫描与 trigger 桥接 |
| `dispatch.go`、`lifecycle_kubernetes.go`、`execution_kubernetes.go` | 由 Runtime 中立 Host 分发的 Kubernetes Lifecycle 决策 |
| `api/`、`compatibility/`、`kubernetes/` | 当前 Kubernetes Task API 的解码、旧版 Agent 所建对象的所有权证明、历史 carrier 所有权恢复，以及 Kubernetes reconcile profile ID 与投影辅助函数 |
| [`workload/ray/kubernetes/`](workload/ray/kubernetes/README.md) | 唯一的 Ray Workload Adapter：期望对象、carrier 选择与阶段投影 |
| [`environment/kubernetes/`](environment/kubernetes/README.md) | 网络、SSH、TensorBoard 与共享内存 Environment handler |
| [`runtime/kubernetes/`](runtime/kubernetes/README.md) | Kubernetes `runtime.Provider`、reconcile profile 执行器、unit lowerer，以及 [`supervision/`](runtime/kubernetes/supervision/README.md) |
| [`observation/`](observation/README.md) | 作用域化的 observation source、push reconciler 与 owner-chain profile |

## Interactions and contracts

### 借用的依赖

Client、Scheme 与 RESTMapper 是借用的；REST 配置是复制的。装配运行期间不得重新配置这些依赖。

受信镜像与已解析的原生 sidecar 能力在 Agent 启动时固定，并作为类型化值传入；Build 不读取环境变量。在 metadata 与 RBAC preflight 之前，Build 会拒绝为空或空白的受信 RLark 镜像（`Execution.Image`，由 `--image` 提供）与 TensorBoard 镜像。RLark 镜像提供必需工具以及可选的网络与 SSH 设施；不会隐式添加默认镜像。

### Observation 作用域

生产 Kubernetes 装配从管理面 Task 的租户 ID 解析数据面命名空间。认领时固定租户身份，暂停和删除时继续使用该身份。Runtime 和 Ray Adapter 按相同规则放置负载、Service、SSH Secret 与进程监督 ConfigMap。创建前先验证命名空间，清理时核对现有命名空间归属记录。旧共享命名空间中仍有对应或归属不明的 Task 对象时，执行和认领释放会等待运维完成[维护窗口迁移](../../../../docs/zh/admin-guide/upgrade.md)。

Agent 核对 Task 的 Job UID 标签、父对象 UID 和名称与 Job 控制器引用一致后，才把引用中的名称写入 Pod 模板的 `rlark.io/management-job-name`。模板自带的值会被清除。归属信息缺失或冲突时，Pod 不带用于[采集历史日志](../../../../docs/zh/deployment.md)的 Job 归属标记。

生产 observer 跨命名空间监听带租户标签的根对象和 Pod，每个 Runtime 和管理命名空间拥有独立缓存。采信事件前会核对管理面 Task UID、租户目标命名空间和该命名空间的归属记录。使用固定命名空间的装配只监听指定命名空间。Pod 与 Node 上报有独立缓存。

构建任何 observer 之前，工厂先解析所有 root 与依赖映射及 profile，然后在共享的 30 秒截止时间内执行 `SelfSubjectAccessReview`：root 的 `get/list/watch`、按需的 Pod `get/list/watch`，以及中间对象的 `get`。中间对象直接读取，不加入缓存。observer 不授予或生成 RBAC，也不请求 root `/status` 写权限；运维方必须提供相应 Role 或 ClusterRole 以及创建 self-access review 的权限（Kubernetes 默认 basic-user 授权通常已包含后者）。source 在任何 runnable 加入 manager 之前构建完成。

基于该作用域构建的 observation 平面——source、push reconciler 与 owner-chain profile——见 [`observation/README.md`](observation/README.md)。

### Task trigger 与状态发布

控制面会把聚合后的镜像拉取进度以 status-only Task Update 的形式重新发布。Task pull controller 只把这类 Update 当作唤醒信号：`controller.go` 中的 `taskDesiredStateChanged` 仅在 UID、generation、deletion-timestamp 是否存在、labels、annotations 或 finalizers 发生变化时才合并 desired-state hint。因此持续的状态重新发布不会强制触发全量 reconcile，也不会饿死定向 Runtime observation。

定向 observation 路径（`dispatch.go`）与全量 reconcile（`execution.go` 中的 `kubernetesWorkloadStatusIntent`）都会把观测到的 workload 阶段、消息与已观测 Node 投影为 `StatusIntent`，因此无论 reconcile 走哪条路径，观测到的状态变化都会被上报。

这些拉取进度的节点侧生产者见 [`pkg/agent/imagepull/README.md`](../../imagepull/README.md)。

### 部署约束

同一管理命名空间与 Agent Kind 下的 Kubernetes Task 执行副本必须连接到同一个数据面集群。不同的 Kubernetes 执行环境需要不同的逻辑 Agent 管理作用域。这是部署要求；系统不会自动强制后端身份一致。

## Key mechanisms

### Assembly 构建

`BuildKubernetesTaskAssembly` 构建一个默认 `kubernetes` Runtime，复用现有 Host Bundle 与共享实现注册表，并在返回可用装配之前构建作用域化的 observation runner 与管理面 Task resync。

Build 可以在 30 秒上下文截止时间内检查 metadata、REST 映射与 observation 权限。self-access review 是授权查询，不是 workload 写操作。Build 不注册 manager runnable、不启动 LIST/WATCH worker、不写 Task claim 或 Status，也不创建或删除 workload。

observation controller 名称只在单个 runner 内唯一，作用域哈希为 6 字节（48 位）。非托管 observer 在其 observation 组内校验名称，而不是在构建期间占用进程级全局 controller 名称，因此未安装的构建不会污染后续 Build。

更底层的独立构造函数是内部实现与测试接缝，不是生产装配 API。

### Setup 与生命周期

`Setup` 在两个 manager 启动之前，一次性地把 Task pull controller 与 resync 安装到管理面 manager，把一个 observation runner 安装到本地 manager。它守护的是单个装配实例而非多个不同装配；为同一作用域并发安装多个装配不是受支持的生产组合。重复的 Setup 尝试会被拒绝。

manager 与 Agent errgroup 拥有启动、上下文取消与等待 worker 退出的职责。没有独立的 assembly Stop，也没有动态 Runtime 注册表。停止 Agent 不会删除 workload，也不会释放 Task finalizer。

### Carrier 选择

Deployment、StatefulSet 与 BatchJob 是唯一 Ray Adapter 注册内部的 carrier 选择，而不是独立的 Workload 选择项。未来的通用 Kubernetes Workload API 需要独立的公开契约与能力设计；当前的 carrier 判别字段不是那种支持。

### BatchJob 完成与 TTL

Kubernetes 负责原生 Job 和从属 Pod 的 TTL 回收；Task 拥有的辅助资源保留到 Task cleanup。carrier 为 `rlinf.io/kubernetes-batchjob/v1`。Ray Kubernetes Adapter 解析 `parameters.ttlSecondsAfterFinished`：未传时在原生 Job 上设置 3600 秒，显式非负值覆盖该默认值，`0` 允许立即回收，负值在任何对象被应用前以 `InvalidArgument` 编译失败。

TTL 只在原生 Job 上报 `Complete=True` 或 `Failed=True` 终态条件后开始计时，而不是某个 Pod 退出时。因此一个 Pod 已退出而 sidecar 仍在运行的 Task，会同时推迟完成与回收。

用户侧的保留时间与日志导出说明见[任务指南](../../../../docs/zh/user-guide/jobs.md)。

`kubernetesLifecycle.BeforeReconcile` 对处于 `Succeeded` / `Failed` 且 `status.observedGeneration == metadata.generation` 的 BatchJob Task 返回 `LifecycleWait`，不进入 Runtime 准备与执行。`fastCandidate` 使用同一判断并将终态 Task 交回 Host，保留原生 TTL 回收或 Agent 重启前已上报的结果。Host 删除、suspend 与 Node Drain 清理保持原有优先级。显式 Job 重启创建新 Task UID；Runtime 中立的 Host 不包含 BatchJob 终态特例。

BatchJob 仅在原生 Job 出现 `Complete=True` / `Failed=True` 条件时上报终态。Pod 和 workload-root 故障保留为 `Pending` / `Running` 的诊断，避免可恢复故障触发终态保护。TTL 不确认结果送达，因此 Agent 离线超过保留窗口可能丢失最终观测。

### BatchJob 配置替换

Adapter 为 BatchJob workload 声明 `UpdateDeleteAndCreate`。Coordinator 与 `UpdateReplace` 共用删除后观测流程：请求删除、确认旧对象不存在，再创建期望对象。Provider 接受删除请求不代表删除完成。同步到非终态 Task 的变更在同一 Task UID 下替换原生 Job；显式 Job 重启则删除 Task、等待清理，再创建新 Task UID。

对 `WorkloadReconcileProfile` 与 `UpdateDeleteAndCreate` 的组合，Kubernetes comparator 比较对象记录的 `ExecutionRevision` 和 Coordinator 的期望 revision，不依赖 Kubernetes 资源种类。revision 记录 Runtime/workload 身份以及编译计划、执行计划和绑定摘要，不是实际原生 spec 的哈希。因此，辅助资源或 Environment 绑定等计划变更也可能触发 workload 替换。其他 profile/mode 组合保留 profile registry 或 JSON 比较。

未进入删除且有效 revision 相同的对象，不因服务端 metadata、status 或默认值触发替换。revision 缺失、格式无效、不匹配，或对象已进入删除时，需要替换。取舍是：记录 revision 未变的原生资源直接修改不会自动修复。revision 不证明所有权，Provider 的所有权与 UID 校验仍是独立边界。

BatchJob 替换期间，Task 状态投影上报 `Pending`，不把旧 Job 的终态归给新配置。正在删除的 Job root 不走快速观测，确保替换继续推进，而不是保留过时结果。

### BatchJob Sidecar 兼容

原生 sidecar 能力不可用时，[Runtime sidecar lowerer](runtime/kubernetes/README.md#sidecar-container-lowering) 将可重启 init container 转为普通 container。普通长驻 sidecar 可能阻止 BatchJob 完成及 TTL 回收；当前不会自动拒绝这一组合。集群要求和 Head 别名用法见[任务指南](../../../../docs/zh/user-guide/jobs.md)。

## Failure and recovery

manager 注册不是可回滚的事务。任何 Setup 错误都会中止 Agent 启动：丢弃失败的装配与 manager 并重启 Agent，而不是运行部分安装的配置。

在 observation preflight 期间，权限被拒、授权结果不确定、映射错误或 API 失败都会中止启动，因此 setup 错误在 manager 启动前就是致命的。启动之后，缓存或 worker 失败会取消整个 observer 组，取消会关闭所有 source。

### 遗留兼容

`api`、`compatibility` 与 `kubernetes` 目录树有意归 controller 所有，而不属于 Runtime 中立的 `execution` 框架，因为它们编码了 Kubernetes 特定且版本特定的知识：

- 当前 Kubernetes Task API 的解码；
- 旧版 Agent 创建对象的所有权证明；
- 历史 carrier 所有权恢复；
- 升级期间需要的 Kubernetes reconcile profile ID 与投影辅助函数。

profile 执行器及其不可变注册表归 Runtime 所有。该兼容树是迁移债务，不是稳定扩展面。一旦受支持的升级路径不再需要读取或接管那些遗留对象、公开 Task API 不再需要兼容 carrier 选择器，它就可以移除。新功能不得为了方便在这里添加契约。

## Dependency direction

```text
Agent startup (typed trusted options)
        │
        ▼
BuildKubernetesTaskAssembly ──► execution/host.Bundle ──► Coordinator
        │                                                     │
        ├──► Ray Workload Adapter ◄───────────────────────────┤
        ├──► Environment handlers ◄───────────────────────────┤
        ├──► Kubernetes runtime.Provider ◄────────────────────┘
        └──► scoped observation runner ──► trigger hints
```

Coordinator 通过 Runtime 注册时注入的 comparator 获得 Runtime 特定的对象比较能力。Kubernetes comparator 对 workload delete-and-create 使用执行 revision 比较，其余类型化 profile 委托给期望对象校验与 Provider Apply 共用的不可变、Runtime 所有的执行器注册表。Coordinator 不了解 Kubernetes 资源种类，也不导入兼容树。

## Adding or changing an implementation

注册一个 GVK 并不会使任意 CRD 变得可执行。仍然需要兼容的 Adapter、经过校验的 Runtime profile 和能力、显式的 RBAC、放置（placement）以及所有权契约。默认 Agent 不会仅仅因为远端 Adapter 的 gRPC observation metadata 受支持，就从配置中选择它们。请遵循 [`pkg/execution/README.md`](../../../execution/README.md#adding-or-changing-an-implementation) 中的检查清单。

在 `apps/rlark` 下验证改动：

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/...
```
