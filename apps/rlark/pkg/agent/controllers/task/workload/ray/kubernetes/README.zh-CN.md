# Ray-on-Kubernetes Workload Adapter

> 本文为英文 [README.md](README.md) 的中文镜像；若有歧义，以英文版为准。

本包是唯一的内置 Workload Adapter。它拥有 Kubernetes 上 Ray 工作负载的渲染、期望对象生命周期声明、更新兼容性与语义观察。它所服务的设计契约记录在 [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../../../docs/developer-guide/runtime-provider.md)。

## Scope

Adapter 只返回声明。它从不执行 Runtime CRUD、写入 Task Status 或访问 Runtime Provider。

Deployment 与 StatefulSet 是这一个注册项内部的载体（carrier）选择；Adapter 不注册 DaemonSet。载体选择边界及其与未来通用 Kubernetes Workload API 的关系归 [task 装配包](../../../README.zh-CN.md)所有。

Job 重启在 Agent 生命周期之外：Job 控制器替换 Task 对象，Agent 只观察它们的常规删除。

Agent 按已验证的 Task 租户和镜像仓库地址选取同一工作负载命名空间中的凭据，未标记的旧凭据属于 `default`。管理面按集群筛选 Delivery，目标数据面将拉取凭据写入租户工作负载所在的命名空间，供 kubelet 解析 Pod 的凭据引用。

## Package map

当前在此实现的职责：

- 判定当前 Kubernetes Task 形态是否可以被实现；
- 清单声明的 Kubernetes 清理生命周期与顺序；
- Workload 拥有的模板变更与工作负载身份，在 Workload 编译期间、渲染期望 Kubernetes 对象之前应用一次；
- 镜像拉取 secrets、PVC 引用与 Ray 资源；
- 声明式的工作负载 SSH 需求，其中 Environment 层拥有 Secret 交付与 Pod 模板挂载；
- 为可识别的 head 与 worker 角色声明一个必需的主 `ProcessDeclaration`；
- 渲染所选的 Deployment 或 StatefulSet 载体，供 Coordinator 与 Runtime Provider 应用；
- 语义观察与 Task phase 投影。

跨域网络注入由 [Environment binding](../../../environment/kubernetes/README.zh-CN.md) 执行，而非本 Adapter。RLark 工具安装与进程监督是由 [`runtime/kubernetes/supervision`](../../../runtime/kubernetes/supervision/README.zh-CN.md) 拥有的强制性 Runtime 工作负载装配设施；Adapter 不请求它们。

## Interactions and contracts

### Task configuration envelope

Workload 语义由 `spec.workload.kind` 与 `spec.workload.version` 选择；任意 JSON 的 `spec.workload.parameters` 由所选 Adapter 严格解码。`spec.workload.carrier` 独立携带 Runtime 特定的载体 `type`、`version` 与任意 JSON `parameters`。Deployment 与 StatefulSet 载体只接受 `{replicas}`。

### Observation contracts

`Info().Observations` 为 Deployment 公告 ReplicaSet owner-chain profile，为 StatefulSet 公告 direct profile。profile 注册表与验证规则参见 [`observation/README.zh-CN.md`](../../../observation/README.zh-CN.md)。

### Reconcile profile selection

每个期望对象选择一个类型化的调和 profile，而不是让 Provider 从其清单（manifest）种类推断更新策略。Adapter 为 Deployment 与 StatefulSet 载体选择 workload projection，为 head Service 选择 Service projection，为引导 ConfigMap 选择 shared-field projection。

### Inventory and cleanup order

Adapter 从冻结的 Task 与实现身份推导出有界清单，按创建顺序声明候选。它在工作负载消费者之前声明 SSH Secret，使工作负载对象先于 Secret 消失。它不声明 PVC 候选：被引用的外部 PVC 不在 RLark 所有权范围内，通用临时（generic ephemeral）PVC 跟随其 Pod 生命周期。

## Key mechanisms

### Node placement normalization

Workload 拥有的模板变更在渲染之前规范化节点放置。`spec.placement.nodeSelector` 是 Kubernetes label 选择器，因此单一值保留在 Pod 模板的 `spec.nodeSelector` 中。

