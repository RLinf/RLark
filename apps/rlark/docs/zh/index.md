---
hide:
  - toc
---

<div align="center">
  <img src="../images/logo-zh.png" alt="RLark Logo" width="400" />
</div>

<div align="center" markdown>
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&style=flat-square" alt="Go Version" />
  <img src="https://img.shields.io/badge/TypeScript-React-3178C6?logo=typescript&style=flat-square" alt="TypeScript" />
  <img src="https://img.shields.io/badge/Kubernetes-kcp-326CE5?logo=kubernetes&style=flat-square" alt="Kubernetes" />
</div>


<h1 align="center">
  <sub>RLark 具身智能云原生纳管平台</sub>
</h1>

以云原生方式统一纳管跨集群具身智能工作负载，覆盖云端 GPU 训练、跨集群协同与端侧设备部署，连接 GPU 集群、机械臂、传感器和摄像头等异构资源。

RLark 对外提供与 Kubernetes 兼容的管理 API，既可以运行在部署的 kcp API server 上，也可以使用已配置的 Kubernetes API。工作负载以声明式的 Job 和 Task 资源描述，由数据面 Agent 负责执行。其中 Kubernetes 工作负载运行时处于 Preview 成熟度，Docker 与 Raw 运行时仍在计划中。完整的能力与成熟度矩阵见[核心能力](overview/capabilities.md)。

## 最新动态

- [2026/09] RLark 现已开源。

## 架构概览

下图是控制面和数据面主要组件的简化视图，详细设计见[技术架构](architecture.md)。

<div style="max-width: 85%; margin: 0 auto;">
  <img src="../images/architecture-zh.svg" alt="系统架构" style="width: 100%;">
</div>

## 从哪里开始

| 如果你 | 从这里开始 |
|--------|------------|
| 正在评估 RLark | 先看[核心能力](overview/capabilities.md)了解当前可用范围，再读[核心概念](concepts.md)了解资源模型 |
| 第一次部署 RLark | [快速开始](quickstart.md)提供一条已验证的本地上手路径 |
| 在已有平台上提交任务 | [平台使用指南](user-guide/index.md) |
| 运维生产环境 | [管理员指南](admin-guide/index.md)与[完整部署参考](deployment.md) |
| 需要修改 RLark 本身 | [开发者指南](developer-guide/index.md) |
| 查询 API、CLI 参数或 CRD 字段 | [参考手册](reference/index.md) |

## 快速开始

部署本地控制面和两个 kind 数据面集群，并验证 Pod 跨集群网络；可以选择一键 CLI 脚本，也可以选择 UI 交互方式 —— 完整前置依赖和分步说明见[快速开始指南](quickstart.md)。

## 技术栈

- **语言**：Go (控制面/Agent) + TypeScript (前端)
- **管理 API**：Kubernetes 兼容（部署的 kcp API server 或已配置的 Kubernetes API）
- **网络**：TUN 设备 + gVisor netstack + SSH 隧道
- **证书**：X.509 mTLS + SSH 证书
- **数据库**：PostgreSQL (Bun ORM)
- **监控**：Prometheus
- **前端**：React + Vite + TypeScript
