# 核心概念

## 1. 资源层次

RLark 采用多层资源抽象，从底层基础设施到上层具身智能工作负载逐层封装：

```
  │
  └── Job  ──── 训练作业（一个完整的具身智能任务）
        │
        └── Task  ──── 任务单元（Actor/Rollout/Env 等角色）
              │
              └── K8s Workload / Docker Container  ──── 底层运行时
                    │
                    └── Pod / Container  ──── 实际运行的工作负载
```

**具身智能场景**：典型流水线包括 GPU 集群训练策略模型、端侧设备（机械臂、传感器）在物理环境中执行策略、数据回流到训练 —— 全链路通过同一平台编排。

## 2. Domain（网络域）

Domain 是 RLark 中**虚拟网络分组和寻址**的基本单位。

### 概念

一个 Domain 代表一个逻辑上的训练网络，同一 Domain 内的 Pod 可以通过虚拟 IP 通信，跨集群转发会校验 Domain 归属。Domain 不会隔离底层集群、节点、运行时、存储或普通 Kubernetes 网络；需要隔离时，仍须使用基础设施提供的网络策略和安全控制。

### 关键属性

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Domain
metadata:
  name: ppo-experiment-1
spec:
  cidr: "10.0.1.0/24"    # 该 Domain 的 IP 子网
status:
  ipAllocations:          # 已分配的 IP 列表
    - ip: "10.0.1.1"
      pod: "default/ppo-cartpole-v1-actor-head-0"   # 上报该 IP 的 Pod，namespace/name
      task: "default/ppo-cartpole-v1-actor-head"    # 归属的 Task，namespace/name
      job: "ppo-cartpole-v1"                        # 拥有该 Task 的 Job 名称
```

### 设计意图

- **网络隔离**：不同具身智能任务（如团队 A 的机械臂操作实验和团队 B 的导航实验）分配到不同 Domain，互不干扰
- **IP 管理**：Controller-Manager 的 Domain Controller 负责分配 IP 子网，并为每个工作负载分配唯一 IP
- **证书粒度**：每个 Domain 有独立的 X.509 证书，跨集群通信时携带 Domain 证书做身份认证

## 3. DomainPeer（域对等体）

DomainPeer 是 Domain 在**某个数据面集群中的视图**，由 Domain Controller 自动创建。

### 概念

每个 Domain 在每个数据面集群中有一个对应的 DomainPeer 对象，包含该 Domain 在该集群中所有 Pod 的集合。

### 关键属性

```yaml
apiVersion: rlinf.io/v1alpha1
kind: DomainPeer
metadata:
  name: ppo-experiment-1
  namespace: agent-beijing    # 该 Agent 的 workspace
spec:
  cert: "-----BEGIN CERTIFICATE-----..."  # Domain 证书
  key: "-----BEGIN PRIVATE KEY-----..."   # Domain 私钥
  prefixLen: 24
  pods:
    - name: "actor-head-0"
      namespace: "default"
      uid: "abc-123"
      ip: "10.0.1.1"           # Domain 虚拟 IP
      localIP: "172.17.0.5"    # 实际 Pod IP（k8s 集群内）
      node: "node-01"
      globalNamespace: "agent-beijing"
