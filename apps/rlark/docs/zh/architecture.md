# 技术架构

## 1. 设计目标

RLark 是一个面向跨集群具身智能场景的云原生纳管平台，核心设计目标：

1. **云端到端侧的工作负载编排**：从云端 GPU 训练（RL/LLM）到端侧部署（机械臂、传感器、摄像头），统一的声明式抽象覆盖具身智能全链路
2. **多运行时数据面**：以 Kubernetes 运行时统一纳管云端 GPU 集群与端侧设备，形成云端训练、跨集群协同和具身设备部署的完整链路；后续将通过 Docker 和 Raw 运行时扩展更多轻量端侧场景
3. **跨集群资源池化**：将分布在不同地域的 GPU 集群和端侧设备统一管理，形成逻辑上的单一资源池
4. **Pod 间直接网络通信**：具身智能场景中训练进程与端侧机器人之间需要实时通信，要求跨集群 Pod 能够直接建立 TCP 连接
5. **安全隔离**：多租户下的具身智能任务需要网络隔离，不同团队/项目的设备和数据不能互相访问

## 2. 总体架构

RLark 采用**控制面—数据面**分离架构，控制面使用 kcp 作为兼容 Kubernetes 的 API Server，Agent 将云端 GPU 集群与端侧 Kubernetes 节点统一接入控制面。可选的 **embodied-runtime** Device Plugin 部署到配有机械臂（ROS 1/2）或摄像头硬件的 Kubernetes 节点，将这些设备作为 Kubernetes 资源暴露；后续将通过 Docker 和 Raw 数据面运行时适配更多轻量端侧环境。

![系统架构](../images/architecture-zh.svg)

## 3. 控制面组件

### 3.1 Server

Server 是控制面核心，负责所有 Agent 和外部客户端的连接管理。

**关键职责**：

| 功能         | 角色                                                      |
| ---------- | ------------------------------------------------------- |
| Agent 隧道管理 | 维护由 Agent 主动发起的反向隧道，控制面到数据面集群的流量经由隧道转发 |
| 证书签发       | 为 agent、domain、用户 SSH 等角色签发和吊销 X.509 与 SSH 证书      |
| SSH 服务     | 认证用户 SSH 会话，并经 Agent 隧道转发到目标 Pod               |
| Peer 互联    | Server 间互联连接管理                              |
| K8s 代理     | 将 K8s API 请求通过 Agent 隧道转发到数据面集群                         |
| Pod 查找     | 缓存 Pod 位置信息，供 SSH 转发解析目标 Pod 所属的 Agent                |

**Agent 连接**：Agent 使用客户端证书主动建立到 Server 的隧道；Server 据此授权该连接，并广播 Agent 的在线状态，使控制面组件能够访问 Agent 的本地服务。连接处理细节见 [Agent 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md)。

Server 也接入开发中的分散节点服务，将认证观察发布到管理 API，不授予业务或
隧道能力。边界见 [Server 包](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md)。

### 3.2 Gateway

Gateway 是面向用户的 HTTP API 应用。它负责调用方认证，提供 CRD 操作、证书与 SSH 密钥管理、存储、集群和任务日志等端点，并将数据面请求经 Server 代理转发；同时暴露 Prometheus 监控指标。资源生命周期由 Controller-Manager 和 Agent 负责，部署管理执行也不属于 Gateway。HTTP 契约见 [API 参考](api/reference.md)，实现边界见 [Gateway 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/README.md)。

### 3.3 Controller-Manager

Controller-Manager 运行在控制面，负责协调高层资源的生命周期。

**控制器列表**：

| 控制器                 | 职责                                                      |
| ------------------- | ------------------------------------------------------- |
| Job Controller      | 将 Job 拆分为 Task，并根据观测到的 Task 状态收敛 Job 状态 |
| Domain Controller   | 管理 Domain CRD，分配 IP 子网，签发 DomainPeer 证书                 |
| Task Controller     | 为 Kubernetes Task 汇总 Node 报告；为 Docker 控制面预览编译并持久化显式绑定的 UniversalPod 意图 |
| Node Controller     | 监听 Node 注册/离线事件                                         |
| Cluster Controller  | 按显式拓扑调谐集群成员及管理／Worker 健康 |
| Upgrade Controller  | 管理集群升级，为每个目标集群创建 ClusterUpgradeJob                        |

Job 的阶段（phase）语义见[概念页](concepts.md)。

控制面 Task Host 使用共享执行框架及类型化 UniversalPod Provider，其职责止于期望资源及其观测状态；节点分发与 Docker 执行不属于此装配。参见[共享执行包](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/README.md)及[预览能力边界](api/reference.md)。

