# GPU 集群接入

## 概述

接入 Kubernetes 数据面需要 Cluster、Agent 证书及供 `rlarkadm` 使用的 `DeployConfig`。创建只声明空范围，不签发凭据，也不加载部署默认值。签发在接入管理中显式执行，与连接观察分开。

`rlarkadm` 仍安装独立 cluster/node 工作负载，使用规范的 `--agent-type=kubernetes`，节点启动责任默认 external。手工 Agent 启动文件是不同 schema，不是这里的 DeployConfig。本机 embedded 组合及启动校验/脱敏诊断见 [Agent 指南](agent.md) 和 [配置参考](../reference/configuration.md)。managed 部署和 Docker/Raw 执行仍不支持。

## 通过 UI 获取证书

### 第一步：签发集群证书

1. 登录管理平台 `http://<host>:5173/admin`。
2. 打开**集群管理**中的集群列表，选择**创建集群**。
3. 在浮动面板中选择**集群统一接入（Kubernetes）**，输入集群 ID，例如 `my-cluster-01`。
   使用 1–57 个小写字母、数字或连字符，首尾必须为字母或数字。
4. 选择**创建集群**并打开已创建集群；此时不签发凭据。
5. 在**接入管理**选择**添加接入凭据**，核对只读集群 ID，再选择**签发并生成部署文本**。
   关闭前使用复制或显示操作保存默认遮罩的 YAML。部署默认值加载失败影响签发，不影响创建。

该值是 Agent 的证书身份，不是任意格式的展示名称。统一 Agent 和 NodeOnly 创建都会校验，
后端也会在签发前拒绝非法 ID。详见[证书 API 契约](../api/reference.md)。已有凭据含非法 ID 时，
请选择合法 ID 重新签发并更新对应 Agent 配置，不要直接修改证书或依赖自动大小写转换。

> **截图说明：** 截图来自示例环境，资源名称和数据仅供说明，实际环境会有所不同。

![创建集群](../../images/ui/admin-create-cluster.jpg)

签发不代表已连接。在已有集群的**接入管理**表格中，可通过保存的 Cluster Agent 记录上的
**查看部署材料**重新打开 YAML。凭据记录与生命周期限制见[节点服务接入](node-service-access.md)。

管理员可在**系统配置 > 部署配置**中设置生成 YAML 的默认值，这些字段沿用 `rlarkadm` 的 `DeployConfig` 结构。已配置的控制面与 SSH 地址会覆盖生成值；TLS 验证、Kubeconfig、Agent 镜像、共享 RLark 镜像、镜像拉取策略、镜像拉取 Secret 和 containerd socket 也会在有值时写入 YAML。打开保存的 Cluster Agent 记录时会使用当前默认值重新生成 YAML。

!!! warning "保护 YAML"
    页面显示的 `agent-key` 是私钥。请安全保存复制的 YAML，且不要在其他集群复用。

### 第二步：完善部署 YAML

UI 输出与 `rlarkadm` 接受的 `DeployConfig` 一致：

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://<control-plane>:8443

cert:
  ca-cert: |
    -----BEGIN CERTIFICATE-----
    <CA 证书>
    -----END CERTIFICATE-----
  agent-cert: |
    -----BEGIN CERTIFICATE-----
    <Agent 证书>
    -----END CERTIFICATE-----
  agent-key: |
    -----BEGIN PRIVATE KEY-----
    <Agent 私钥>
    -----END PRIVATE KEY-----

kubernetes:
  kubeconfig: ~/.kube/config
  agent-image: ghcr.io/rlinf/rlark:v0.1.1
  image: ghcr.io/rlinf/rlark:v0.1.1
```

将 `kubernetes.kubeconfig` 替换为可向目标集群部署资源的 kubeconfig，并设置可用的 Agent 和 RLark tools 镜像。`kubernetes.image` 提供必需 Task tools 及可选网络/SSH 功能；Kubernetes cluster Agent 会在启动时拒绝为空或纯空白的值。仅设置 `kubernetes.agent-image` 不会提供 tools 镜像。所有可用字段参见[配置参考](../reference/configuration.md)。

### 第三步：安装数据面

将完善后的 YAML 保存为 `deploy-data-plane.yaml`，再从受信任的管理主机运行：

```bash
rlarkadm install -f deploy-data-plane.yaml
```

UI 不会生成此命令，也不会代为执行。

### 第四步：验证注册

1. 返回**集群管理** → **集群列表**或**节点管理**。
2. 等待 Agent 连接并同步节点。
3. 确认集群在线，且预期 Worker 节点已经出现。

![验证集群节点](../../images/ui/admin-clusters-nodes.jpg)

## 通过 CLI 获取证书

自动化场景可签发 Agent 证书并使用仓库维护的部署示例：

```bash
rlarkctl sign \
  --role=agent \
  --client-id=agent-my-cluster-1 \
  --output=/tmp/agent-certs

rlarkadm install -f apps/rlark/docs/examples/deploy-data-plane.yaml
```

安装前请更新示例中的 Server 地址、证书内容或路径、kubeconfig 和镜像。

## 添加调度元数据

使用节点管理的批量编辑器设置城市、一个或多个云算力/端算力/真机分类、GPU 型号或设备型号，也可批量执行暂停调度/恢复调度（Pause Schedule/Resume Schedule）。字段存储在控制面的 Node CR 上，并会在 Agent 刷新 Kubernetes 发现状态时保留。

## 运行冒烟测试

从业务平台创建一个小型 Job，为 Worker 选择刚接入的集群并填写可用镜像后提交。确认 Worker 进入 Running、日志可查看；如果镜像提供 Shell，再确认 WebTerminal 可以打开。

## 故障排查

| 症状 | 排查方向 |
|------|---------|
| Worker WebTerminal 提示 Cluster Agent 已断开 | 检查 Cluster Agent Deployment 及其到 Server 的隧道。Cluster Agent 的服务账号需要在负载命名空间拥有 `pods/exec` 的 `create` 权限。隧道恢复后重新打开终端。 |
| Agent 无法连接 | Server 地址、CA/Agent 证书是否匹配、出站网络 |
| 集群显示离线 | Agent Deployment 日志和证书有效期 |
| 节点未出现 | Agent 模式、本地 RBAC、节点控制器日志 |
| Job 无法调度 | 所选集群、节点选择器、资源申请、镜像拉取状态 |

## 注册管理

- 每个数据面集群分别签发 Agent 证书。
- 复制的部署 YAML 含有 `agent-key`，必须按 Secret 保护。
- 使用 `rlarkctl sign` 轮换证书，并重新部署受影响的 Agent。
