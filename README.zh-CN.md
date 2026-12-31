<div align="center">
  <img src="apps/rlark/docs/images/logo-zh.png" alt="RLark Logo" width="400" />
</div>

<div align="center">
  <a href="README.md"><img src="https://img.shields.io/badge/lang-English-blue.svg" /></a>
  <a href="README.zh-CN.md"><img src="https://img.shields.io/badge/语言-简体中文-red.svg" /></a>
  <a href="https://rlark.readthedocs.io/en/latest/"><img src="https://img.shields.io/badge/Documentation-Read%20the%20Docs-8A2BE2?logo=readthedocs&logoColor=white" alt="Documentation" /></a>
  <a href="https://rlark.readthedocs.io/zh-cn/latest/"><img src="https://img.shields.io/badge/中文文档-Read%20the%20Docs-red?logo=readthedocs&logoColor=white" alt="中文文档" /></a>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&style=flat-square" alt="Go Version" />
  <img src="https://img.shields.io/badge/TypeScript-React-3178C6?logo=typescript&style=flat-square" alt="TypeScript" />
  <img src="https://img.shields.io/badge/Kubernetes-kcp-326CE5?logo=kubernetes&style=flat-square" alt="Kubernetes" />
  <br />
  <a href="https://github.com/RLinf/misc/blob/main/pic/wechat.jpg?raw=true"><img src="https://img.shields.io/badge/WeChat%20Group-green?logo=wechat" alt="WeChat Group" /></a>
  <a href="https://github.com/RLinf/misc/blob/main/pic/slack.jpg?raw=true"><img src="https://badgen.net/badge/icon/Slack%20Channel?icon=slack&amp;label&amp;color=4A154B&amp;labelColor=4A154B" alt="Slack Channel" /></a>
  <a href="https://github.com/RLinf/misc/blob/main/pic/discord.jpg?raw=true"><img src="https://img.shields.io/badge/Discord%20Community-5865F2?logo=discord&amp;logoColor=white" alt="Discord Community" /></a>
</div>

<h1 align="center">
  <sub>RLark 具身智能云原生纳管平台</sub>
</h1>

以云原生方式统一纳管跨集群具身智能工作负载，覆盖云端 GPU 训练、跨集群协同与端侧设备部署，连接 GPU 集群、机械臂、传感器和摄像头等异构资源。