```

### 用途

- **路由表**：NodeServer 通过 DomainPeer 查找目标 Pod 所在集群和实际 IP
- **证书分发**：DomainPeer 携带 Domain 的证书和私钥，Agent 通过它建立跨集群 SSH 隧道
- **自动更新**：Pod 创建/删除时，Domain Controller 自动更新 DomainPeer 的 pods 列表
- **归属关系**：Domain Controller 会为它管理的每个 DomainPeer 打上 `rlinf.io/domain` 标签、`rlinf.io/domain-name` 注解、`rlark.io/parent-uid` 注解，并设置指向 Domain 的 controller `OwnerReference`。标签记录的是摘要，可读的 Domain name 在注解中，规则见 [API 约定](developer-guide/api-conventions.md)。Domain 是 cluster-scoped 资源，因此可以拥有 namespaced 的 DomainPeer，删除 Domain 时 Kubernetes 会自动回收其 DomainPeer。元数据表明属于其他 Domain 的 DomainPeer 绝不会被修改或删除；在这套元数据出现之前创建的 DomainPeer 只会被收养一次，之后不再写入。

## Cluster（集群）

Cluster 是集群作用域的管理分组，`spec.agentNamespace` 标识 Node 成员范围。
管理形态与运行时独立：**ClusterAgent** 表示 Kubernetes 统一管理，**NodeOnly**
表示分散节点服务，可同时包含 Docker 与 Raw Node。旧对象缺省形态时属于
ClusterAgent；NodeOnly 管理健康不授予任务执行就绪。字段／状态合同见
[CRD 参考](reference/crd.md)，接入步骤见[节点服务接入](admin-guide/node-service-access.md)。

## 4. Node（计算节点）

Node 代表数据面集群中的一个**物理/虚拟计算节点**。

### 概念

Kubernetes Node 由 Agent Push 控制器上报发现的地址和资源。开发中的 Docker/Raw
服务 Node 通过认证节点服务接入登记，不表示已发现业务容量或支持执行。
期望标签（`spec.nodeLabels`）、底层注解（`spec.nodeAnnotations`）、实际观察与
落实反馈彼此独立。控制面管理员 annotations 与底层 annotations 相互独立；参见
[节点与资源管理](admin-guide/nodes.md)。

### 关键属性

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Node
metadata:
  name: gpu-node-01
  namespace: agent-beijing
  labels:
    nvidia.com/gpu: "true"
spec:
  agentType: Kubernetes
  unschedulable: false
status:
  phase: Online
  addresses:
    - type: InternalIP
      address: "10.0.1.23"
    - type: Hostname
      address: "gpu-node-01"
  capacity:
    cpu: "32"
    memory: "128Gi"
    nvidia.com/gpu: "8"
  allocatable:
    cpu: "30"
    memory: "120Gi"
    nvidia.com/gpu: "8"
  used:
    cpu: "6"
    memory: "24Gi"
    nvidia.com/gpu: "2"
  capabilitySnapshot:
    runtime:
      type: Kubernetes
      version: "containerd://1.7.0"
      workloadKinds: ["rlinf.io/ray"]
    network:
      hostNetwork: true
    devices:
      - category: nvidia.com/gpu
        count: 8
        available: 6
  nodeInfo:
    architecture: amd64
    operatingSystem: linux
    kernelVersion: "5.15.0-91-generic"
    agentVersion: "0.1.0"
```

### 用途

- **资源感知**：控制面根据 Node 的资源状态做调度决策（通过 NodeSelector）
- **标签管理**：标签变更由 Gateway 直接转发到数据面 Kubernetes Node；Agent 将结果标签集上报到 `status.observedNodeLabels`
- **污点管理**：通过 `unschedulable` 字段控制节点是否可调度

### 管理员标注

管理员以 Annotation 形式在 Node CR 上附加业务元数据 —— 物理位置、一个或多个节点分类、GPU 型号、具身设备型号。这些 Annotation 归管理员所有：Agent 刷新 Kubernetes 自动发现状态时会保留它们，从而把运维意图与发现到的事实分开。键名参考、编辑流程，以及这些元数据如何影响节点可见性与上报资源，参见[节点与资源管理](admin-guide/nodes.md)。

## 5. Node 暂停调度与恢复调度（Pause Schedule/Resume Schedule）

通过 `unschedulable` 字段控制节点是否可调度。

### 概念

设置 `spec.unschedulable: true` 会暂停在该节点上放置新的 **RLark** 工作负载；已有工作负载（包括正在运行的 RLark Task）继续运行。Node Agent 通过在本地 Kubernetes Node 上设置 `rlark.io/unschedulable=true` 标签来落实该意图，所有 RLark 工作负载模板都带有排除该标签的强制 nodeAffinity。RLark 不会写入 Kubernetes Node 对象的 `spec.unschedulable`，因此以这种方式暂停调度的节点仍可接收非 RLark 纳管工作负载的 Pod。

### 使用方式

暂停与恢复调度是对 Node CR 的 `spec.unschedulable` 字段做 PATCH；可执行命令与运维注意事项见[节点与资源管理](admin-guide/nodes.md)。Web UI 在节点详情中为每个节点提供“暂停调度/恢复调度”（Pause Schedule/Resume Schedule）按钮。

## 6. Job（训练作业）

Job 是用户**直接操作的核心资源**，代表一个完整的 RL 训练任务。

### 概念

一个 Job 包含多个 Task 模板，每个 Task 代表训练中的一个角色（如 Actor、Rollout、Env）。Controller-Manager 的 Job Controller 根据模板创建和管理 Task。

分发任何 Task 前，Job Controller 会把所有模板作为一个整体逐一校验。模板名称必须非空且唯一，`runtime.kind`、workload kind/version 与 carrier type/version 必须是非空的开放标识符。对于当前 Job 到 Ray-on-Kubernetes 路径，controller 还要求提供 Pod 模板，并且其中必须且只能有一个名为 `main` 的普通容器。这是实现能力校验，不是通用 Task CRD 约束：CRD 允许省略 `workload.template`，其他 Workload Adapter/Runtime 组合自行定义要求。任一模板无效时，controller 不会创建其中任何 Task，而是在 Job 上报告 `Validated=False` 并通过消息指出失败字段路径；它不会静默跳过单个模板。Agent 会在 Runtime effect 前独立校验所选实现。Job Controller 不校验 Ray head 数量或 head 副本拓扑。

