# Runtime、Workload 与 Environment 边界

> **语言说明：** 本页为中文概要，[英文页](../../developer-guide/runtime-provider.md)为权威来源。实现细节随代码演进，精确契约、分层职责表和能力矩阵以英文页及其索引的包级文档为准。

本页帮助中文读者判断这一主题是否与自己相关：如果你要新增 Workload 类型、接入新的 Runtime、修改 Task 认领与清理逻辑，或排查 Task 在数据面不落地的问题，就应当继续阅读英文页。

Kubernetes 装配按管理面 Task 的租户身份定位数据面负载。运行和清理使用同一租户作用域。

## 主题范围

这是 RLark **内部执行边界**的说明：管理面 Task 生命周期、Workload 语义、Environment 需求与 Runtime 对象操作之间如何分工。它是实现指南，不是公开 API，也不能作为某个 Runtime 已被支持的证据。

它**不**定义 CRD、生成的客户端、REST 接口、CLI 参数、配置项、status schema、finalizer 与 annotation 键名，也不定义生成的 Kubernetes 对象形态。

## 关键结论

- **Kubernetes 保留既有 Agent 执行路径。** Docker 具有显式启用的 UniversalPod 本机节点执行 preview，字段支持受限；Raw 无法执行 workload。本机 Driver 与 Host 检查不等于完整 Task/Job 用户管理验收。启动参数能识别某个枚举值，不等于该 Runtime 被支持。
- **分布式执行核心与外围 shim 是内部显式装配能力。** 不注册生产 Agent Runtime，不提供真实 Docker/Raw；核心不反向导入存储或 Provider shim。范围见[包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/execution/distributed/README.md)。
- **节点执行访问按作用域与当前 session 绑定。** 内部适配提供目标读取、观察发布及独立启动/清理授权，真实认证传输仍需对接，见[访问包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/execution/nodeaccessshim/README.md)。
- **没有热切换或 Raw Driver。** Docker Driver 要求显式启用 preview；Agent 启动契约把环境变量、配置文件和 CLI 输入一次性解析为类型化配置；各启动角色如何构建装配，见英文页索引的 `pkg/agent` 包文档。
- **Runtime、Workload 与 carrier 选择器在 Task 被认领时冻结。** 在已认领的 Task 上修改 `spec.runtime.kind`、`spec.runtime.name` 或任一 workload 选择器会被拒绝且不产生 Runtime 副作用，Task 报告 `WaitingForChange`，避免一次误改选择器演变为隐式的破坏性迁移。拒绝语义、遗留 finalizer 接管规则与清理顺序，见英文页索引的 `pkg/agent/execution` 包文档。
- **存储遵循原生 PodTemplate 语义。** `persistentVolumeClaim.claimName` 引用已存在的外部 PVC，RLark 不拥有它；由 `ephemeral.volumeClaimTemplate` 创建的 PVC 由 Kubernetes 拥有。

## 分层职责

英文页用一张表界定五层的"拥有什么 / 禁止做什么"：

| 层 | 概要职责 |
| --- | --- |
| Task Host（Runtime 无关） | Task 过滤、认领注解与清理 finalizer、冻结选择器比对、生命周期分派、Agent 拥有的 Status 字段 |
| Coordinator | 编译、解析、绑定、差异计算、有序应用、观测；只做基于身份的清理 |
| Workload Adapter | 只产出声明：期望对象、清单、Environment 需求、进程声明、语义观测 |
| Environment Handler | 以 Runtime 特定方式交付可移植需求（附加对象 + 模板改写） |
| Runtime Provider | Runtime 对象的 Get/List/Apply/Delete、实例快照、workload 装配 |

控制面 Task 控制器另行且仅拥有聚合后的 `pullProgress` 与 `events` 字段。

## 扩展与能力边界

- `WorkloadAdapter` 与 `RuntimeProvider` 有版本化的远程协议定义，是外部实现的接入点。Workload Adapter 可内建也可远程，二者实现同一个内部 `workload.Adapter` 契约，只返回声明，不能访问 Runtime Provider 或直接写 Task status——这是 VolcanoJob、PyTorchJob 等外部 Job 类型的主要扩展路径。
- Environment Resolver/Binder、Coordinator、兼容性映射与实例投影保留在进程内，以便平台策略、最终准入和外部 API 改写留在 RLark Core。
- Logs、Exec、Watch **不在**当前 Runtime 协议版本中。
- 这些边界背后的 Go 接口是仓库内部实现契约，比基于服务的 Runtime Provider 契约更窄，**不得**视为稳定的公开 SDK 或线协议。
- 扩展协议（版本协商、幂等操作、观测、日志、exec、恢复、服务身份、一致性测试）需要单独的 API 评审，且必须保持上述 Kubernetes 兼容性与 Runtime 选择器契约。

## 延伸阅读

- [英文权威页：Runtime, Workload, and Environment Boundary](../../developer-guide/runtime-provider.md)，其中包含"能力 → 包级文档"索引表与当前能力矩阵（Kubernetes / Docker / Raw）。
- [项目设计原则](design-principles.md)
- [API 约定](api-conventions.md)
## UniversalPod 控制面范围

共享执行核心位于 `pkg/execution`，不依赖 Agent 私有实现。Docker Task 的控制面 Host 编译并持久化 UniversalPod；Server 提供限域访问，启用的节点 Driver 负责本机执行、观察和停止清理。完整 Task/Job 用户管理验收仍待完成。Kubernetes Task 保留 Agent Host 执行路径。完整能力边界以[英文页面](../../developer-guide/runtime-provider.md)及 [API 参考](../api/reference.md)为准。