Server 提供限域节点访问；显式启用的 Docker 节点 Agent 装配共享 Runner 和本机 Driver。Driver 拥有 Engine effects 与观察，不编译 Task 或全局调度。参见[节点执行包](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/node/README.md)。

分散节点健康聚合属于控制面职责，不是提供任务执行的 Cluster Agent 替代品。
边界见 [Cluster 控制器](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/controllermanager/cluster/README.md)。

### 3.4 集群升级

RLark 以批量方式升级数据面集群。`UpgradeJob` 表达运维人员对一批集群的意图（升级镜像、目标集群、策略）；每个目标集群对应一个 `ClusterUpgradeJob`，由本地 Agent 持续调谐。扇出、并发限流与汇总上报留在控制面，各集群独立收敛，因此单个集群失败不会阻塞其他集群。

**组件边界**：

| 组件 | 职责 |
|------|------|
| 升级 Controller（控制面） | 把 `UpgradeJob` 扇出为每集群的 `ClusterUpgradeJob`，限流创建，汇总状态 |
| Cluster Agent（数据面） | 调谐 `ClusterUpgradeJob`：拉起升级执行器、观测结果、记录新集群状态 |
| 升级执行器（`rlark-upgrade`） | 执行前置检查、替换组件、健康检查，并在失败时原地回滚 |

各集群的 Agent 监听自己的 `ClusterUpgradeJob`，拉起自包含的升级执行器并上报观测到的结果；Controller 将各集群结果汇总回 `UpgradeJob` 状态。

资源 Schema 见 [CRD Schema 参考](reference/crd.md)。单集群与整批的阶段语义、汇总规则、并发行为及运维操作流程见[集群升级](admin-guide/upgrade.md)。回滚设计、健康检查及执行器退出码契约见 [rlark-upgrade 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlarkadm/pkg/upgradeexecutor/README.md)；Driver 与状态存储契约及 Agent 侧协调见 [clusterupgradejob 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/clusterupgradejob/README.md)。

### 3.5 管理工具