> **前往 [Read the Docs 中文站](https://rlark.readthedocs.io/zh-cn/latest/) 阅读完整文档** — 从[快速开始](https://rlark.readthedocs.io/zh-cn/latest/quickstart/)入门，并继续查阅[平台使用指南](https://rlark.readthedocs.io/zh-cn/latest/user-guide/)或[管理员指南](https://rlark.readthedocs.io/zh-cn/latest/admin-guide/)。

## 最新动态

- [2026/11] 🎉 **RLark v0.1.0 正式发布** — 首个公开版本：以云原生方式统一纳管跨集群具身智能工作负载，把云端 GPU 训练、跨集群协同与端侧设备部署收敛到同一套 Kubernetes 兼容 API 之下。详见 [Release Notes](https://github.com/RLinf/RLark/releases/tag/v0.1.0) 与 [CHANGELOG.md](CHANGELOG.md)。
- [2026/11] 🔥 **跨集群 Pod 网络** — TUN 设备 + gVisor 协议栈 + 多路复用 SSH 中继，Pod 跨集群互通无需对端可入向访问、也无需 NAT 穿透，云端训练 Job 与端侧机械臂可直接通信。文档：[网络与安全](https://rlark.readthedocs.io/zh-cn/latest/admin-guide/network-security/)。
- [2026/11] 🔥 **声明式 Job / Task 编排** — Job 拆分为 Task 并沿 `Pending → Running → Succeeded/Failed` 推进，Workflow 以 DAG 组织 Job，数据面 Agent 以幂等、可重启恢复的方式将工作负载 apply 到 Kubernetes。文档：[核心概念](https://rlark.readthedocs.io/zh-cn/latest/concepts/)。
- [2026/11] 🔥 **一键本地验证** — 部署控制面与两个 kind 数据面，跨集群调度一个 Job 并验证连通性，CLI 与 Web 控制台两条路径均可完成。文档：[快速开始](https://rlark.readthedocs.io/zh-cn/latest/quickstart/)。
- [2026/09] RLark 现已开源。

## 核心能力

- **具身智能工作负载编排**：从云端 GPU 训练（RL/LLM）到端侧部署（机械臂、传感器、摄像头），统一的声明式 Job/Task 抽象覆盖全链路
- **多运行时数据面**：Kubernetes 支持云端 GPU 训练和端侧设备任务。Docker 提供需单独启用的单机 UniversalPod 容器组执行预览，Raw 执行仍在规划中。详见[能力矩阵](apps/rlark/docs/zh/overview/capabilities.md)。
- **跨集群资源抽象**：通过 Domain（虚拟网络域）和 Node（计算节点）CRD 统一管理多地 GPU 集群和端侧设备，控制面运行在 kcp 之上
- **声明式训练任务**：Job/Task 抽象，支持声明式分布式训练与 Ray 集群定义
- **跨集群 Pod 网络**：基于 TUN 设备 + gVisor 协议栈 + SSH 隧道的虚拟网络，Pod 跨集群通信无需 NAT 穿透 — 云端 GPU 与端侧机器人直接通信
- **证书体系**：X.509 + SSH 双层证书，支持 Agent 接入、Domain 范围的跨集群转发鉴权、用户 SSH 登录鉴权
- **可观测性**：Prometheus 指标暴露、Pod 日志实时查询、Web 管理界面

## Roadmap

计划中的运行时、账号管理与自定义任务资源改进，请参阅 [RLark 路线图](ROADMAP.zh-CN.md)。

## 架构概览

![系统架构](apps/rlark/docs/images/architecture-zh.png)

## 快速开始

完整步骤请查看 Read the Docs 的[快速开始](https://rlark.readthedocs.io/zh-cn/latest/quickstart/)：

- **一键 CLI 方式**：部署控制面和两个 kind 数据面集群，并验证 Pod 跨集群网络。
- **UI 交互方式**：在 Web 控制台创建集群和 Domain，部署两个 kind 数据面，将一个 Job 调度到两个集群并验证网络连通性。

## 文档索引

完整文档见 **[Read the Docs 中文站](https://rlark.readthedocs.io/zh-cn/latest/)**：

| 指南 | 说明 |
|------|------|
| [快速开始](https://rlark.readthedocs.io/zh-cn/latest/quickstart/) | 已验证的一键和 UI 本地部署流程 |
| [核心概念](https://rlark.readthedocs.io/zh-cn/latest/concepts/) | Domain、Job、Task 等概念解释 |
| [平台使用指南](https://rlark.readthedocs.io/zh-cn/latest/user-guide/) | Web 控制台、集群、任务、存储和 SSH 密钥 |
| [管理员指南](https://rlark.readthedocs.io/zh-cn/latest/admin-guide/) | 控制面、数据面、网络、安全和运维 |
| [开发者指南](https://rlark.readthedocs.io/zh-cn/latest/developer-guide/) | 本地开发、项目结构、调试和扩展 |
| [API 参考](https://rlark.readthedocs.io/zh-cn/latest/api/reference/) | Gateway REST API 路由与行为 |
| [架构设计](https://rlark.readthedocs.io/zh-cn/latest/architecture/) | 组件、交互关系和数据流 |

与具体代码配套的说明继续保留仓库内入口：

| 参考 | 说明 |
|------|------|
| [Embodied Runtime](apps/embodied-runtime/README.md) | 端侧机器人/摄像头运行时管理 |
| [Web UI](apps/rlark-ui/README.md) | 前端管理界面说明 |
| [Gateway](apps/rlark-gateway/README.zh-CN.md) | 独立 REST API 应用 |
| [管理工具](apps/rlarkadm/README.zh-CN.md) | 独立部署与升级工具 |
| [Python SDK](sdks/embodied-runtime-python/README.md) | 机器人/摄像头 gRPC 客户端 |
| [Go SDK](sdks/embodied-runtime-go/README.md) | Go 语言 gRPC 客户端 |
| [Proto 定义](proto/embodied-runtime/README.md) | gRPC 服务接口定义 |

> English documentation is available on the **[English Read the Docs site](https://rlark.readthedocs.io/en/latest/)**.

## 技术栈

- **语言**：Go (控制面/Agent) + TypeScript (前端)
- **编排**：Kubernetes (kcp + kind)
- **网络**：TUN 设备 + gVisor netstack + SSH 隧道
- **证书**：X.509 mTLS + SSH 证书
- **数据库**：PostgreSQL (Bun ORM)
- **监控**：Prometheus
- **前端**：React + Vite + TypeScript

## 项目现状与社区参与

RLark 正处于快速迭代和架构演进阶段。核心开发团队正优先完善基础架构、建设核心能力并提升系统稳定性。随着模块边界、运行时抽象和接口设计持续调整，近期版本可能涉及较大范围的代码重构和兼容性变更。

我们欢迎大家从项目早期就参与进来，共同影响 RLark 的发展方向。

- 试用 RLark，分享实际使用场景、实践经验和遇到的困难。
- 通过 [Issues](https://github.com/RLinf/RLark/issues) 反馈问题、提出功能需求或建议改进。
- 参与技术讨论，分享对项目架构和未来发展方向的想法。

**如果您计划开发较大的功能或改进架构，建议在投入大量时间之前先开一个 Issue，与核心开发团队讨论方案。** 我们可以尽早说明正在进行的相关工作和计划中的设计调整，帮助您减少重复开发和返工。

现阶段，项目主要由核心开发团队推动。考虑到代码结构变化较快，我们会较为谨慎地评审和合并外部提交的 Pull Request，暂时无法保证及时回复和评审，尤其是涉及正在重构的模块时。

随着架构逐步稳定，我们计划从三个方面扩大社区协作。

- **公开技术提案机制（Proposals / RFCs）**，让社区成员参与重要功能和架构设计的讨论与决策。
- **更加透明的[开发路线图](ROADMAP.zh-CN.md)**，方便大家了解项目优先级和开发进度。
- **更加完善的贡献与评审流程**，整理适合社区参与的开发任务，在贡献指南中明确评审步骤和预期。

我们希望 RLark 逐步成长为由社区共同建设的开源项目。感谢大家在项目早期的关注、理解与支持，期待与更多开发者、研究人员和行业伙伴一起推动具身智能基础设施的发展。

## 参与贡献

开发与评审步骤请参阅[贡献指南](CONTRIBUTING.md)，社区交流规范请参阅[行为准则](CODE_OF_CONDUCT.md)。

## 开源协议

RLark 基于 [Apache License 2.0](LICENSE) 开源。
