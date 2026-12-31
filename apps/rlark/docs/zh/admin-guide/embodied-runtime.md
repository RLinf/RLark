# 具身设备接入

## GPU 集群 vs. 具身设备

RLark 可以管理两类计算资源。标准 GPU 集群接入请参见 [GPU 集群接入](data-plane.md)。

| | GPU 集群接入 | 具身设备接入 |
|---|---|---|
| **目标** | 云端 / 自建 GPU 集群 | 带有机器人、摄像头等物理设备的边缘集群 |
| **Agent** | `rlark-agent` 连接集群到控制面 | 同一个 Agent，额外需要 **Device Plugin** 注册设备 |
| **资源类型** | `nvidia.com/gpu`、CPU、内存 | `rlinf.io/device-*`（机器人、摄像头等） |
| **工作负载** | 标准 Ray 强化学习训练 | 需要与真实硬件交互的 RL 训练（机器人、摄像头） |
| **网络** | 集群内或通过 Domain 跨集群 | 可能需要宿主设备透传或 macvlan 连接固定 IP 机器人 |

两者使用相同的[集群证书流程](data-plane.md)。关键区别在于**接入后集群上运行什么**：GPU 集群只需要 Agent，而具身设备集群还需要 **Embodied Runtime** 来发现和管理物理设备。

## 什么是 Embodied Runtime？

Embodied Runtime（`apps/embodied-runtime`）使机器人和摄像头能够作为可调度设备参与 RLark 训练任务。它由 Kubernetes Device Plugin、基于 gRPC 的 ROS 1/ROS 2/摄像头控制器以及 CLI 工具组成。深入了解内部细节请参见 [Embodied Runtime 参考](../developer-guide/embodied-runtime-reference.md)。

## 架构

Embodied Runtime 有三层结构：

| 层次 | 组件 | 说明 |
|------|------|------|
| Device Plugin | `device-plugin` | 向 Kubernetes 注册设备资源（`rlinf.io/device-*`） |
| 控制器 | `ros-controller`, `ros2-controller`, `camera-controller` | 管理设备生命周期的 gRPC 服务 |
| Webhook | Mutating Webhook | 可选地注入 `devinit` init container，用于 macvlan 网络 |

### 工作原理

1. **Device Plugin** 向 kubelet 注册并申报 `rlinf.io/device[-<model>]` 资源。
2. 收到 `Allocate` 请求时，把宿主 socket 目录（`/var/run/rlark`）只读挂载到 `/var/run/rlark-device`，并注入 CLI 目录（`/opt/rlinf/bin`）注入业务 Pod，并通过 `RLINF_EMBODIED_*` 环境变量告知可用运行时。
3. 业务 Pod 用挂载的 CLI（或直接走 gRPC）驱动硬件。

业务容器应通过注入的 `RLINF_EMBODIED_*_SOCKET_PATH` 连接服务，而不是硬编码宿主路径。独立的只读挂载避免开放宿主目录写权限，也不会与任务的 `/var/run/rlark/ssh`、`/var/run/rlark/processes` 挂载冲突。启用 webhook 时，临时初始化或监听失败会限速重试直到成功或进程停止，不影响设备分配；`failurePolicy: Ignore` 下重试期间仍可能放行未注入初始化容器的 Pod，恢复后不会补注入已有 Pod。

Addon 的 Ready 等待工作负载观察最新 generation，且全部期望副本使用当前配置并已 Ready。不额外检查 minReadySeconds，也不保证 webhook 能力已就绪。partition、OnDelete 等保留旧 Pod 的更新方式，需要替换旧 Pod 后才会 Ready。

## 前置条件

- 具有兼容边缘节点的 Kubernetes 集群
- Go 1.26+（从源码构建时需要）
- Docker（用于容器镜像）
- 目标节点上可访问的宿主设备
- 机器人控制器需要 `hostPID: true` 和 `privileged: true`（ROS 1 需要 PID 命名空间访问）

## 部署

### Helm（推荐）

直接使用 Embodied Runtime Helm Chart 部署时，可通过 `config.ros2` 配置 ROS 2。RLark Addon 提供可选的 `ros2Enabled` 开关，通过高级配置（YAML）（`chartValues`）配置原生的 `config.ros2` 字段。

ROS、Camera、ROS2、Webhook 均为可选且默认关闭。Addon 开关仅提供 true、false，默认 false；开关优先于高级 YAML 中对应的 enabled 字段。镜像和控制器配置仅在对应控制器启用后生效。高级配置（YAML）接受单文档原生 YAML map，可配置 model、hostDevices、控制器 types 等；优先级为组件默认配置 < 高级 YAML < 独立参数（含开关默认值）< 管理的命名空间，map 递归合并，列表整体替换。

```bash
helm install embodied-runtime ./apps/embodied-runtime/charts/embodied-runtime \
  --namespace rlark-system \
  --create-namespace \
  --set config.ros.enabled=true \
  --set config.camera.enabled=true
```

### Device Plugin 配置

配置设备插件，声明节点上可用的设备：

```yaml
# device-plugin-config.yaml
device_count: 1

host_devices:
  - host_path: /dev/video0
  - host_path: /dev/ttyUSB0
    permissions: rw

host_macvlans:
  - host_nic: eno1
    name: macvlan0
    ip: 172.16.0.0/24
    # gateway: 172.16.0.1

camera:
  manager_mode: local
  socket: /var/run/rlark/camera-ctrl.sock

ros:
  manager_mode: local
  socket: /var/run/rlark/ros-ctrl.sock

ros2:
  manager_mode: disabled
  socket: /var/run/rlark/ros2-ctrl.sock
```

