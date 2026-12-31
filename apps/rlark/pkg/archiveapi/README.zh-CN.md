# 核心快照传输契约

本包定义预览快照 DTO、资源集合路径、严格查询／请求校验，以及同步 Job 恢复的委托范围。
活动管理 API 仍是资源权威；Namespace 与 Tenant 独立。委托 scope 不是授权，Server 必须校验调用方。
最新快照不是实时状态，实例视图不是不可变版本档案。Job 支持恢复、删除最新快照和标签聚合。
实现、依赖方向及验证步骤以 [English README](README.md) 为准；公开接口见
[API 参考](../../docs/zh/api/reference.md)。
