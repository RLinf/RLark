# Node 期望标签与注解

发现流程从认证的管理 namespace 解析唯一 Cluster，发布／更新前核验租户、运行时、
生命周期及 Cluster owner。Cluster ID 索引来自该范围，不来自原生标签。注册授予
只读 Cluster 发现权限；已有安装需要重新注册／协调 RBAC 后才能使用此检查。
范围歧义或读取失败会阻止发布并等待重试。机制以 [英文说明](README.md) 为准。

本包将管理 Node 的持久标签与注解意图应用到 Kubernetes Node，分别维护 ownership
和反馈，并保护外部元数据与 UID 归属。数据面 annotations 仅作为 Status 观察，
不会导入控制面 metadata；归属不明确的历史元数据保留。Docker/Raw 本地持久化
由 Agent 包负责，注解不授予调度或执行能力。

独立的 `patch-annotations` 代理仅执行一次性原生编辑，不修改期望或调用本 reconciler。
Gateway 和 Agent 复查两份私有 ownership 记录，拒绝对应 Spec 或待释放记录占用的键。
原生 API 校验 UID／resourceVersion 条件和注解总大小；成功后的 Status 观察异步同步。

期望输入校验错误使用保留原因链的私有类型分类，不匹配错误文本。非法期望
与损坏的持久 ownership 区分处理；原生 API 写入拒绝仍归后端失败。
公开原因分类见 API 参考，非法期望不会修改底层元数据。

Kubernetes pull 中标签、注解、Task 排空／释放和暂停调度标签同步分别尝试；
元数据写入或反馈失败不跳过后续步骤。步骤之间重读当前 Node，实例变化、
对象消失或 context 取消则停止；错误汇总后重试。共享 API 不可用仍可能阻止
依赖步骤读取当前状态，各步骤不是原子事务。

自动发现只维护管理 labels 中的 enabled 查询投影和来自 Agent 配置的运行类型，
不导入底层 tenant、cluster、描述或任意系统前缀标签。完整 labels／annotations
观察只更新 Status。管理 metadata 和清理标记使用 UID／版本条件 patch，删除也
带同样条件；底层 UID 不一致时暂停清理。两个 API 之间仍有复查后恢复的竞争窗口。

[英文 README](README.md) 是机制、失败恢复与测试入口的权威说明；公开字段见
[CRD 参考](../../../../docs/zh/reference/crd.md)。
