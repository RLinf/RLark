# Kubernetes Runtime Provider

> 本文为英文 [README.md](README.md) 的中文镜像；若有歧义，以英文版为准。

本包实现 Kubernetes `runtime.Provider`：对象解析、reconcile profile 执行器、workload 装配与 unit lowerer。其服务的设计契约记录在 [`apps/rlark/docs/developer-guide/runtime-provider.md`](../../../../../../docs/developer-guide/runtime-provider.md)。

## Scope

Provider 是 Task 执行中唯一执行 Kubernetes CRUD 的组件。它从不决定 workload 形态，从不读取 Task API，也从不写 Task Status。

Provider 诚实地呈现 Kubernetes 能力：它不宣告 Docker 或 Raw 支持，也不接受其 reconcile profile 无法执行的期望对象。

## Package map

| 区域 | 职责 |
| --- | --- |
| Provider | 对声明的 GVK 进行 Resolve、Apply、Delete 与 Runtime 对象观察 |
| Reconcile profile 执行器 | 带版本更新投影的不可变注册表 |
| Workload 装配 | 从受信 tools 镜像重建容器入口点；参见 [`supervision/`](supervision/README.md) |
| Unit lowerer | 将可移植的 `WorkloadUnit` 与 `ProcessDeclaration` 值转换为容器字段 |

## Interactions and contracts

### 规范元数据

Provider 在它创建的每个对象上写入规范的所有权与执行修订元数据。任何接管、变更或删除之前都要求所有权证明；参见 [`pkg/agent/execution/README.md`](../../../../execution/README.md#canonical-identity-and-ownership)。

### PVC 处理

被引用的外部 PVC 不在 RLark 所有权之内，Provider 从不创建或删除它们。通用临时（generic ephemeral）PVC 跟随其 Pod 生命周期，不作为 inventory 候选声明。

## Key mechanisms

### Reconcile profile

每个期望对象选择一个类型化的 reconcile profile。profile 包括：

| Profile | 使用者 | 更新语义 |
| --- | --- | --- |
| Workload 投影 | Deployment、StatefulSet carrier | 投影受管 workload 字段，保留服务器默认字段 |
| Service 投影 | Ray head Service | 投影受管 spec 字段，保留已分配的集群状态 |
| 共享字段投影 | Ray bootstrap ConfigMap | 只投影 RLark 拥有的键，保持外部键不变 |

### Pod 字段默认值

Workload 投影保守地保留已默认化的 Pod 字段，而不是在每次 Apply 时重置。投影为 `restartPolicy`、`dnsPolicy` 与 `schedulerName` 携带显式值，使渲染的期望对象与 API server 存储的内容一致，从而让未变更 Task 的重复调和成为无操作。

### Sidecar 容器降级

Unit lowerer 是对声明的 unit 与注入的 `Capabilities` 值的纯函数，自身不做任何探测。当 `Capabilities.NativeSidecarContainers` 为 true 时，保留 Adapter 声明的 restartable init container；否则会把声明的 Pod 或 PodTemplate unit 中的每个 restartable init container 降级为普通 container——因为不认识 `Container.restartPolicy` 的 API Server 会在解码时静默丢弃该字段，使声明的 sidecar 变成永不结束的 init container。

降级时把 `restartPolicy` 为 `Always` 的 init container 识别为 sidecar，清除该字段，并按声明顺序追加在已有普通 container 之后；没有 restart policy 的 init container 保持原有位置与相对顺序。sidecar 名称与普通 container 冲突时返回 conflict fault，而不是静默覆盖；不含 restartable init container 的 unit 保持原样，使重复调和仍为无操作。

`Capabilities` 由本包的 `ResolveCapabilities` 依据 `--sidecar-containers` 模式解析：显式 `enabled` 与 `disabled` 直接返回，`auto` 则通过 `ServerVersionDiscoverer` 读取数据面 API Server 版本。默认实现经本地 REST client 发起 `GET /version`，因此该读取遵循调用方 context 并受显式探测超时约束；context 已取消时在发出请求前即失败。cluster Agent 在装配时完成一次解析并注入结果，运行时不会按 Task 重复探测。三种模式的对外契约、`auto` 的能力边界以及已废弃的 `KUBERNETES_SUPPORT_SIDECAR_FEATURE` 覆盖项，见 [Agent sidecar containers mode](../../../../../../docs/reference/configuration.md#agent-sidecar-containers-mode)。

### 辅助对象接管

Adapter 以 RLark 保留的固定名称声明的对象，在 Task 的 inventory 作用域内按精确名称匹配。Ray head Service 就是这样的精确名称辅助候选：当名称与 inventory 作用域匹配且所有权可证明时被接管，使旧版 Agent 创建的 Service 在升级后仍可管理。

### 保留对象

Ray bootstrap ConfigMap 使用 RLark 保留的固定名称，并以 `Retain` 生命周期声明，因此 Task 清理会将其留在原地供后续 Task 使用。其更新使用共享字段投影，使 RLark 拥有的键收敛而外部键被保留。

## Design choices

期望对象选择类型化的 reconcile profile，而不是让 Provider 从 manifest 种类推断更新策略。注册表不可变且归 Runtime 所有。期望对象校验、Provider Apply 与 Coordinator 的对象 comparator 使用同一个注册表，因此通过校验的期望对象必定可执行。

## Failure and recovery

接管要求可证明的所有权；所有权无法证明的对象从不被接管、变更或删除。Provider 读取遗留元数据形式时不重写缓存对象，因此旧版 Agent 创建的对象在升级后仍可管理。

## Dependency direction

```text
Coordinator ──► runtime.Provider (this package)
                       │
                       ├──► reconcile profile executors (immutable registry)
                       ├──► unit lowerer ──► container command / env / ports
                       ├──► workload assembly ──► supervision entrypoint
                       └──► Kubernetes API CRUD
```

Provider 依赖 Runtime 中立的 `execution` 契约与 Kubernetes API 类型。Coordinator 不了解 Kubernetes 资源种类，Workload Adapter 不依赖本包。

## Adding or changing an implementation

新的期望对象种类需要声明的 GVK、reconcile profile 注册表中 Provider 可执行的条目、显式 RBAC，以及所有权契约。仅注册 GVK 并不会使任意 CRD 变得可执行。

在 `apps/rlark` 下验证改动：

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/agent/controllers/task/runtime/...
```