Web UI 保持现有的 Job 和 Workflow 创建、编辑、克隆、生命周期、存储及 Worker 交互不变，但会直接按生成的 CRD 合同序列化数据。新请求使用 `runtime`、`workload`、`carrier`、`placement` 和 `environments`；生命周期操作写入 `spec.suspended`；存储选择写成 Kubernetes 原生 Pod 模板 volume。表单无法表达的卷类型（例如 `emptyDir`、`configMap`、`secret`）以只读方式展示，并在编辑或复制任务时按源定义原样保留。UI 不再发送已移除的 `agentType`、嵌套 `kubernetes.workload`、`stopped`、`pvcStorageMap` 或 `pvcSizeGbMap` 结构。

### 关键属性

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Job
metadata:
  name: ppo-cartpole-v1
  labels:
    framework: ppo
    env: cartpole
spec:
  domain: ppo-experiment-1    # 生成的 Task 接入的虚拟网络
  tasks:
    - name: actor-head
      head: true               # 是否为主节点
      role: Actor              # 角色：Actor/Rollout/Env
      placement:
        nodeSelector:
          nvidia.com/gpu: "true"
      runtime:
        kind: Kubernetes
      workload:
        kind: rlinf.io/ray
        version: v1
        parameters:
          role: head
          prepare:
            inline: pip install -r requirements.txt
          run:
            inline: python main.py --role=head
        carrier:
          type: rlinf.io/kubernetes-deployment
          version: v1
          parameters:
            replicas: 1
        template:
          spec:
            containers:
              - name: main
                image: pytorch/pytorch:2.3.0
                resources:
                  limits:
                    nvidia.com/gpu: "1"
    - name: rollout
      role: Rollout
      runtime:
        kind: Kubernetes
      workload:
        kind: rlinf.io/ray
        version: v1
        parameters:
          role: worker
          headTaskName: ppo-cartpole-v1-actor-head
        carrier:
          type: rlinf.io/kubernetes-statefulset
          version: v1
          parameters:
            replicas: 2
        template: ...
status:
  phase: Running               # Pending/Running/Succeeded/Failed
  startTime: "2026-06-25T03:20:00Z"
  tasks:
    - name: actor-head
      phase: Running
    - name: rollout
      phase: Running
```

### 状态机

```
(空) ──init──▶ Pending ──tasks-running──▶ Running
                     │             │              │
                     │ stop        │ stop         │ all-tasks-succeeded
                     ▼             ▼              ▼
                  Stopping ──cleanup-complete──▶ Stopped    Succeeded
                     ▲
                     │ failed-run stop/restart cleanup
                   Failed
