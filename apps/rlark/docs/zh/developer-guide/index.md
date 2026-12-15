# 开发者指南

本节面向修改 RLark 项目本身的贡献者：Go 控制面与 Agent、CRD 类型与生成的客户端、Web 控制台、设备运行时，以及它们之间的协议与 SDK。

本仓库为 monorepo：Go 控制面与 Agent 位于 `apps/rlark/`，具身运行时组件位于 `apps/embodied-runtime/`，Web 控制台位于 `apps/rlark-ui/`，CRD 类型与生成的客户端位于 `api/`，协议与客户端 SDK 位于 `proto/` 和 `sdks/`；逐目录的权威说明参见[仓库根 `AGENTS.md` 的 "Code structure" 一节](https://github.com/RLinf/RLark/blob/main/AGENTS.md#code-structure)。

本节覆盖设计意图、契约、组件边界，以及修改它们所需的本地工作流。本节**不**复述实现细节：实现细节记录在各个包旁边的 `README.md` 中，并以这些包级文档为该包当前行为的权威描述。产品部署和集群纳管属于[管理员指南](../admin-guide/index.md)；精确的 schema、命令参数和生成式参考属于[参考手册](../reference/index.md)。[技术架构](../architecture.md)面向所有读者，不是贡献者专属页面。

开发者文档以 API、CRD、CLI、源码和调试流程为主，不依赖 Web UI 截图。面向用户的新能力必须保证 UI 与 API 语义一致。
