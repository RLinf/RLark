# Cluster 健康调谐

本包负责集群成员、聚合健康和生命周期意图。管理形态来自显式字段，旧数据缺省
按 `ClusterAgent` 读取；NodeOnly 接入正常不代表任务执行就绪。

[英文 README](README.md) 是实现合同的权威说明，包含 UID／会话校验、报告新鲜度、
周期修复、失败恢复与测试入口；使用流程见
[集群与节点](../../../docs/zh/user-guide/clusters-nodes.md)。
