# Node 元数据键的边界

本包规定现有 metadata／Spec／Status 六个 map 的写入范围，不新增 CRD 字段或
来源标记。自动发现只维护 enabled 和可信 Agent 类型两个查询键；Gateway 管理
写入保护系统键，底层标签／注解透传保留单次编辑用途并校验保留键。
注解保留自由文本值语义，空字符串与 null 删除不同；两份 ownership 记录均须有效，
对应 Spec 或待释放记录占用的键拒绝编辑。透传不写 Spec，机制及预算见英文说明。

本包统一 Gateway 汇总与 Job 对登记描述／分类的读取和匹配；任意键仍只匹配观察原生
labels。范围还包括唯一 Cluster namespace 检查及两份独立后端 ownership 记录校验。
共享兼容样例已用于 Go 测试，前端尚未接入。
不修改缓存对象，不配置前端编辑器，也不代替直接管理 API 的授权或 admission。
归属不明的历史数据保留，不自动接管或清理。外部合同以
[API 参考](../../docs/zh/api/reference.md) 为准。

[英文说明](README.md) 是机制、依赖和测试入口的权威说明。
