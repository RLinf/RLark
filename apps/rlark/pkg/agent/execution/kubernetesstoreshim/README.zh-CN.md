# Kubernetes 控制状态存储适配（概要）

英文 [README.md](README.md) 为权威契约。通过专用 namespace 的 ConfigMap 保存非敏感分配，
提供完整读取及 resourceVersion CAS；损坏记录导致整个 snapshot 失败。可信 CRUD 不直接授予节点，
生产对接需要作用域、权限和服务端接收时间校验。记录及 tombstone 无自动回收，手工删除破坏清理证据。
跨层测试使用真实 Host/Coordinator；真实 API CAS 需 envtest，不代表 Docker/Raw 或生产认证可用。

本包不提供公开 API、生产 Agent 装配、认证或 namespace 创建，持久化的 manifest 与观察不得包含凭据。
记录名称使用完整 SHA-256 key 摘要，读取校验 key 与格式 marker，更新保留 ConfigMap UID 并提交乐观 API 更新。
列表分页读取；marker 只是协作元数据，不能防御有权任意写入的主体。

Node/Task ownership 不可变，同一 UID 的停止分配不能恢复运行；后继要求显式操作 receipt、前驱确认清理和更新 Task generation。
清理记录可保留身份压缩 payload，不支持完整记录删除或按数量有界的 tombstone 回收。
记录格式为 `v2`，要求显式作用域与 Node UID；无法证明归属的无作用域 `v1` 记录拒绝，不自动接管或迁移。
List 选择所有带 store marker 的记录，包含不支持版本，防止被当作成功 absence；该格式没有生产注册。
[节点访问 shim](../nodeaccessshim/README.md) 提供作用域发布与服务端接收时间，真实认证传输与策略仍待对接；Node 时钟不是可信接收时间来源。
记录跨重建保留，API 错误保留错误链，重试必须重新读取当前状态。
存储只依赖 distributed 与 Kubernetes 客户端，不依赖 Host 或 Provider shim。

从 `apps/rlark` 运行 `go test -race ./pkg/agent/execution/...`；
真实 API CAS 需通过仓库 envtest setup 设置 `KUBEBUILDER_ASSETS`。
fake CAS reactor 不证明生产权限或真实多机恢复。