```

`Stopping` 是过渡状态：RLark 会删除子 Task，并等待其 Worker 清理完成。引用的外部 PVC 不由 RLark 管理；由 `ephemeral.volumeClaimTemplate` 创建的 Pod 级临时 PVC 仍由 Kubernetes 管理并随 Pod 删除。停止后再启动终态 Job 会创建新的 Task 和 Worker，但不能据此假定持久存储为空。

### 与 Task 的关系

对于未暂停的 Job，只要至少一个 Task 正在运行，且其余 Task 均在运行或已成功，Job 就会显示为 `Running`。如果仍有 Task 等待启动，即使某个 Worker 已经运行，Job 也可能处于 `Pending`。失败的 Job 恢复时，控制器根据同一份 Task 状态更新 Job 阶段和 `Progressing` 条件。

Job Controller 调谐完成后：
- 每个 Task 模板生成一个 Task CR，名称为 `<job-name>-<task-name>`
- Task 带有 `rlinf.io/job` 标签（记录 Job name 的摘要）、`rlinf.io/job-name` 注解（可读 name）和 `rlinf.io/job-uid` 标签。查询时按摘要或按 Job UID 构造 selector；Job UID 标识的是单个 Job 实例，因此不会命中同名旧 Job 的 Task。这些 key 出现之前写下的 Task，需要 Job 控制器协调一次、收敛其元数据之后才能被命中。规则见 [API 约定](developer-guide/api-conventions.md)
- Task 设置 OwnerReference 指向 Job，删除 Job 时级联删除 Task

## 7. Job 停止/启动

通过 Job spec 中的 `suspended` 字段，可以停止和重启 Job，提供对运行中工作负载的手动生命周期控制。

### 概念

将 Job 的 `spec.suspended` 设为 `true` 会启动有序停止流程，但不删除 Job 资源。RLark 等待 Job 及其所有子 Task 和 Worker 停止期间显示 `Stopping`，完成后进入 `Stopped`。`ArchiveTTL`（默认 5 分钟）后，Archive Controller 会从 kcp 删除 Job CR（归档），持久化后端（PostgreSQL 或 Kubernetes Secret，测试模式）保留完整配置和最终状态；之后通过 `POST /jobs/:name/start` 从持久化后端恢复同名同 spec 的新 CR。

停止是一个持久的期望状态开关，而不是边沿触发的命令：它声明 Job 不应处于运行状态，调谐过程会把子 Task 及其工作负载收敛到该状态。重启是相反性质的动作 —— 它不可重复 —— 因此以 Job 层的操作标识承载，只执行一次，而不会在每次调谐时重放。被恢复或重启的对象会获得新的 Kubernetes UID，但保持相同的业务标识，即 Job 名称。

归档把 Job 的业务记录与其管理 API 对象分开。`ArchiveTTL` 之后删除 Job CR 可释放 etcd 和 controller 内存，而持久化后端保留完整记录，使 Job 仍可查询、可恢复。

存储归属遵循同样的划分。RLark 从不管理通过 `persistentVolumeClaim.claimName` 引用的 PVC，也不管理 hostPath 数据；其生命周期由管理员负责，后续 Task 可以引用同一个 claim 并看到相同数据。Pod 级 `ephemeral.volumeClaimTemplate` claim 由 Kubernetes 随每个 Pod 创建和删除，因此不会在停止、重启或删除后保留。

当 Task 模板选中的节点当前都无法接收工作负载时，启动 Job 会被拒绝，调用方会立即得到结果，而不是留下一个卡在 `Pending` 的 Job。以 `spec.suspended: true` 创建的 Job 只是模板，不执行该校验即被接受。

用户可见的操作、状态、存储注意事项和等价 API，参见 [Job 管理](user-guide/jobs.md)。

停止 Workflow 时，RLark 不会删除当前运行的 Job，而是原地保留：仍然活跃的 Job 会被下传 `spec.suspended: true` 并就地停止；已经进入 `Succeeded` 或 `Failed` 的 Job 保留自身结果，不会被改写。Workflow 在其拥有的全部 Job 停稳之前都显示 `Stopping`，停稳后才进入 `Stopped`。恢复 Workflow 会重新派发 DAG，并把存活的 Job 按模板协调回去，从而撤销挂起；已经完成的 Job 不会重跑。Stopped 的 Job 同样会被归档，`ArchiveTTL`（默认 5 分钟）过后其 CR 会从 kcp 删除，此后恢复 Workflow 会按模板重新创建它们。

## 8. Task（任务单元）

Task 是 Job 的**执行单元**，由 Job Controller 自动创建，**用户不应直接创建 Task**。

### 概念

每个 Task 代表一个具体的"训练角色实例"，Agent 的 Pull 控制器监听到 Task 后，创建对应的 K8s 工作负载。

### 关键属性

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Task
metadata:
  name: ppo-cartpole-v1-actor-head
  namespace: agent-beijing
  labels:
    # 标签保存 Job name 的摘要，可读的 name 在注解中。
    # 此处的值就是 "ppo-cartpole-v1" 的摘要，可以重新计算并比对
    rlinf.io/job: sha256.5a188f5d26a67bedd7b6a6cfb0225f20
    rlinf.io/job-uid: 3f0a7c1e-9b42-4d8a-9f3b-2c6d5e1a7b04
  annotations:
    rlinf.io/job-name: ppo-cartpole-v1
spec:
  role: Actor
  placement:
    nodeSelector:
      nvidia.com/gpu: "true"
  runtime:
    kind: Kubernetes
  workload:
    kind: rlinf.io/ray
    version: v1
    parameters:
      role: head
    carrier:
      type: rlinf.io/kubernetes-deployment
      version: v1
      parameters:
        replicas: 1
    template:
      metadata:
        labels:
          app: ppo-trainer
      spec:
        containers:
          - name: main
            image: pytorch/pytorch:2.3.0
  environments:
    - type: rlinf.io/network
      version: v1
      parameters:
        domain: ppo-experiment-1
status:
  phase: Running
  observedNodes: ["gpu-node-01"]
  startTime: "2026-06-25T03:20:30Z"
  conditions:
    - type: Ready
      status: "True"
      reason: PodRunning
```

### 任务角色

| 角色 | 说明 | 典型用途 |
|------|------|----------|
| `Actor` | 执行策略推理，生成训练数据 | PPO 的 Actor 进程 |
| `Rollout` | 环境交互，收集轨迹 | 游戏环境模拟器 |
| `Env` | 环境/辅助服务 | 数据预处理、参数服务器 |

### Runtime 类型

| 形态 | 说明 | 适用场景 |
|------|------|----------|
| `Kubernetes` | 使用 Deployment 或 StatefulSet 作为 Kubernetes carrier 运行 RLark/Ray Task | GPU 集群大规模训练 |
| `Docker` | 在显式启用执行的指定节点上运行 UniversalPod 容器组（预览） | 单机容器组评估，见[能力矩阵](overview/capabilities.md) |
| `Raw` | 计划中的 Provider，把统一 Pod template lowering 为宿主机进程；当前未实现、未广告 | 裸金属服务器、嵌入式设备 |

