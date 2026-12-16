# Agent 执行 shim

本目录保留 Agent 专属的分布式原型与存储、访问 shim，范围以[英文说明](README.md)为准。
共享 Host、Coordinator、workload、environment 和 runtime 契约位于
[pkg/execution](../../execution/README.md)，不反向依赖 Agent。
UniversalPod 是类型化资源，不编码为原型 Assignment；控制面编译不代表 Docker 执行支持。
