# 租户身份

英文 [README.md](README.md) 是权威实现文档。本包只定义 RLark 核心与用户平台扩展共同依赖的租户身份：`default` 租户标识、核心 `Tenant` 只读视图、数据面命名空间解析契约，以及把租户归属与创建者来源写入受管对象元数据的辅助函数。本包不含 SQL、HTTP、调谐与租户管理生命周期。

能力边界：

- 租户记录、状态机、成员、角色、设置、用量绑定等业务域模型及其持久化由用户平台扩展拥有，位于 [apps/rlark-gateway/pkg/tenant](../../../rlark-gateway/pkg/tenant/README.md)。
- `Tenant` 只保留身份、展示名与命名空间落位；管理态字段不下沉到 agent 依赖的核心契约。
- `Provider` 是读取租户与解析命名空间的唯一契约，核心消费点只有 agent 的 Task 拉取路径。缺失租户统一返回可被 `errors.Is(err, tenant.ErrNotFound)` 识别的错误；其余错误表示 provider 无法作答，调用方不得当作"无此租户"。空标识符一律解析为 `default`。命名空间优先级由 `ResolveNamespaceFor` 单点实现：集群覆盖 → 租户默认命名空间 → 由租户 ID 推导的负载命名空间（`ns-default` 或 `ns-<业务租户 ID>`）。内置 `default` 视图只由 `DefaultTenant` 定义，各 provider 直接复用而不各自重述。
- `IDOf` 对无租户标签的对象仅在内存中读作 `default` 且不回写标签，历史对象无需迁移即可在单租户部署中可见。
- `StaticProvider` 对非 `default` 标识符返回 `tenant.ErrNotFound`，不会伪造租户；Store 错误不在此包回退。
- 本包只依赖标准库与 Kubernetes `metav1`，不依赖任何持久化或传输包，因此可被控制面、Gateway 与数据面 agent 同时导入而无环。
- `SetIdentity` 只原样写入调用方传入的创建者标识与可选的展示名快照，本包不把登录会话解析为用户记录；登录名到稳定用户 ID 的映射属于持有该请求的上层。
- 派生对象从父对象继承创建者标识和用户名快照。父对象缺少其中一项时，`Inherit` 会清除子对象上对应的注解。

修改实现时运行 `go test ./pkg/tenant/... -count=1`（在 `apps/rlark` 下）。