`runtime.kind`、`workload.kind` 与 `workload.carrier.type` 是开放标识，而不是 CRD enum。开放性使 Provider 可在不替换 Task Schema 的情况下扩展，但不表示相应能力已受支持。Agent 必须在任何外部副作用前解析已注册 Provider 与 Adapter，并完成能力校验。Workload 语义使用 `kind`、`version` 和 `parameters`；carrier 独立使用 `type`、`version` 和 `parameters`。`environments` 是有序列表，同一种 Environment 可使用不同参数重复装配。

内置 Environment 类型：

| 类型 | 说明 | 参数 |
|------|------|------|
| `rlinf.io/network` | 加入跨集群网络域 | `domain` |
| `rlinf.io/ssh` | 注入 SSH 公钥并启动 `sshd` sidecar | `authorizedKeys`、`port` |
| `rlinf.io/tensorboard` | 暴露 TensorBoard 服务 | `logDir` |
| `rlinf.io/shared-memory` | 将 memory-backed `emptyDir` 挂载为所有 regular 容器的 `/dev/shm` | `size`（如 `512Mi`、`1Gi`） |

**具身智能场景映射**：

```mermaid
graph LR
    subgraph Cloud["云端 (k8s)"]
        Training["训练 (GPU)"]
        Env["环境模拟 (Env)"]
    end
    subgraph Edge["端侧 (k8s / Docker / Raw)"]
        Robot["机械臂 (推理)"]
        Camera["摄像头 (传感器)"]
    end
    Training -->|"梯度"| Robot
    Training <-->|"数据"| Robot
    Env -->|"控制"| Camera
    Env <-->|"观测"| Camera
```

## 9. Pod（容器实例）

Pod CR 是数据面 Pod 的**控制面镜像**，由 Agent 的 Push 控制器上报。

### 概念

当数据面集群中创建了 Pod 后，Agent 的 Pod Push 控制器会将 Pod 信息上报到控制面，创建对应的 Pod CR。Pod CR 包含 Pod 的标识信息（名称、所属 Task）和运行状态（IP、节点、阶段）。

当本地数据面 Pod 不存在后，对应的管理面 Pod CR 会被清理。

### 用途

- **状态追踪**：控制面通过 Pod CR 了解底层 Pod 的实时状态
- **SSH 查找**：Server 的 PodCache 基于 Pod CR 快速定位 Pod 所在 Agent
- **日志查询**：Gateway 通过 Pod CR 找到 Pod 所在 Agent，转发日志请求

## 10. 资源关系总结

```mermaid
graph TD
    job -->|"1:N"| task["Task<br/>(Namespaced: agent-{id})<br/>任务执行单元"]
    task -->|"1:1 (K8s workload)"| workload["Deployment /<br/>StatefulSet<br/>(本地 k8s 集群)"]
    workload -->|"1:N"| pod["Pod + Sidecar<br/>Agent Push 上报 → Pod CR"]
    domain["Domain<br/>(Cluster scoped)<br/>网络隔离"] -->|"1:N (每个集群一个)"| dp["DomainPeer<br/>(Namespaced: agent-{id})<br/>Pod 路由表"]
    node["Node<br/>(Namespaced)<br/>计算节点信息"]
```

## 11. 命名约定

| 命名空间前缀 | 含义 | 示例 |
|-------------|------|------|
| `agent-` | Agent 的 workspace | `agent-beijing-01` |
| `rlark-system` | Agent 创建的默认 namespace | `rlark-system` |
| Label `rlinf.io/job` | 所属 Job name 的摘要（见 [API 约定](developer-guide/api-conventions.md)） | `rlinf.io/job=sha256.<32 位十六进制>` |
| Annotation `rlinf.io/job-name` | 所属 Job 的可读 name | `rlinf.io/job-name=ppo-cartpole-v1` |
| Label `rlinf.io/job-uid` | 所属 Job 的 UID | `rlinf.io/job-uid=3f0a7c1e-9b42-4d8a-9f3b-2c6d5e1a7b04` |
| Annotation `rlinf.io/ray-role` | Ray 集群角色 | `head` / `worker` |

## 12. Ray 集群集成

Ray 是一种 Workload 实现，由版本为 `v1` 的 `rlinf.io/ray` workload 类型选中，其配置是承载在 `spec.workload.parameters` 中的类型化 Task 声明：角色、head Task 引用，以及内联的 prepare 和 run 脚本。Job Controller 从 replica 数量派生总节点数与 rank 范围并写入同一组参数，因此 launcher 无需自行推断拓扑。既有 Ray annotation 仅作为兼容元数据保留，不是新 Task 的有效声明。