每个控制器都支持 `disabled`（不启动）、`local`（作为 Device Plugin 子进程运行）和 `pod`（作为由 Device Plugin 管理的独立 Pod 运行）三种模式。

### 宿主设备透传

对于 USB 摄像头等简单设备，使用 `host_devices` 直接透传设备文件：

```yaml
host_devices:
  - host_path: /dev/video0
    # container_path: /dev/video0
    # permissions: rwm
```

### Macvlan 网络机器人

对于具有固定 IP 的网络机器人，使用 `host_macvlans`：

```yaml
host_macvlans:
  - host_nic: eno1
    name: macvlan0
    ip: 172.16.0.0/24
    # ip_start: 172.16.0.100
    # ip_end: 172.16.0.149
    # gateway: 172.16.0.1
```

使用网络地址自动选址时，`ip_start` 和 `ip_end` 可以同时省略（该 `/24` 从 `.100` 开始，至 `.254` 后回绕到 `.1`），或同时指定同子网的可用 IPv4 闭区间。固定主机地址不能配置范围。共享二层网络时，用 `nodeOverrides.<node>.host_macvlans` 为各节点划分不重叠的范围，例如 `.100–.149` 和 `.150–.199`，避开 DHCP、网关和固定设备。插件只协调本节点；外部设备可能不响应 ARP。

已配置的 Setup 请求遇到地址耗尽、冲突、扫描或主动探测错误时会导致初始化失败。检查插件日志、网卡权限和地址池，修复后重试。升级不会修改运行中的 Pod；对已有重复地址保留一个使用者，逐个重建其余 Pod，核对 `ip -4 addr show dev macvlan0`。参见[分配机制和可见范围](https://github.com/RLinf/RLark/blob/main/apps/embodied-runtime/pkg/netmac/README.zh-CN.md)。

独立 Helm 安装的 `webhook.enabled` 默认关闭；启用它并配置 `config.hostMacvlans` 或非空的 `nodeOverrides.<node>.host_macvlans`。RLark 内置 Addon 采用 chart 默认值（model 为空，控制器和 webhook 关闭）；**宿主 macvlan 配置**（`hostMacvlans`）参数不会开启 webhook。需要自动注入 devinit 时，将 `webhookEnabled` 开关设为 true。插件 DaemonSet 的 `hostPID` 也由这些列表自动推导。业务 Pod 不会因此获得 `hostPID`、`hostNetwork` 或 privileged 权限。

启用 `--webhook` 时每个插件都会启动 webhook，包括本节点未配置宿主 macvlan 的情况，以保证同模型端点的准入行为一致。Handler 匹配本地插件注册的资源，注入一个 `rlark-devinit` init 容器，并在 requests/limits 中声明该资源的一个单位；Allocate 提供 socket 和二进制挂载；初始化使用业务 Pod 所在节点的本地设备服务，devinit 跳过 hostNetwork Pod，本地不存在初始化 socket 时跳过初始化。此匹配行为不覆盖不同模型共用一个 webhook Service 的场景。

直接使用 chart 并启用 webhook 时，移除全部宿主 macvlan 配置会使渲染结果不再包含网络资源。Agent apply 保留运行时管理的 webhook `caBundle`，按 Addon inventory 清理归属资源。`failurePolicy` 保持 `Ignore`：webhook 不可用时可能放行未完成初始化的 Pod。

更新 Agent 和 Gateway 以获取内嵌 chart/参数目录，更新 UI 以获取设备编辑器；不需要修改 CRD。不要让 Addon 和独立 Helm release 同时管理同一套设备插件资源。

### 控制器 Pod

完整的控制器 Pod 规格、Manager 模式和组网细节请参见 [Embodied Runtime 参考](../developer-guide/embodied-runtime-reference.md)。

## 验证

部署后验证 Embodied Runtime 是否正常工作：

```bash
# 1. 检查 Device Plugin 运行状态
kubectl get pods -n rlark-system -l app.kubernetes.io/name=embodied-runtime,app.kubernetes.io/component=device-plugin

# 2. 验证设备资源已注册
kubectl describe node <node-name> | grep rlinf.io/device

# 3. 测试机器人发现（在 Worker 内）
rosctr list

# 4. 测试摄像头发现（在 Worker 内）
camctr list
```

## 安全

部署真实机器人时：

- 仅在兼容的边缘集群部署控制器
- 先用非生产设备验证发现与分配流程
- 确认宿主机运行时依赖和设备访问权限
- 操作真实硬件前遵循 [安全清单](../developer-guide/device-integration.md) 中的真实设备安全要求

## 参考

| 资源 | 路径 |
|------|------|
| Embodied Runtime 参考 | [完整技术参考](../developer-guide/embodied-runtime-reference.md) |
| Embodied Runtime README | `apps/embodied-runtime/README.zh-CN.md` |
| 部署示例 | `apps/embodied-runtime/docs/examples.zh-CN.md` |
| gRPC API 参考 | `apps/embodied-runtime/docs/proto-api.zh-CN.md` |
| Helm Chart | `apps/embodied-runtime/charts/embodied-runtime/` |
| 设备集成指南 | [新设备适配](../developer-guide/device-integration.md) |