逗号分隔的值表达候选节点列表，这不是有效的 Kubernetes label 值。该变更会移除当前模板上每一个逗号分隔的键——包括由兼容性解码从 Task placement 合并来的值——并追加一个必需的 `nodeAffinity` 条目，其 `matchExpressions` 为每个键包含一个 `In` 要求，值去除首尾空白。键经过排序使期望对象保持幂等，单个共享条目保留了 `nodeSelector` 跨键的 `AND` 语义。`rlark.io/enabled=true` 始终保留在 `spec.nodeSelector` 中。

### Semantic observation

语义观察报告载体自身状态无法表达的载体级失败。Deployment 会在 `status.conditions` 中发布 `ReplicaFailure`；StatefulSet 控制器不发布等价的 condition，`FailedCreate`、`FailedUpdate` 与 `FailedDelete` 仅以 Warning Event 的形式存在于工作负载根对象上。

因此 Kubernetes Runtime Provider 收集定址到被观察对象 UID 的 Warning Event，并将它们作为类型化的 `ObjectCondition` 条目报告在被观察的 Runtime 对象上。Event 收集是观察快照修订的一部分，因此新的失败 Event 会触发状态上报。

Adapter 仅投影那些已知的异常原因，且仅当其自身载体观察仍为 Pending 时，才将其投影为 `Failed` Task phase，消息为 `workload <name>: <detail>`。已经通过自身状态表达失败的载体保留该观察，恢复后的工作负载通过其常规观察状态离开 Pending，而不是锁死在过期的 Event 上。

### Process declarations

对于可识别的 Ray head 与 worker Task，Adapter 恰好声明一个必需的主 `ProcessDeclaration`，运行 `rlark-tools ray-launcher`，并按角色选择类型化的 SSH 端口（head 为 22，worker 为 2222）提供给 SSH Handler。它不声明工具或监督器需求，也不拥有网络配置。

当 Adapter 观察到规范的 Network Environment 时，`ray-launcher` 在用户 prepare 脚本之前启用内置的、感知上下文（context-aware）的 DNS 就绪屏障。不使用外部的 `WAIT_NETWORK_SCRIPT` 钩子。

### Ray bootstrap ConfigMaps

Ray 引导 ConfigMap 使用 RLark 保留的固定名称，并以 `Retain` 生命周期跨 Task 清理保留。约束其更新的 shared-field projection 语义参见 [`runtime/kubernetes/README.zh-CN.md`](../../../runtime/kubernetes/README.zh-CN.md)。

## Design choices

`ray-launcher` 以 Go 实现。prepare 状态跳板（trampoline）与 Ray SDK 集群检查以包内文件嵌入到二进制中，不以 ConfigMap 或挂载脚本的形式交付。用户的 prepare 与 run 脚本仍是显式的 shell 兼容性边界。

## Failure and recovery

Task configuration envelope 中的未知类型、未知版本、格式错误的参数与不受支持的 Runtime 能力，都会在任何 Provider 副作用之前失败。

在可选的用户 prepare 脚本边界之后、任何 Ray stop 或 start 命令之前，`ray-launcher` 验证配置的 Ray CLI 可解析且可执行；CLI 缺失或不可执行使主进程失败。在 head 上，嵌入的 Ray SDK 集群检查出于兼容性考虑是非致命的，但随后的 `ray status` 命令是致命的。在 worker 上，`ray start --block` 启动失败以及之后任何非零的 Ray 退出都使主进程失败；常规进程退出通过 launcher 与监督器保留 Ray 退出码。

### 遗留兼容

`Operations` 适配器仅作为经过测试的兼容性端口保留。生产装配使用本 Ray-on-Kubernetes Adapter，不调用其 `ApplyWorkload` 方法。

## Dependency direction

```text
Kubernetes Task API decode ──► Ray Adapter.Compile
                                   │
                                   ├──► desired Kubernetes objects (Deployment / StatefulSet / Service / Secret / ConfigMap)
                                   ├──► portable Environment requirements + exact PodTemplate mutation targets
                                   ├──► one WorkloadUnit + primary ProcessDeclaration
                                   └──► Info(): inventory, observation contracts, capabilities
```

Adapter 依赖 Runtime 中立的 `execution` 契约与控制器拥有的 Kubernetes 兼容性解码。`execution` 框架与 Kubernetes Provider 都不依赖本包。

## Adding or changing an implementation

在 `apps/rlark` 下验证改动：

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/workload/...
```