Workload Adapter 拥有所有 Ray 特有的部分 —— launcher 环境、head 发现以及 head Service；而进程监督、工具安装和关闭顺序属于 Runtime 能力，不需要任何 Task 声明。head 发现依据声明的 head Task 解析，而不是依据名称匹配，并且必须先证明存在可信的 Job 关系才会接受该引用。Ray 的平台端口是固定的兼容合同：集群 6379、dashboard 8265、metrics 8080、head SSH 22、worker SSH 2222。Task 与 Job 配置控制角色、replica、head Task、domain 以及 prepare 和 run 脚本；重试次数和端口不是 Task 级配置。

关闭顺序以 primary 为先：先停止并等待 Ray launcher 退出，再终止 `sshd` 等辅助进程，因此 Ray 集群不会在 primary 仍在运行时被旁路拆除。

Ray 参数合同、launcher 环境与 head Service 处理，参见 [Ray Kubernetes Workload Adapter 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes/README.md)。进程监督、辅助进程策略与关闭顺序，参见 [Runtime supervision 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes/supervision/README.md)。

## 13. 对象存储与 PVC

RLark 通过 Kubernetes 通用临时卷为训练任务挂载远程存储。

### 概念

每个 Pod 根据卷中的 `ephemeral.volumeClaimTemplate` 获得一个 PVC。该 PVC 由 Kubernetes 管理并随 Pod 删除。

### 配置方式

```yaml
workload:
  template:
    spec:
      volumes:
        - name: data
          ephemeral:
            volumeClaimTemplate:
              spec:
                accessModes: [ReadWriteOnce]
                storageClassName: ceph-rbd
                resources:
                  requests:
                    storage: 10Gi
```

### 工作流程

1. 前端通过 `GET /api/v1/storage/storageclass?clusters=<agent-id>` 获取 RLark 管理的 StorageClass 声明；该操作仅筛选已配置的目标集群，不会查询 Agent。
2. 所选存储类和申请容量写入 `volumeClaimTemplate`。
3. 声明下发完成后，Kubernetes 为每个 Pod 创建一个 PVC，并通过所选 StorageClass 绑定存储。
4. Pod 删除时，Kubernetes 自动删除对应 PVC。

列表中的声明表示已配置的分发意图。PVC 供给还依赖异步下发成功，以及目标集群中的 rclone CSI 驱动正常运行。

`pvcStorageMap` 和 `pvcSizeGbMap` 不属于 canonical Task Schema。请使用 `ephemeral.volumeClaimTemplate`；升级部署时可能需要删除并重建旧 Task 或 Job。

## 14. 用户认证

用户账号代表执行操作的人。Gateway 通过部署选择的身份提供者认证账号，再签发包含稳定用户 ID 和平台角色的短期会话令牌。平台角色决定能否进入管理后台以及执行平台级操作，例如签发证书。

同一账号在不同租户可以承担不同的角色。租户角色决定能做哪些事，具体操作还可能要求用户是资源创建者。SSH 公钥和堡垒机访问有独立的授权范围，见 [SSH 公钥使用指南](user-guide/ssh-keys.md)。

## 15. Addon（组件管理）

Addon 是 RLark 的组件管理系统，允许用户在多个数据面集群中安装、配置和管理第三方组件（设备插件、监控代理等）。

### 概念

Addon 通过三个层次进行管理：

1. **Addon 目录**（`/api/v1/addons`）— 精选的可用 Addon 列表（如 `embodied-runtime-device-plugin`）。每个 Addon 包含 Kubernetes 清单（DaemonSet、ConfigMap、RBAC）和可配置的值。
2. **Addon CRD**（`rlinf.io/v1alpha1/Addon`）— 代表在特定数据面集群中安装的 Addon 实例的 Kubernetes 风格 CR。Spec 指定 Addon 名称、版本和配置值。
3. **Addon 控制器** — Agent 的 Pull 控制器监听 Addon CR，使用配置的值渲染 Addon 清单，并应用到本地 Kubernetes 集群。

### Addon 生命周期

```
目录项 ──安装──▶ Addon CR ──pull──▶ Agent 应用清单
                    │
                    ├── 更新 values ──▶ Agent 重新应用
                    └── 删除 ──▶ Agent 移除清单
```

### Addon 状态

```
Pending ──▶ Installing ──▶ Ready
                │
                └──▶ Failed
                      │
                      └──▶ Upgrading ──▶ Ready
```

### 示例：具身运行时设备插件

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Addon
metadata:
  name: embodied-device-plugin
  namespace: agent-beijing
spec:
  addonName: embodied-runtime-device-plugin
  version: "0.1.0"
  values:
    image: "rlark/embodied-device-plugin:0.1.0"
    nodeSelector: "nvidia.com/gpu=true"
