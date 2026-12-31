# 核心能力

RLark 为异构具身智能基础设施提供统一控制面，覆盖云端 GPU 训练、跨集群协同与端侧设备部署。

## 能力与成熟度矩阵

工作负载通过运行时执行，编排继承该运行时的成熟度及支持子集。Kubernetes 执行和受限的本机 Docker UniversalPod 执行均为 Preview 能力。

| 能力 | 成熟度 | 范围 |
|------|--------|------|
| Kubernetes 工作负载运行时 | Preview | 已实现并可用于评估，但尚不承诺生产稳定性 |
| Raw 工作负载运行时 | Planned（计划中） | Raw 不提供任务执行 |
| Task → UniversalPod／本机 Docker 节点执行 | Preview | 显式绑定节点并可启用本机执行；字段受限，完整用户管理验收待完成；参见 [API 边界](../api/reference.md) |
| Docker / Raw 分散节点管理 | Development（开发中） | Linux 认证节点服务与持久标签；执行属于上方单独的 Docker 显式启用 preview，不表示 Raw 支持或受管发布；参见[节点服务接入](../admin-guide/node-service-access.md) |
| 跨集群资源模型（Domain、Node） | Available（已实现） | 通过 Domain 和 Node 资源纳管多地 GPU 集群与端侧设备 |
| 声明式 Job/Task 编排 | Preview | 支持分布式训练与 Ray 集群定义，由 Preview 阶段的 Kubernetes 运行时执行 |
| 跨集群 Pod 网络 | Preview | 基于 TUN 设备、gVisor netstack 与经控制面 Server 的 SSH 中继，运行在 Kubernetes 运行时之上 |
| X.509 与 SSH 证书认证 | Available（已实现） | 覆盖 Agent 接入、Domain 范围的跨集群转发鉴权和用户 SSH 登录鉴权 |
| 交互式开发（SSH、WebTerminal） | Available（已实现） | 在控制台查看 Worker 并获取 Shell 访问 |
| Embodied Runtime 设备接入 | Preview | 相机、ROS 与 ROS 2 的设备插件和运行时控制器，支持[按角色申请设备](../user-guide/jobs.md) |
| Gateway 按集群直连 | Preview | 为统一管理的 Kubernetes 集群配置 [Pod 日志和 WebTerminal 直连](../deployment.md) |
| 可观测性（Prometheus 指标、Pod 日志、Web UI） | Available（已实现） | 指标端点、Pod 日志实时查询与管理控制台 |
| 账号、角色与权限管理 | Partial（部分实现） | 已具备基础认证与租户能力，更细粒度的角色与权限管理仍在计划中 |

## 各项能力说明

- **多集群资源纳管**：统一接入数据面，集中查看可用算力节点和具身设备。管理 API 与 Kubernetes 兼容，可以使用部署的 kcp API server，也可以使用已配置的 Kubernetes API。
- **具身智能工作负载编排**：统一的声明式 Job/Task 抽象覆盖从云端 GPU 训练（RL/LLM）到端侧机械臂、传感器、摄像头部署的完整链路。
- **任务编排**：用 Task 描述跨可用算力资源协同运行的分布式任务角色，并支持 Ray 集群定义。
- **跨集群网络**：通过 TUN、gVisor netstack 与 SSH 中继连接工作负载，不要求数据面集群之间具备直接入站可达性。该机制是中继通路，不是通用的 NAT 穿透方案。
- **证书体系**：X.509 + SSH 双层证书，覆盖 Agent 接入、Domain 范围的转发鉴权与用户 SSH 登录鉴权。
- **交互式开发**：从控制台查看 Worker、复制 SSH 命令并打开 WebTerminal。
- **Embodied Runtime**：通过设备插件和运行时控制器将机器人、相机等设备转化为可调度资源。
- **平台治理**：在管理平台统一处理调度、资源标注、权限、存储与运行状态。
- **可观测性**：Prometheus 指标、Pod 日志实时查询与 Web 管理界面。

## 未来计划

- 扩展 Docker 预览支持的工作负载范围
- 面向无容器编排环境主机和端侧设备的 Raw 运行时支持
- 更完善的账号、角色与权限管理
- 持续优化 Web UI 易用性和操作流程
- 优化跨集群网络吞吐、时延与资源效率

建议先阅读[核心概念](../concepts.md)，再按照[快速开始](../quickstart.md)完成一次端到端部署。
