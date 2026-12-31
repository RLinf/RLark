# 租户业务域模型

英文 [README.md](README.md) 是权威实现文档。本包属于用户平台扩展，拥有租户业务域：带生命周期状态、状态原因、设置文档与修订号的租户记录，内置角色到能力的映射，成员/用户/偏好/用量绑定/事件等值类型，业务标识符格式，以及由持久化实现承担的 Store 接口，并包含把 Store 适配为核心只读 Provider 的 `StoreProvider`。

本包不含 SQL、HTTP 与事务处理；持久化隐藏在 Store 接口之后。所实现的核心契约是 [apps/rlark/pkg/tenant](../../../rlark/pkg/tenant/README.md)，依赖方向为扩展 → 核心，绝不反向。

本包以 Go 包形式随 Gateway 同进程交付：由构造函数与显式装配注入，不启动后台任务，不在包初始化阶段执行副作用，也不依赖 Gateway 内部实现。

能力边界：

- `Tenant` 是完整业务记录；跨入核心契约的字段由 `CoreView` 显式投影，其余管理态字段不下沉。
- `StoreProvider` 把缺失租户转换为核心 `tenant.ErrNotFound`，命名空间解析委托核心 `ResolveNamespaceFor`，两种实现共用一套查找顺序；`default` 标识符即使在 Store 无对应行时仍返回内置视图，且仅在未命中时兜底，Store 故障不会被当成"平台只有一个租户"。
- 角色是代码常量，能力由单一映射表决定；处理器只查 `Allows`，不比较角色字符串。
- 设置文档按键白名单校验，未知键在写入时即以 `ErrInvalidArgument` 拒绝，不做静默忽略。
- 生命周期是显式转移表；`Deleting`、`Deleted` 不可回退。
- Store 接口按职责拆分，领域不依赖数据库驱动；由实现保证「创建租户与首个 Owner 同事务」「最后一名 Owner 不可移除」「更新带行锁与修订号前置校验」「独占用量绑定每资源至多一条」等不变量。
- Store 返回的驱动错误不会被改写成 `ErrNotFound`；仅 Store 自身的未命中会转换为核心同义哨兵错误，后端不可达不能被误判为空租户。
- `terminalStateRetentionDays` 只接受正整数天；零与负数在写入时即被拒绝。

修改实现时在 `apps/rlark-gateway` 下运行 `go test ./pkg/tenant/... -count=1`。