管理应用装配安装、卸载与升级操作。`rlarkadm` 管理部署组件，`rlarkctl` 提供仅供运维人员使用的 Server 访问，`rlark-upgrade` 执行集群升级。这些工具消费共享部署配置与核心 API，不拥有资源协调或平台用户身份。参见[管理包文档](https://github.com/RLinf/RLark/blob/main/apps/rlarkadm/pkg/administration/README.md)、[CLI 参考](reference/cli.md)和[部署指南](deployment.md)。

## 4. 数据面组件

### 4.1 Agent

相同二进制也提供开发中的 Docker/Raw 分散节点管理及显式启用的本机 Docker 执行，不包含 Kubernetes 业务或
NodeServer 组件。边界和依赖见 [Agent 包](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md)。

Agent 部署在每个数据面集群中，有两种运行模式：

| 模式        | 组件           | 职责                                                              |
| --------- | ------------ | --------------------------------------------------------------- |
| `cluster` | clusterAgent | 资源同步：Pull 控制器（管理面 CR → 本地 k8s 资源）+ Push 控制器（本地 k8s 状态 → 管理面 CR） |
| `node`    | nodeAgent    | 网络路由：运行 NodeServer，处理跨集群 Pod 流量转发；监控相关 Task 的本地镜像拉取进度，自身不发起拉取 |

Task 侧预拉取与 node 侧镜像监控职责独立，见
[镜像监控包](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/imagepull/README.md)。

连接由 Agent 发起到 Server，控制面不反向拨号进入数据面集群。这使数据面集群无需任何入向可达性，也使 Agent 成为唯一持有数据面凭据的组件。

**clusterAgent 控制器**：

Kubernetes Task 执行是一个完整的单 Runtime 装配单元，负责 Task 调谐、Workload Adapter 选择、受限范围观察和管理面 Task resync。它刻意不接管 Node/Pod 上报、节点级服务和网络，也不新增 Docker/Raw 执行或节点 assignment。参见 [Runtime 装配边界](developer-guide/runtime-provider.md)。

```mermaid
graph LR
    subgraph mgmt["管理面 (kcp)"]
        task[Task CR]
        node[Node CR]
        pod[Pod CR]
    end

    subgraph local["本地集群 (kind/k8s)"]
        deploy[Deployment]
        k8snode[K8s Node]
        k8spod[K8s Pod]
    end

    task -->|Pull Controller| deploy
    node -->|Push Controller| k8snode
    pod -->|Push Controller| k8spod
```

**Pull 方向**（控制面 → 本地集群）：Agent 从 Task 推导期望的本地 workload，把集群收敛到该状态，并在 Task 删除时清理归属明确的 workload。

**Push 方向**（本地集群 → 控制面）：Agent 观察本地 Pod 与 Node，并把观察到的状态发布为 Task Status、Pod CR 以及周期性 Node 上报（地址、容量、GPU 数量）。

Agent 的职责止于把 Task 调谐为本地 workload，并在其被信任监听的范围内上报观察到的状态；Job、Domain 等控制面资源的语义解释留在控制面。进程内 Kubernetes 实现是当前唯一的生产 workload 路径；项目为未来外部实现定义了版本化的 Runtime Provider 与 Workload Adapter gRPC 合同，但默认 Task controller 不选择远程实现。详见 [Runtime、Workload 与 Environment 边界](developer-guide/runtime-provider.md)。

claim 与归属处理、观察范围约束、故障恢复及遗留兼容路径，见 [Agent 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md) 与 [Kubernetes Task 控制器文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/README.md)。

### 4.2 Network Sidecar

Task 的 domain 非空时，可信的 Kubernetes Environment Handler 会把网络 Sidecar 注入到 workload 的 Pod 模板中，使 Pod 加入 RLark 虚拟网络。注入与校验机制见 [Kubernetes Environment Handler 文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/environment/kubernetes/README.md)，相关配置开关见[配置参考](reference/configuration.md)的「Agent Sidecar Container 模式」。

**双重角色**：

```mermaid
graph LR
    subgraph outbound["对外（出站）"]
        o1[Pod 进程] --> o2[TUN 设备] --> o3[gVisor 协议栈] --> o4[Unix socket] --> o5[NodeServer] --> o6[SSH 隧道] --> o7[目标 Pod]
    end

    subgraph inbound["对内（入站）"]
        i1[远程 NodeServer] -->|TCP| i2[Sidecar Proxy] --> i3[目标 Pod 内进程]
    end
```

**Sidecar 职责**：

- 从 NodeServer 获取本 Pod 的虚拟 IP 和子网前缀。
- 运行 Proxy 监听，接收其他 Pod 转发来的连接。
- 通过 TUN 设备 + gVisor 协议栈拦截 Pod 出站流量。
- 出站流量通过 Unix socket 交给 NodeServer 路由。

### 4.3 NodeServer

NodeServer 运行在每个节点上（由 nodeAgent 管理），负责节点级网络路由。

**核心功能**：

- 接收 Sidecar 的 Unix socket 连接，解析目标地址
- 调用 `ContainerNetworkAdapter` 查找目标 Pod 在所有 DomainPeer 中的位置
- 同集群：直接 TCP 连接目标 Pod 的 Proxy
- 跨集群：通过 SSH 隧道连接 Server，再由 Server 转发到目标 Agent 的 NodeServer

### 4.4 ContainerNetworkAdapter

`ContainerNetworkAdapter` 把目标虚拟 IP 解析为具体的拨号路径。路由依据 DomainPeer 信息而不是节点本地配置，因此 Sidecar 无论运行在哪里，判定结果都一致：

- **同集群**：直接通过 TCP 连接目标 Pod 的 Sidecar Proxy。
- **跨集群**：通过该 Domain 的共享 SSH transport 连接 Server，由 Server 转发到目标集群的 NodeServer。该中继的作用是让数据面集群之间无需直接入向可达，并不是通用 NAT 穿透机制。

### 4.5 SSH Dialer Manager

SSH 拨号管理器维护跨集群中继背后的连接池，并返回绑定单个 Domain 的拨号器。它的职责止于提供健康、已授权的 SSH transport；路由判定属于 `ContainerNetworkAdapter`，中继转发属于 Server。连接共享、故障恢复与凭据轮换机制见 [SSH 拨号包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/sshdialer/README.md)。

### 4.6 Embodied Runtime

**embodied-runtime** 以节点级 Device Plugin 为核心，通常通过 DaemonSet 部署到各数据面节点，用于管理机械臂（ROS 1/2）和摄像头硬件。Camera、ROS 1 和 ROS 2 控制器均可独立选择作为本地子进程运行、作为专用 Pod 运行或保持禁用。它与 Agent 集成，将物理设备作为 Kubernetes 设备资源（`rlinf.io/device`）暴露，使训练 Task 可以像申请 GPU 一样申请机械臂和摄像头。

**组件概览**：

| 组件 | 职责 |
|-----------|---------------|
| Device Plugin | 向 kubelet 注册 `rlinf.io/device`；检测节点本地硬件；向 Task Pod 注入 socket 和 CLI 二进制 |
| Mutating Webhook | 自动向申请 `rlinf.io/device` 的 Pod 注入 `devinit` init 容器；管理 CA 证书和 serving 证书 |
| ros-controller | 管理 ROS 1（`roscore` + `roslaunch`）机器人生命周期；通过 Unix socket 暴露 gRPC API |
| ros2-controller | 管理 ROS 2 机器人生命周期；通过 Unix socket 暴露 gRPC API |
| camera-controller | 管理摄像头（V4L2 / RTSP / RealSense）生命周期；ffmpeg 转码；通过 Unix socket 暴露 gRPC API |
| CLI（rosctr / camctr） | 挂载到 Task Pod 中的命令行工具，用于直接控制机器人/摄像头 |

**设备生命周期归属**：

- Device Plugin 负责硬件检测（V4L2 摄像头、机器人控制器）、向 kubelet 注册、在分配时向 Pod 注入 Unix socket 与 CLI 二进制，以及在 Pod 终止时清理并归还设备。
- Mutating Webhook 负责向申请 `rlinf.io/device` 的 Pod 注入 `devinit` init 容器；该 init 容器在任务容器启动前，在 Pod 的网络命名空间内准备 macvlan 接口。
- 任务容器通过 Pod spec 中的 `rlinf.io/device` 资源申请设备，并通过注入的 Unix socket 以 gRPC 与 ros-controller / camera-controller 通信。

## 5. 跨集群 Pod 网络数据流

以 Pod A（集群北京）访问 Pod B（集群上海）为例：

```mermaid
graph LR
    PA[Pod A 进程] --> SA[Sidecar A<br/>TUN + gVisor 拦截]
    SA --> NSA[NodeServer A<br/>依据 DomainPeer 做路由判定]
    NSA -->|同集群：直接 TCP| SB[Sidecar Proxy B]
    NSA -->|跨集群：SSH 中继| SRV[Server]
    SRV --> NSB[NodeServer B]
    NSB --> SB
    SB --> PB[Pod B 进程]
```

Sidecar 拦截 Pod A 的出站流量并交给本地 NodeServer，由其依据 DomainPeer 信息解析目标虚拟 IP。同集群目标直接拨号；跨集群目标经该 Domain 的 SSH transport 中继到 Server，Server 按 Domain 证书授权后转发到目标集群的 NodeServer，再交给目标 Pod 的 Sidecar Proxy。

## 6. 安全体系

### 6.1 证书层次

```mermaid
graph TD
    ca[CA 根证书]
    ca --> agent[Agent 证书<br/>X.509<br/>数据面接入]
    ca --> domain[Domain 证书<br/>X.509<br/>跨集群通信]
    ca --> ssh[SSH-Guest 证书<br/>SSH<br/>用户 SSH 登录]
```

### 6.2 权限模型

| 证书角色        | 权限                               |
| ----------- | -------------------------------- |
| `agent`     | 接入 Server 隧道，代理 K8s API 请求       |
| `domain`    | 访问同 Domain 下的 Pod，建立跨集群网络连接      |
| `ssh-guest` | 使用租户登记的公钥认证，通过堡垒机访问本租户的 Worker |
| `admin`     | 证书签发/吊销和 Kubernetes impersonation |

### 6.3 租户边界

**租户系统。** Gateway 从应用库解析租户成员关系、租户角色和基础设施分配，按租户范围处理业务请求，并为新资源记录所属租户和创建者。Controller Manager 与 Agent 将归属信息从 Workflow 传递到 Job、Task 和 Pod。租户 ID 标识跨集群的资源所有者，Kubernetes 命名空间标识工作负载的运行位置。见[用户、租户与业务命名空间](developer-guide/tenancy.md)。

**用户身份。** Gateway 从身份提供者获取稳定的用户 ID 和平台角色，从租户存储读取成员角色，并结合任务仅限创建者启停等资源规则授权。见[接入用户系统](developer-guide/user-system.md)。

### 6.4 用户 SSH 访问

Gateway 管理个人 SSH 公钥并向 Core 发布访问策略。Server 验证凭据，授权经所属 Agent 打开的 Pod 通道。详见 [API 参考](api/reference.md)与 [Server 实现契约](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md)。

## 7. CRD 资源模型

```mermaid
flowchart LR
    job["Job<br/><i>Cluster</i>"]
    task["Task<br/><i>Namespaced</i>"]
    node["Node<br/><i>Namespaced</i>"]
    domain["Domain<br/><i>Cluster</i>"]
    dp["DomainPeer<br/><i>Namespaced</i>"]

    wf -->|"1:N"| job
    job -->|"1:N"| task
    task -->|"NodeSelector"| node
    task -->|"所属 Domain"| domain
    domain -->|"1:N"| dp
```

## 8. 关键设计决策

平台级技术选型及其取舍记录在其约束的代码与规则旁边。控制面选用 kcp 作为兼容 Kubernetes 的 API Server 的原因见[项目设计原则](developer-guide/design-principles.md)；跨集群中继选用 SSH 而非 VPN、流量拦截选用 TUN + gVisor 而非 iptables/CNI 的取舍见 [network 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/README.md)。