status:
  phase: Ready
  version: "0.1.0"
```

### 关键特性

- **多集群**：每个数据面集群可以安装不同的 Addon
- **可配置**：Addon 的值可通过 `spec.values` 按集群自定义
- **版本化**：Addon 支持通过 `spec.version` 进行版本升级
- **自动应用**：Agent 的 Pull 控制器在 Addon CR 创建或更新时自动应用清单
- **Mutating Webhook**：Device Plugin 内置 mutating admission webhook，自动向申请 `rlinf.io/device` 的 Pod 注入 `devinit` init 容器，在 Pod 网络命名空间中创建 macvlan，无需手动配置

## 16. Web Terminal（Web 终端）

Web Terminal 提供从 Web UI 直接交互式访问 Pod 终端的能力。

### 概念

Web Terminal 允许用户打开任何 RLark 管理的 Pod 的终端会话，无需 SSH 到底层节点或本地安装 kubectl。

### 架构

```
浏览器 ──WebSocket──▶ Gateway ──通过 Server 代理──▶ Agent ──exec──▶ Pod
```

### 工作原理

每个终端会话都运行在单条 WebSocket 上，由 Gateway 经 Server 代理到 Pod 所在的 Agent，Agent 打开容器的 exec 会话并流式传输 I/O。会话在独立的浏览器标签页中打开，因此可以同时为多个 Pod 保持活跃终端，会话存活时长与其 WebSocket 完全一致。由于传输层是纯字节流，Vim 等交互式全屏程序可以正常工作；可打印字符和终端控制键会被转发，而浏览器快捷键与输入法组合输入仍由浏览器处理。Shell 退出会以带退出码的正常关闭上报，使进程退出与传输故障保持可区分。端点合同参见 [API 参考](api/reference.md)；控制台操作流程参见 [Job 管理](user-guide/jobs.md)。

## 17. Pod HTTP Proxy（Pod HTTP 代理）

Pod HTTP Proxy 允许通过 Server → Agent 代理链直接向 RLark 管理的 Pod 发送 HTTP 请求。

### 概念

Pod HTTP Proxy 使用户无需知道 Pod 的真实 IP 地址或建立 SSH 隧道即可向特定 Pod 发送 HTTP 请求。Server 通过 Pod 缓存解析 Pod 位置，并通过 Agent 的本地 HTTP 服务器代理请求。

### 架构

```
客户端 ──HTTP──▶ Gateway ──通过 Server 代理──▶ Agent ──反向代理──▶ Pod (http://<podIP>:<port>/<path>)
```

### 工作原理

请求指定一个 Pod 或一个 Task 加端口。Server 从其 Pod 缓存中把该名称解析为 Pod 的真实地址和归属 Agent，然后通过该 Agent 的隧道把请求反向代理进 Pod。因此调用方无需知道 Pod IP，也不需要任何进入数据面集群的入向路由。代理对 HTTP 方法和负载透明，访问权限由客户端证书的权限决定，而不是由代理本身决定。端点合同参见 [API 参考](api/reference.md)。

### 关键特性

- **无需 Pod IP**：用户只需 Pod 名称或 Task 名称和端口
- **双重解析**：支持通过 Pod 名称或 Task 名称代理
- **基于证书的访问控制**：访问权限由客户端证书的权限决定
- **透明代理**：支持所有 HTTP 方法（GET、POST、PUT、DELETE 等）

## 18. TensorBoard Proxy（TensorBoard 代理）

TensorBoard Proxy 提供基于 Web 的训练指标可视化仪表板（损失曲线、标量摘要、直方图等），可直接从 RLark Web UI 访问，无需对外暴露 TensorBoard 端口。

### 概念

当训练 Task 运行 TensorBoard（监听端口 6006）时，RLark 通过 Gateway 自动代理 TensorBoard UI。用户可以在 Web UI 中点击链接打开 TensorBoard，浏览器通过 Gateway 代理访问。

### 架构

```
浏览器 ──HTTP──▶ Gateway ──代理到 Server──▶ Server ──podproxy──▶ Agent ──▶ Pod:6006 (TensorBoard)
```

### 工作原理

TensorBoard 是显式请求的 Environment，而不是隐式特性：`rlinf.io/tensorboard/v1` Environment Handler 在 `parameters.logDir` 非空时将其声明为可重启的 Kubernetes sidecar，独立于任何 Ray supervisor process。Gateway 在 Task 状态响应中公布生成的代理 URL，并通过 Pod HTTP Proxy 链路提供该仪表板，同时重写页面与静态资源路径，使 UI 在代理前缀下正常工作。因此 6006 端口始终保持在 Pod 内部。端点合同参见 [API 参考](api/reference.md)。

### 关键特性

- **无需端口暴露**：TensorBoard 的 6006 端口保持在 Pod 内部
- **自动代理注入**：Task 列表/详情响应自动包含 `tensorBoardProxy` URL
- **HTML 重写**：代理的 TensorBoard 页面经过重写，确保所有相对和绝对路径正确工作
- **显式集成**：Task 请求以下 Environment 时启动 TensorBoard；它不由 `rlark-tools supervisor` 管理

```yaml
environments:
  - type: rlinf.io/tensorboard
    version: v1
    parameters:
      logDir: /data/tensorboard
```

## 19. SSH 密钥管理

跳板凭据归属于单个租户。多把公钥可以共用登录名，每把公钥有独立的 Pod 登录与端口转发策略。Gateway 将个人设备与账号关联，工作负载仅可新增调用者在当前租户登记的公钥。Job 保存所选公钥的快照，Worker 登录时独立校验该快照。

工作负载通过 `rlinf.io/ssh/v1` 的 `parameters.authorizedKeys` 声明 Task 所需的公钥。Agent 可以将公钥保留在本地执行快照中。可移植计划、远程工作负载传输、Status、日志、错误、修订和操作标识均不包含这些公钥。

操作方式见 [SSH 密钥](user-guide/ssh-keys.md)，目录 API 和存储切换流程见 [API 参考](api/reference.md)和[升级指南](admin-guide/upgrade.md)。

## UniversalPod

UniversalPod 是控制面从 Task 生成的、绑定单节点的期望容器组。即使含有多个容器，一个组仍是一个执行实例。Task UID 标识所属对象实例；节点业务身份和 UID 标识绑定；运行 ID 和版本用于隔离运行及期望定义。Pod 仍是观测实例资源，不承载期望定义。本机 Docker 节点执行是显式启用的 preview，容器字段支持受限。能力边界见 [API 参考](api/reference.md)。


## 20. Tenant（租户）、Membership 与能力

### 概念

**租户**是业务资源的所有者。**用户**是执行操作的身份。**成员关系**将稳定的用户 ID 关联到租户，并记录此人在该租户的角色。同一用户可以属于多个租户，在各租户拥有不同角色。工作负载的租户标签和创建者注解分别标识资源归属和操作者。

**使用绑定**记录平台分配给租户的基础设施资源以及允许的操作。例如，分配节点可让成员看到该节点，具有调度授权后才能向其提交工作负载。

### 关键属性

| 概念 | 标识 | 作用范围 | 说明 |
| --- | --- | --- | --- |
| Tenant | `te-` + 16 位小写十六进制字符，或保留值 `default` | 全局 | `displayName` 需匹配 `^[A-Za-z][A-Za-z0-9_]{0,30}$` 且可修改；ID 不可修改 |
| User | `u-`（人类用户）、`sa-`（服务账号） | 全局 | `u-admin` 与 `u-user` 为内置账号保留 |
| Membership | `m-` 前缀 | 单个租户 | 承载角色集合；删除它即把用户移出该租户 |
| UsageBinding | 不透明 ID | 单个租户 + 单个基础设施资源 | `exclusive` 同一时刻只允许一个租户；`shared` 不受此限制 |

### 角色与能力

租户成员角色决定账号在当前租户中的能力，资源操作还会检查创建者等条件。

| 成员角色 | 可以执行的操作 |
| --- | --- |
| `TenantOwner` | 管理租户设置和成员，并可转移所有者身份。 |
| `TenantAdmin` | 管理租户设置、成员和管理员角色。 |
| `Member` | 查看成员，创建业务资源，管理本人创建的任务。 |
| `Viewer` | 查看租户、成员及获准读取的资源。 |

平台运营人员负责开通租户。暂停、转让所有者和修改租户设置需使用完整 API 模式，见 [Gateway 配置](reference/configuration.md)。租户角色的选择不会改变账号的平台身份。

### 生命周期

租户状态为 `Active` 或 `Suspended`。暂停期间仍可读取，工作负载的变更和执行受到限制。成员仍可修改本人用户名，平台运营人员仍可按原有权限管理资源分配。

`LetRunningFinish` 允许运行中的工作继续。`StopRunning` 记录阻止进一步派生的意图。默认控制器未启用这项限制，已有 Job 仍可继续运行。参见[租户生命周期运维](admin-guide/tenant-operations.md)和[控制器行为](developer-guide/tenancy.md)。

### 与用户认证的关系

第 14 节描述的 `admin` 与 `user` 角色属于平台级，决定调用方是否可以触碰控制面配置。
租户角色是另一个维度，按租户生效：平台 `admin` 可跨租户读取，但不能变更或执行租户工作负载。平台 `user` 按所选租户的成员权限操作。每个租户作用域请求都会同时执行这两重检查。数据模型见
[用户、租户与业务命名空间](developer-guide/tenancy.md)，请求契约见
[API 约定](developer-guide/api-conventions.md)。
