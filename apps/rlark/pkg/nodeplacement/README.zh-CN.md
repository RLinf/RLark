# 原生节点放置

`job.go` 为 Gateway Job 写入和核心归档恢复提供共享当前状态前置检查：租户、观测描述、原生 Pod 约束、
唯一 Cluster 命名空间归属、集群生命周期、节点调度条件及任务能力。空管理侧选择器留给控制器处理。
检查不修改对象、不预留容量；放置拒绝使用类型化错误，API 读取错误保留错误链，失败时不创建恢复目标。
零匹配结果本身含义含糊，因此错误按原因区分：节点缺少 `status.observedNodeLabels` 且选择器需要原生标签时
为 `unreported`，没有任何候选节点满足选择器时为 `nomatch`，选择器匹配到节点但被 Pod 原生约束全部排除时为
`excluded`。

本包负责现有 Task placement 与 Pod 模板的原生约束编译、AND 合并、匹配，以及公共
Cluster 生命周期和能力筛选。空 affinity 分支不被扩宽，同键冲突不被覆盖；原生名字
不是 hostname 或 UID 隔离条件，预拉取匹配不代表可调度。实现细节、失败恢复和测试
以同目录 [英文说明](README.md) 为准；外部合同以 [API 参考](../../docs/zh/api/reference.md) 为准。
