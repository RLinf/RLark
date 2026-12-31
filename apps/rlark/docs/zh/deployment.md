# 部署指南

## 可选的集群直连（预览）

平台管理员可按集群为 Pod 日志和 WebTerminal 配置直连。例如，在采用 OpenYurt 的环境中，先确认目标集群采用 Kubernetes 统一管理，且 Gateway 能访问目标 Kubernetes API。请先核对[服务访问的适用范围](user-guide/clusters-nodes.md)。

### 准备访问权限

Gateway 默认使用 Relay。对于 Kubernetes ClusterAgent 集群，先配置 Gateway 应用数据库。[直连地址策略](reference/configuration.md) 默认为 `*`，包括私网地址。如需限制目标，请在 `rlarkadm` 管理面部署配置顶层设置 `gateway-cluster-access-endpoints: ["api.example.com:6443=192.0.2.10"]`，将示例替换为实际地址。所有 Gateway 副本使用相同策略。限制出站流量，控制台使用 HTTPS。

**凭证明文存储在应用数据库中。** 限制凭证表和备份的访问权限。使用独立身份，在业务命名空间内授予 `pods` 和 `pods/log` 的 `get` 权限，以及 `pods/exec` 的 `create` 权限。确保落位信息可信，禁止不受信主体在校验与访问之间替换 Pod。

准备一份完整的 kubeconfig，要求单一上下文，以及静态令牌或内嵌客户端证书和私钥。默认通过 `certificate-authority-data` 验证服务端证书。没有可信 CA 时，可用 `insecure-skip-tls-verify: true` 代替 CA 数据。此时仍要求 HTTPS，但 Gateway 无法核实服务端身份，冒充服务端的一方可能收到令牌。要恢复验证，请更换凭证，提供 CA 并移除跳过校验的字段。

### 配置并验证直连

1. 在管理后台打开**集群列表**，进入目标集群的**服务访问 → 数据面服务访问方式**。核对集群名称和标有**当前方式**的卡片。
2. 点击**配置凭证**，上传或粘贴 kubeconfig（最大 1 MiB），点击**保存凭证**。首次保存后仍使用标准访问。
3. 等待 Agent 上报至少一个受管 Pod，再点击**测试连接**。测试检查已上报业务命名空间的访问权限，不执行容器命令，也不切换模式。测试结果只对应页面显示的配置版本。
4. 确认所有 Gateway 副本都支持日志和终端直连后，点击**启用直连**。确认**直连访问**标为**当前方式**。在该集群选一个有权限的运行中 Worker，刷新实时 Pod 日志并新开 WebTerminal，分别确认能读取输出、执行命令。

### 切回标准访问与排查

更换凭证或切换模式可能中断现有会话。**切回标准访问**保留凭证。**删除配置**会移除保存的凭证并恢复标准访问。删除集群前请先删除访问配置，并在目标集群单独吊销凭证。轮换凭证时点击**更换凭证**，保存后重新测试并核对当前方式。

测试或启用时遇到 `409`，请刷新页面，确认配置版本未变且目标集群已有受管 Pod 上报，再重试。已选用直连的请求失败时不会自动改走中继，详见 [API 参考](api/reference.md)。

手动测试会重新解析地址。DNS 换址后，新的日志和终端请求仍可能使用旧 IP，持续访问时也最多复用 10 分钟。切换期间建议保持新旧地址均可用。已建立的连接不会自动迁移，失败操作不会自动重放。收到 `400` 时检查 kubeconfig 和地址规则：没有 `*` 时，至少要有一个符合要求的匹配 IP，Gateway 才会查询 DNS。

访问配置的本地查询最多用时 10 秒，目标地址解析和所有命名空间的权限检查共用 20 秒，最终核验和保存另有 10 秒。收到 `422` 时检查目标集群凭证和权限；`502` 时检查目标网络、DNS 和 API 响应速度；`503` 时检查管理 API 和应用数据库。

配置绑定 Cluster UID，同名重建的集群默认使用 Relay。Gateway 首次确认旧实例消失后，至少间隔 24 小时再次确认才删除旧配置及凭证。离线或摘除不会清理配置。配置变更需要成功写入 `cluster_access_changes` 审计表，变更失败时请检查数据库权限。Gateway 的 `/metrics` 提供 `rlark_gateway_cluster_access_operations_total`、`rlark_gateway_cluster_access_duration_seconds` 和 `rlark_gateway_cluster_access_sessions`，终端耗时指准备时间，不表示命令执行完成。

## 1. 部署架构

rlark 支持三种部署方式，适用于不同场景：

| 方式 | 复杂度 | 适用场景 |
|------|--------|----------|
| Docker Compose | 低 | 本地开发、单机测试 |
| Kubernetes | 中 | 生产环境、集群部署 |
| Raw Binary | 高 | 极简部署、嵌入式场景 |

Kubernetes 场景下提供两种部署工具：

| 工具 | 说明 |
|------|------|
| `rlarkadm` | CLI 工具，读取 DeployConfig YAML 直接应用资源 |
| Helm Charts | 标准 Helm Chart，位于 `charts/` 目录下，分为控制面和数据面 |

## 2. Helm Chart 部署

Helm Chart 是 `rlarkadm` 的替代方案，适合已经使用 Helm 管理集群的用户。提供两个 Chart：

| Chart | 说明 |
|-------|------|
| `charts/rlark-control-plane` | KCP、etcd、PostgreSQL、Server、Gateway、Controller Manager、UI |
| `charts/rlark-data-plane` | Agent（Deployment）、Node Agent（DaemonSet） |

### 2.1 控制面

以下控制面命令均需 `/secure/control-plane-values.yaml`，其中提供[配置参考](reference/configuration.md)规定的四个
PostgreSQL 连接；复制并编辑 [Helm values 示例](../examples/control-plane-values.yaml)，使用 `chmod 600` 保护该文件。
按租户节点分配调度还需要示例中的专用读账号，授权流程见[升级指南](admin-guide/upgrade.md)。
核心/Gateway 镜像必须是配套支持启动数据库初始化和 `--storage-managed` 的构建；不含这些能力的旧发布
镜像无法初始化或运行此部署。自动化 Docker/Raw 控制面安装器不受支持，手工开发示例不是正式存储部署路径。

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --create-namespace
```

KCP 模式（默认）下，post-install hook Job 会自动从 KCP 提取 `admin.kubeconfig`、安装 CRD、创建 `rlark-ui-auth` secret。管理员密码可通过以下命令查看：

```bash
kubectl -n rlark-system logs job/kcp-post-install | grep -A2 "Admin password"
```

使用目标 Kubernetes 集群作为管理 API（不部署 KCP/etcd）：

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --create-namespace \
  --set managementApi=kubernetes \
  --set kcp.enabled=false \
  --set etcd.enabled=false
```

`managementApi=kubernetes` 模式下，CRD 由 Chart 直接安装到目标集群。默认 kcp 模式下，由 post-install hook 将 CRD 安装到 KCP。

#### Server 地址

Gateway 与 Controller Manager 需要调用 Server API 签发证书并代理 Agent 请求。Chart 按 Release 命名空间渲染 `--server-address`，取值为 `https://rlark-server.<命名空间>.svc:8443`，因此安装到任意命名空间都会连接同一 Release 的 Server。若需指向其他地址（例如 Server 已暴露到集群外），设置 `serverAddress`：

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --set serverAddress=https://rlark-server.example.com:8443
```

#### 存储配置

```bash
# PVC 存储（生产推荐）
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --set global.storage.type=pvc \
  --set global.storage.storageClass=standard \
  --set global.storage.size=10Gi

# hostPath 存储（单节点）
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --set global.storage.type=hostPath \
  --set global.storage.hostPath=/data/rlark
```

#### 外部数据库

PostgreSQL 为必需依赖。使用 `0600` 权限的 values 文件提供 `db`、`gatewayDB`、`dbMigration`、`gatewayDBMigration`，
不要通过 `--set` 传密码。外部数据库由管理员配置归属/授权，`postgresql.enabled=false` 不部署本地实例。全新内置实例需显式设置
`postgresql.enabled=true` 和独立引导凭据。权威契约见[配置参考](reference/configuration.md)，初始化及恢复流程见
[升级指南](admin-guide/upgrade.md)，包括首次安装的 `--wait`/`--atomic` 限制。`rlarkadm` 自动化控制面存储部署仅支持 Kubernetes。

#### 外部 etcd

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --set etcd.address=https://my-etcd.example.com:2379
```

#### etcd 集群 + hostPath

使用 hostPath 存储部署 3 节点 etcd 集群：

```yaml
# values.yaml
etcd:
  enabled: true
  replicas: 3
  storage:
    type: hostPath
    hostPath: /data/rlark/etcd
```

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --create-namespace \
  -f values.yaml
```

> **注意**：使用 `hostPath` 或 `PVC` 存储重新部署时，需要先删除现有的 etcd PVC：
> ```bash
> kubectl delete pvc -n rlark-system etcd-data-0 etcd-data-1 etcd-data-2
> ```

#### 镜像配置

所有组件镜像都可通过 `values.yaml` 配置。Chart 默认使用无前缀标签
（`rlark:latest`、`rlark-gateway:latest`、`rlark-ui:latest`），而 `make docker-build-*` 默认生成
`rlinf/<image>:latest`。请将 Chart 镜像值覆盖为实际构建并加载的完整标签；例如以
`REGISTRY=rlinf` 构建后设置 `images.server=rlinf/rlark:latest`、
`images.controllerManager=rlinf/rlark:latest`、`images.gateway=rlinf/rlark-gateway:latest`、
`images.ui=rlinf/rlark-ui:latest`。加载名称不同的标签不能满足 Chart 的镜像引用。
从镜像仓库部署时也需要覆盖：

```yaml
images:
  gateway: your-registry/rlark-gateway:v0.0.50
  controllerManager: your-registry/rlark:v0.0.50
  server: your-registry/rlark:v0.0.50
  kcp: your-registry/kcp:v0.30.0
  etcd: your-registry/etcd:3.5.15-0
  ui: your-registry/rlark-ui:v0.0.50

# KCP post-install hook 镜像（需要包含 kubectl 和 shell）
hookImage: your-registry/bitnami/kubectl:1.33.1
```

Gateway 使用 `rlark-gateway` 镜像；Server、Controller Manager、Agent、网络 sidecar 和注入工具使用 `rlark`。
DeployConfig 中分别配置 `gateway-image` 与 `server-image`、`controller-manager-image`、`agent-image`
以及数据面的 `image` 字段。镜像按应用打包，`rlark` 不包含 Gateway 或管理工具。
升级控制面时同时提供核心与 Gateway 镜像引用，只替换共享核心镜像不能更新 Gateway。
Compose 使用 `CORE_IMAGE` 和 `GATEWAY_IMAGE`。本地构建标签需要加载到所有消费它们的集群，
也可使用 `ghcr.io/rlinf/<image>:<version>` 的发布镜像。
镜像构建与发布流程见[本地开发](developer-guide/local-development.md)。

### 2.2 数据面

首先从控制面获取 Agent 证书：

```bash
curl -X POST "http://localhost:8080/api/v1/certificates/agent" \
  -H "Content-Type: application/json" \
  -d '{"cluster_id": "beijing"}'
```

`certs.caCert`、`certs.agentCert`、`certs.agentKey` 没有默认值，任一为空时 Chart 渲染会直接失败。安装时从文件传入，不要把证书和私钥写进 `values.yaml`：

```bash
helm install rlark-data-plane ./charts/rlark-data-plane \
  --namespace rlark-system \
  --set controlPlaneAddress=https://rlark-server.rlark-system.svc:8443 \
  --set-file certs.caCert=ca.crt \
  --set-file certs.agentCert=agent.crt \
  --set-file certs.agentKey=agent.key
```

为 node-agent DaemonSet 启用节点：

```bash
kubectl label node <node-name> rlark.io/enabled=true
```

k3s 或非标准 containerd 路径：

```bash
helm install rlark-data-plane ./charts/rlark-data-plane \
  --namespace rlark-system \
  --set controlPlaneAddress=https://rlark-server.rlark-system.svc:8443 \
  --set agentNode.containerdSocket=/run/k3s/containerd/containerd.sock \
  --set-file certs.caCert=ca.crt \
  --set-file certs.agentCert=agent.crt \
  --set-file certs.agentKey=agent.key
```

## 3. 部署工具：rlarkadm

`rlarkadm` 是 RLark 的部署 CLI，用于安装和卸载控制面、数据面组件。安装时会等待每个 Kubernetes 工作负载就绪，单个组件最长等待 180 秒；当前没有独立的 `health` 子命令。

```bash
# 安装
rlarkadm install -f <配置文件>

# 卸载
rlarkadm uninstall -f <配置文件>
```

### 配置文件结构

一个文件只能描述一个平面，并且只能配置 `kubernetes`、`docker`、`raw` 三种环境中的一种。请从仓库中维护的示例开始修改，不要把控制面和数据面拼到同一个 YAML 文档中：

```yaml
# 控制面
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: control
kubernetes:
  kubeconfig: /path/to/control-kubeconfig
  gateway-image: ghcr.io/rlinf/rlark-gateway:v0.1.1
  controller-manager-image: ghcr.io/rlinf/rlark:v0.1.1
  server-image: ghcr.io/rlinf/rlark:v0.1.1
  kcp-image: kcp:v0.30.0
  ui-image: ghcr.io/rlinf/rlark-ui:v0.1.1
  storage:
    type: pvc
    storage-class: ""
    size: 10Gi
```

`rlarkadm` 会给 Gateway 与 Controller Manager 传入 `--server-address`，使其调用随同部署的 Server。该参数默认取 `rlarkadm` 安装所用的命名空间，即 `https://rlark-server.<命名空间>.svc:8443`。若需指向其他地址（例如 Server 已暴露到集群外），在控制面配置的顶层设置 `server-address`：

```yaml
server-address: https://rlark-server.example.com:8443
```

```yaml
# 数据面
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://rlark.example.com:8443
cert:
  ca-cert: |                # 可填写 PEM 内容或已存在的文件路径
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
  agent-cert: |
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
  agent-key: |
    -----BEGIN PRIVATE KEY-----
    ...
    -----END PRIVATE KEY-----
kubernetes:
  kubeconfig: /path/to/data-kubeconfig
  agent-image: ghcr.io/rlinf/rlark:v0.1.1
  image: ghcr.io/rlinf/rlark:v0.1.1       # 可选；启用 Pod 网络和 SSH 支持
```

## 3. Kubernetes 部署

默认情况下，`rlarkadm` 会部署 kcp 作为管理 API。如需直接使用目标 Kubernetes 集群，请配置：

```yaml
kubernetes:
  management-api: kubernetes
```

该模式下，`rlarkadm` 会将 RLark CRD 直接安装到目标集群，不部署 kcp 和 etcd。Server、Gateway 和 Controller Manager 使用各自的 ServiceAccount、ClusterRole 和集群内凭据。普通卸载会保留集群级 CRD、RLark 自定义资源和管理 Secret；删除这些数据属于独立的破坏性操作。

使用 kcp 时，`rlarkadm` 会将 Controller Manager 选举 Lease 存放在管理 API 的 `default` 命名空间中；直接使用目标 Kubernetes 集群作为管理 API 时，Lease 存放在控制面工作负载所在的 `rlark-system` 命名空间中。

### 3.1 控制面部署

```bash
# 1. 准备配置文件
cp apps/rlark/docs/examples/deploy-control-plane.yaml my-deploy.yaml

# 2. 修改镜像地址和 kubeconfig
# 3. 执行安装
rlarkadm install -f my-deploy.yaml

# 4. 验证
kubectl get pods -n rlark-system
```

控制面部署的组件：

| 组件 | 副本数 | 端口 | 说明 |
|------|--------|------|------|
| kcp | 1 | 6443 | API Server |
| etcd | 1 | 2379 | kcp 存储；仅设置 `etcd-image` 且未配置外部地址时部署 |
| postgresql | 1 | 5432 | RLark 存储；仅设置顶层 `db` 配置块时部署 |
| server | 1 | 8443, 2222, 8888 | HTTPS、SSH、健康检查和指标 HTTP |
| controller-manager | 1 | 8080, 8081 | 指标和健康探针 |
| gateway | 1 | 8090 | `rlarkadm` 部署中的 API Gateway |
| ui | 1 | 80 | Web 管理界面；将 `/api/` 代理到 Gateway |

### 3.2 数据面部署

```bash
# 1. 从控制面获取证书（通过 Gateway API 或手动签发）
# 2. 填写配置文件
cp apps/rlark/docs/examples/deploy-data-plane.yaml my-data.yaml

# 3. 执行安装
rlarkadm install -f my-data.yaml

# 4. 验证
kubectl get pods -n rlark-system
```

数据面部署的组件：

| 组件 | 副本数 | 说明 |
|------|--------|------|
| agent | Deployment | 集群级同步（`--mode=cluster`） |
| agent-node | DaemonSet | 节点网络和镜像预拉取（`--mode=node`） |
| network-sidecar | 注入的容器 | 配置 `kubernetes.image` 后加入符合条件的训练 Pod |

## 4. Docker Compose 部署（开发环境）

适用于本地开发和测试：

```yaml
# docker-compose.yml
services:
  kcp:
    image: kcp:v0.30.0
    command: ["start", "--root-directory", "/data/kcp"]
    ports:
      - "6443:6443"
    volumes:
      - kcp-data:/data

  postgresql:
    image: postgres:15
    environment:
      POSTGRES_DB: rlark
      POSTGRES_USER: rlark
      POSTGRES_PASSWORD: CHANGE_ME
    ports:
      - "5432:5432"
    volumes:
      - pg-data:/var/lib/postgresql/data

volumes:
  kcp-data:
  pg-data:
```

对于 NodeOnly 的 Docker 主机数据面 Agent，控制台会生成可复制的 Docker Compose 样例
（`compose.yaml`、`agent.yaml`），以容器方式运行 `/usr/local/bin/agent`，不依赖 systemd，
支持状态持久化、仅本机回环健康／指标端口和可选的只读 Docker 版本探针。参见
[Docker 容器部署样例](admin-guide/node-service-access.md)，其中也包含
仅用于开发实验的 DinD 模拟节点说明。

## 5. 组件配置

### 5.1 Server

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--kubeconfig` | `$KUBECONFIG` | 控制面 kubeconfig |
| `--https-port` | `8443` | HTTPS 服务端口 |
| `--ssh-port` | `2222` | SSH 服务端口 |
| `--ssh-max-pending-targets` | `64` | 每个 SSH 连接的上游待接入限额，同时限制额外等待人数，必须为正；不计已建立 channel |
| `--ssh-admission-wait-timeout` | `5s` | open 额度等待预算，必须为正，包含在共用的 30 秒 context 时限内；等待队列也满时立即拒绝 |
| `--unsafe-http-port` | `8888` | `/healthz`、`/readyz` 和指标使用的无认证 HTTP 端口 |
| `--db-config` | `""` | 数据库配置文件路径 |
| `--auto-sign-tls-ca-cert` | `false` | Kubernetes 中不存在 TLS CA 和 Server 证书时自动生成 |
| `--tls-domains` | `localhost` | 生成的 Server 证书包含的逗号分隔 DNS 名称 |

### 5.2 Controller-Manager

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--kubeconfig` | `$KUBECONFIG` | 控制面 kubeconfig |
| `--server-address` | `https://rlark-server.rlark-system.svc:8443` | Server 地址 |
| `--leader-election` | `true` | 是否启用 Leader 选举 |
| `--metrics-bind-address` | `:8080` | 指标监听地址 |
| `--health-probe-bind-address` | `:8081` | `/healthz` 和 `/readyz` 监听地址 |
| `--archive-ttl` | `5m` | 终态资源在 kcp 中保留的时长，超时后归档删除 |
| `--enable-secret-backend` | `false` | 使用 Kubernetes Secret 作为持久化后端（测试模式，仅在未配置 PostgreSQL 时生效） |

### 5.3 Gateway

Gateway 应用存储参数见[配置参考](reference/configuration.md)。已有部署启用前，必须执行
[升级指南](admin-guide/upgrade.md)中的应用数据迁移流程。

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--kubeconfig` | `$KUBECONFIG` | 控制面 kubeconfig |
| `--addr` | `:8080` | 独立二进制默认值；`rlarkadm` 会覆盖为 `:8090` |
| `--db-config` | `""` | 旧核心归档选择标记；非空启用核心接口，不读取文件 |
| `--core-archive` | `false` | 启用核心快照与恢复服务 |
| `--enable-secret-backend` | `false` | 不支持；启用将阻止 Gateway 启动 |
| `--server-address` | `https://rlark-server.rlark-system.svc:8443` | 用于证书签发的 Server 地址 |

### 5.4 Agent

可直接使用的数据面清单：[agent-rbac.yaml](../examples/agent-rbac.yaml) 和 [agent-deploy.yaml](../examples/agent-deploy.yaml)。

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `--kubeconfig` | `$KUBECONFIG` | 数据面 kubeconfig |
| `--server-address` | `https://localhost:8443` | 控制面 Server 地址 |
| `--client-cert` | `""` | Agent 证书路径 |
| `--client-key` | `""` | Agent 私钥路径 |
| `--ca-cert` | `""` | CA 证书路径 |
| `--mode` | `cluster` | 角色：`cluster` / `node`；本机组合使用 `--node-startup=embedded` |
| `--rlark-server-ssh-address` | `""` | Server SSH 地址（跨集群网络） |
| `--rlark-server-ssh-host-key` | `""` | Server SSH 主机密钥 |
| `--agent-type` | `kubernetes` | 不区分大小写的启动 selector；Docker/Raw 执行不支持 |
| `--leader-election` | `false` | 安装器可设置此历史 flag，但当前 Agent manager 不据此执行选主门控 |
| `--image` | `""` | RLark tools/网络/SSH 镜像；Kubernetes cluster 模式 Task 装配必填 |
| `--in-cluster` | `false` | 使用集群内 Kubernetes 配置（K8s 模式下自动设置） |
| `--insecure-skip-tls-verify` | `false` | 跳过 TLS 证书验证 |

### 5.5 环境模式

rlark 支持三种部署环境模式，在 DeployConfig YAML 中配置：

| 模式 | 说明 | 适用场景 |
|------|------|----------|
| `kubernetes` | 部署到 K8s 集群 | 生产环境、GPU 集群 |
| `docker` | 通过 Docker API 管理（TODO） | 端侧设备、单机部署 |
| `raw` | 下载 artifact 直接执行（TODO） | 裸金属、嵌入式设备 |

配置文件中需指定且仅指定 `kubernetes`、`docker`、`raw` 中的一个环境块。

### 5.6 Agent 运行模式

Agent 通过 `--mode` 支持两种角色，语义独立于部署方式：

| 模式 | 说明 | 部署形式 |
|------|------|----------|
| `cluster` | 集群级工作负载管理 | Deployment（agent） |
| `node` | 节点级网络操作 | DaemonSet（agent-node） |
| `cluster` + `--node-startup=embedded` | 在共同致命错误取消/join 下添加本机节点服务 | 手工监督进程 |

节点启动默认 external；`rlarkadm` 与 Helm 保持独立 Deployment/DaemonSet，使用小写 Runtime 参数。embedded 不发现或部署远程 Agent，需要两种角色的挂载/权限、节点名及独立 metrics 端口（cluster `:8081`、node `:8082`）。旧组合模式和未实现的 managed 明确拒绝。仅启动读取的 Agent YAML、本地校验、来源诊断及环境兼容见 [配置参考](reference/configuration.md)，它不是 DeployConfig，没有 reload/rollout controller。

当 `--mode=node` 时，Agent 以 DaemonSet 形式在每个节点上运行，负责建立跨集群网络的 SSH 隧道。

集群 Agent 通过 API Server 的节点代理（`api/v1/nodes/<node>/proxy/stats/summary`）读取 kubelet stats，以上报 Node 存储容量。因此其 ServiceAccount 需要对 `nodes/proxy` 子资源具备 `get` 权限；缺少该权限时，Agent 会在每轮同步中记录 `failed to get kubelet storage stats ... 403 Forbidden`，且 Node 的 `status.storage` 始终为空。Helm Chart 与 `rlarkadm` 已默认授予该权限；手写 RBAC 清单必须自行包含（参见 [agent-rbac.yaml](../examples/agent-rbac.yaml)）。

## 6. Addon 配置

rlark 支持跨数据面集群的声明式 Addon 管理。Addon 定义在 addon 目录（`../pkg/addons/catalog/`）中，通过 Addon API 安装。

### 6.1 Addon 目录结构

```
pkg/addons/catalog/
├── embodied-runtime-device-plugin/
│   ├── addon.yaml          # 元数据、renderer 与参数到 values 的映射
│   └── values.yaml         # 唯一 chart 的原生默认配置
├── csi-driver-rclone/
│   ├── addon.yaml          # Addon 元数据（名称、版本、类别：storage）
│   └── manifests/
│       ├── controller.yaml  # CSI Controller Deployment
│       ├── node.yaml        # CSI Node DaemonSet
│       ├── configmap.yaml   # RClone 配置
│       ├── csidriver.yaml   # CSIDriver 资源
│       └── rbac.yaml        # RBAC 权限
└── fluent-bit/
    ├── addon.yaml           # Addon 元数据和日志后端配置
    └── manifests/
        ├── daemonset.yaml   # Fluent Bit 日志采集 DaemonSet
        ├── configmap.yaml   # 输入、过滤和输出配置
        ├── secret.yaml      # 后端认证信息
        └── rbac.yaml        # RBAC 权限
```

`embodied-runtime-device-plugin` 的关键可配置参数：

| 参数 | 说明 | 默认值 |
|------|------|--------|
| `deviceCount` | 每个节点暴露的设备数量 | `"1"` |
| `robots` | 所有节点共用的全局机器人 YAML 配置 | `""` |
| `macvlans` | 所有节点共用的全局 MacVlan YAML 配置 | `""` |
| `hostMacvlans` | 宿主 macvlan YAML 配置；非空时自动部署 webhook 和开启插件 hostPID | `""` |
| `nodeOverrides` | 以节点名为键的节点级 YAML 覆盖配置 | `""` |
| `image` | 设备插件容器镜像 | `rlinf/embodied-runtime:v0.1.0-b4b4d6f8` |
| `rendererImage` | 节点级配置渲染 initContainer 镜像（yq） | `yq:4.53.2` |
| `cameraImage` | Camera 控制器容器镜像 | `rlinf/camera-base:v0.1.0-946787a0` |
| `rosImage` | ROS 控制器容器镜像 | `rlinf/serl_franka_controllers:v0.1.0-libfranka-0.19.0-frankaros-0.10.2` |
| `nodeSelector` | DaemonSet 调度的节点选择器 | `""` |
| `robotTolerationKey` | 机器人节点的容忍度键 | `rlinf.io/robot` |

该 Addon 还会部署两个 Headless Service（`camera-controller-headless` 和 `ros-controller-headless`），用于集群内基于 DNS 的稳定发现 camera 和 ROS 控制器。

`csi-driver-rclone` 的关键可配置参数：

| 参数 | 说明 | 默认值 |
|------|------|--------|
| `rcloneImage` | RClone CSI 驱动容器镜像 | `rlinf/csi-rclone/csi-driver-rclone:v0.2.0` |
| `csiProvisionerImage` | CSI Provisioner sidecar 镜像 | `rlinf/csi-rclone/csi-provisioner:v6.2.0` |
| `livenessProbeImage` | Liveness Probe sidecar 镜像 | `rlinf/csi-rclone/livenessprobe:v2.18.0` |
| `nodeDriverRegistrarImage` | Node Driver Registrar sidecar 镜像 | `rlinf/csi-rclone/csi-node-driver-registrar:v2.16.0` |
| `driverName` | CSI 驱动注册名称 | `rclone.csi.veloxpack.io` |
| `nodeSelector` | Node DaemonSet 节点选择器，格式为 `label=value` | `""` |
| `controllerReplicas` | Controller Deployment 副本数 | `1` |
| `controllerLogLevel` | Controller 日志级别 (0-10) | `5` |
| `nodeLogLevel` | Node DaemonSet 日志级别 (0-10) | `5` |

RClone CSI 驱动支持通过 RClone 动态配置远程存储（S3、GCS、Azure Blob 等）支持的 PersistentVolume。

`fluent-bit` 的关键可配置参数：

| 参数 | 说明 | 默认值 |
|------|------|--------|
| `backend` | 日志后端；目前仅支持 `sls` | `sls` |
| `endpoint` | 后端地址；SLS 使用 Kafka 接入地址 | `""` |
| `project` | SLS Project 或后端租户/组织名 | `""` |
| `logstore` | SLS Logstore 或后端索引名 | `""` |
| `accessKeyId` | 后端认证 ID | `""` |
| `accessKeySecret` | 后端认证 Secret | `""` |
| `clusterId` | 写入日志的 `cluster_id` 标签值 | `""` |
| `image` | Fluent Bit 容器镜像 | `fluent/fluent-bit:3.1.8` |
| `cpuLimit` | Fluent Bit CPU 限额 | `200m` |
| `memoryLimit` | Fluent Bit 内存限额 | `256Mi` |

使用 SLS 时，`endpoint` 填写 `<project>.<endpoint>:<port>`（公网端口 `10012`，私网端口 `10011`），`project` 填写 SLS Project，`logstore` 作为 Kafka topic，并提供具有 SLS 写权限的 AccessKey。

内置 Fluent Bit 采集 `rlark-system`、`ns-default` 和 `ns-te-*` 中 Pod 的标准输出和标准错误。仅当 Agent 提供 Job 名和 Task 名、Task UID 一致且命名空间与租户 ID 匹配时，才向 SLS 发送租户工作负载日志。采集器自身的标准输出不会重复打印工作负载日志。

要查询[任务历史日志](user-guide/jobs.md)，请在 SLS 中为 JSON 子字段 `content.tenant`、`content.job`、`content.task`、`content.pod` 和 `content.container` 开启索引和统计分析。各数据面均需升级集群 Agent 并重新应用 Fluent Bit 插件。确认 DaemonSet 已完成滚动更新，新建任务在停止前能查到已索引的日志和 Worker 列表。缺少统计分析列会导致 Worker 列表查询失败。直接读取 Pod 日志不会回填 SLS，已删除的 Pod 无法找回未采集的日志。

内置 Embodied Runtime Addon 复用 `apps/embodied-runtime/charts/embodied-runtime` 中唯一的 chart，由 Agent 用 Helm SDK 离线渲染、apply 和清理，不创建 Helm release。全局或节点覆盖的 `host_macvlans` 非空时自动启用网络初始化。更新 Agent/Gateway/UI 以获取内嵌 chart 和设备编辑器。无需手写 initContainer，不需要设备 Environment 或 CRD 变更。

### 6.2 安装 Addon

```bash
# 向指定集群安装 Addon
curl -X POST "http://localhost:8080/api/v1/clusters/agent-beijing/addons" \
  -H "Content-Type: application/json" \
  -d '{
    "addonName": "embodied-runtime-device-plugin",
    "version": "v0.1.0",
    "values": {
      "image": "rlinf/embodied-runtime:v0.1.0-b4b4d6f8"
    }
  }'
```

### 6.3 管理 Addon

```bash
# 列出目录中的可用 Addon
curl "http://localhost:8080/api/v1/addons"

# 列出所有集群已安装的 Addon
curl "http://localhost:8080/api/v1/installed-addons"

# 列出指定集群的 Addon
curl "http://localhost:8080/api/v1/clusters/agent-beijing/addons"

# 获取 Addon 详情
curl "http://localhost:8080/api/v1/clusters/agent-beijing/addons/embodied-runtime-device-plugin"

# 更新 Addon 配置
curl -X PUT "http://localhost:8080/api/v1/clusters/agent-beijing/addons/embodied-runtime-device-plugin" \
  -H "Content-Type: application/json" \
  -d '{
    "values": {
      "image": "rlinf/embodied-runtime:v0.1.0-b4b4d6f8"
    }
  }'

# 卸载 Addon
curl -X DELETE "http://localhost:8080/api/v1/clusters/agent-beijing/addons/embodied-runtime-device-plugin"
```

## 7. 存储配置

### 7.1 控制面存储

| 组件 | 数据内容 | 推荐大小 |
|------|----------|----------|
| kcp | 所有 CRD 对象 | 10Gi |
| etcd | kcp 元数据 | 8Gi |
| postgresql | SSH 密钥、用户数据 | 30Gi |

### 7.2 存储类型

| 类型 | 说明 | 适用场景 |
|------|------|----------|
| `emptyDir` | 临时存储，Pod 删除后丢失 | 测试环境 |
| `hostPath` | 节点本地路径 | 单节点部署 |
| `pvc` | 持久化卷 | 生产环境 |

## 8. 网络要求

### 8.1 端口暴露

| 组件 | 端口 | 协议 | 说明 |
|------|------|------|------|
| UI | 80 | HTTP | 浏览器入口；将 `/api/` 代理到 Gateway |
| Gateway | 8090 | HTTP | `rlarkadm` 内部 API（独立二进制默认 `8080`） |
| Server | 8443 | HTTPS/WSS | Agent 隧道、代理和证书操作 |
| Server | 2222 | SSH | 用户和跨集群 SSH |
| Server | 8888 | HTTP | 内部健康检查和指标 |
| kcp | 6443 | HTTPS | 内部控制面 API |

### 8.2 网络拓扑

```text
用户 / 浏览器 ──HTTP──▶ UI (:80) ──/api 代理──▶ Gateway (:8090)
用户 SSH 客户端 ──────▶ Server (:2222)
                                        ▲
数据面集群 ──出方向 WSS─────────────────┤ Server (:8443)
  ├─ agent Deployment（cluster 模式）  │
  └─ agent-node DaemonSet（node 模式） ┘

Server / Gateway / Controller Manager ──HTTPS──▶ kcp (:6443)
```

两个数据面 Agent 都主动向 Server 发起出方向连接，因此无需开放数据面入站端口。在控制面按需开放 UI 80 和 Server 8443、2222 端口；Gateway、kcp、健康检查和指标端口应保持内部可见。

## 9. 证书管理

### 9.1 证书类型

| 证书 | 用途 | 签发方式 |
|------|------|----------|
| CA 证书 | 根证书，签发其他证书 | 部署时生成 |
| Agent 证书 | Agent 接入控制面 | 管理员通过 Gateway API 签发 |
| Domain 证书 | 跨集群 Pod 通信 | Controller-Manager 自动签发 |
| SSH 证书 | 用户 SSH 登录 | Server 在用户认证时临时签发 |

### 9.2 签发 Agent 证书

```bash
# UI 会把 /api/ 代理到 Gateway
kubectl port-forward -n rlark-system svc/rlark-ui 8080:80

curl -X POST "http://localhost:8080/api/v1/certificates/agent" \
  -H "Content-Type: application/json" \
  -d '{"cluster_id": "beijing"}'
```

返回证书和私钥，部署到数据面 Agent 的配置中。

### 9.3 UI 认证

部署时，`rlarkadm` 会自动创建包含随机 admin/user 角色密码和 JWT 签名密钥的 `rlark-ui-auth` Secret。使用 kcp 时存放在 kcp 的 `default` 命名空间；直接使用目标 Kubernetes 集群作为管理 API 时存放在 `rlark-system`：

| 键 | 用途 |
|-----|------|
| `admin-password` | 管理员角色密码（16 位随机字符） |
| `user-password` | 用户角色密码（16 位随机字符） |
| `jwt-signing-key` | 32 字节 HS256 签名密钥；升级已有 Secret 时补齐缺失字段，但不会轮换已有密钥 |

密码会在安装摘要中显示，签名密钥不会显示。Web UI 通过 `POST /api/v1/auth/login` 认证并获取有过期时间的 JWT。

## 10. 生产部署与高可用

### 10.1 当前 `rlarkadm` 能力范围

仓库维护的 `rlarkadm` 示例为每个启用的控制面组件部署 1 个副本。kcp 当前限制为单副本：显式设置大于 1 的 `kubernetes.kcp.replicas` 会被拒绝，全局 `replicas` 也不会扩展 kcp。RLark 目前没有为其他组件提供经过验证的生产高可用拓扑；仅增加副本数不能视为实现了高可用。

生产环境默认应沿用维护中的单副本拓扑，除非已独立设计并验证组件拓扑、共享状态、流量路由、故障恢复和存储行为。需要高可用数据服务时，应使用外部托管方案；`rlarkadm` 不会配置 PostgreSQL 主备复制。

### 10.2 外部 etcd

```yaml
kubernetes:
  etcd:
    address: https://my-etcd.example.com:2379
    # 不部署内置 etcd
```

### 10.3 外部 PostgreSQL

根据[配置参考](reference/configuration.md)及[迁移流程](admin-guide/upgrade.md)提供四个连接并配置所有者/运行账号授权。

使用 `--application-db-config` 指定 Gateway 应用库，分别配置控制面核心数据库。Gateway 在提供 HTTP 服务之前初始化应用库中的租户存储。启动失败和运行期数据库中断的排查与恢复步骤见[租户生命周期运维](admin-guide/tenant-operations.md)。

Gateway 在提供服务前初始化租户表和保留租户。启用租户系统前请按[租户资源升级流程](admin-guide/upgrade.md)准备数据库角色、检查存量卷，并安排各组件的切换顺序。

## 11. 监控与运维


### 11.1 Prometheus 指标

Gateway 和 Server 暴露 Prometheus 指标：

- `rlark_gateway_requests_total`：Gateway 请求总数
- `rlark_gateway_request_duration_seconds`：请求延迟
- `rlark_proxy_requests_total`：Server 代理请求总数
- `rlark_peer_connections`：当前 Peer 连接数
- `rlark_ssh_connections_total`：SSH 连接总数

Controller Manager 在 `--metrics-bind-address` 上为每次调谐发布一组指标：

- `rlark_controller_reconcile_total{controller,outcome}`：已完成的调谐次数，按分类结论划分（`Succeeded`、`WaitingForChange`、`Retrying`、`CleanupInProgress`、`Blocked`、`Dropped`）
- `rlark_controller_reconcile_failures_total{controller,reason}`：返回错误的调谐次数，按 reason 码划分
- `rlark_controller_reconcile_duration_seconds{controller}`：单次调谐的耗时

标签取值全部来自 Go 源码中声明的闭集（资源 Kind、Outcome 枚举、reason 常量）。对象名、命名空间、UID 和原始错误字符串一律不作为标签，因此时间序列数量不会随对象数量增长。

全部 RLark 指标及其标签见 [Prometheus 指标参考](reference/metrics.md)。

#### Prometheus Operator 集成

两个 Helm Chart 都可创建 Prometheus Operator 的监控对象，使 Operator 管理的 Prometheus 抓取各组件指标。该集成默认关闭，因为它依赖 `monitoring.coreos.com` CRD：

```bash
helm upgrade rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml --namespace rlark-system \
  --set monitoring.enabled=true
```

控制面 Chart 为 `rlark-server` 创建 ServiceMonitor（Service 端口 `metrics`，`:8888/metrics`），为 `rlark-gateway`（`:8090/metrics`）和 `rlark-controller-manager`（`:8080/metrics`）创建 PodMonitor。数据面 Chart 为 `rlark-agent` 和 `rlark-agent-node`（`:8081/metrics`）创建 PodMonitor。所有对象都创建在 release 所在命名空间。

`monitoring.interval`、`monitoring.scrapeTimeout` 和 `monitoring.labels` 可自定义生成的对象；当 Prometheus 使用非空选择器时，可用 `monitoring.labels` 让其选中这些对象。PodMonitor 端点按端口号引用指标端口，因此只有当容器把该端口声明为 `containerPort` 时端点才会生效；Chart 已声明这些端口。

Chart 未覆盖 kcp：kcp 仅在需要认证的安全 API 端口上提供 `/metrics`，抓取它需要使用带鉴权的 ServiceMonitor，而不是上述明文 HTTP 监控对象。

### 11.2 日志

使用结构化日志（zap），通过 `LOG_LEVEL` 环境变量控制日志级别：

```bash
LOG_LEVEL=debug ./bin/server --kubeconfig ...
```

凭据类字段会在写入前脱敏：密码、token、secret、API key、credential、authorization 头和 cookie 显示为 `[REDACTED]`，日志中 map 和 struct 内的同名键同样处理。脱敏基于字段名，拼接进消息文本的密钥不会被识别。

### 11.3 健康检查

`rlarkadm install` 会等待每个 Deployment、StatefulSet 和 DaemonSet 的期望副本全部就绪。后续可这样检查：

```bash
kubectl get deploy,statefulset,daemonset -n rlark-system
kubectl rollout status deployment/rlark-server -n rlark-system
kubectl rollout status deployment/rlark-agent -n rlark-system
kubectl rollout status daemonset/rlark-agent-node -n rlark-system

# Server 健康检查（通常仅集群内部可见）
kubectl port-forward -n rlark-system svc/rlark-server 8888:8888
curl --fail http://localhost:8888/healthz
curl --fail http://localhost:8888/readyz

# Controller Manager 健康检查
kubectl port-forward -n rlark-system deployment/rlark-controller-manager 8081:8081
curl --fail http://localhost:8081/healthz
curl --fail http://localhost:8081/readyz
```

Gateway 和 Agent 暴露指标，但没有专用 HTTP 健康路由；请通过 Kubernetes 工作负载就绪状态和日志检查。

Controller Manager 的两个探针语义不同：

- `/healthz`（liveness）只回答进程自身是否存活。它刻意不检查管理 API 或任何其他外部依赖，否则依赖故障会被放大成重启风暴。
- `/readyz`（readiness）报告 informer 缓存是否已同步。缓存同步完成前，调谐会基于不完整的视图做决策，因此该实例尚不可提供服务。

## 12. 升级

```bash
# 1. 更新镜像版本
# 2. 滚动更新（Kubernetes 原生支持）
kubectl rollout restart deployment -n rlark-system

# 3. 验证
kubectl get pods -n rlark-system
```

## 13. 故障排查

### Agent 无法连接 Server

1. 检查 Agent 证书是否有效（未过期、由正确 CA 签发）
2. 检查网络连通性：`curl -k https://<server>:8443`
3. 检查 Server 日志：`kubectl logs -n rlark-system deployment/rlark-server`

### 训练任务无法启动

1. 检查 Node 是否有足够资源：`kubectl describe node <node-name>`
2. 检查 Task 状态：查询对应 Task CR
3. 检查集群 Agent 日志：`kubectl logs -n rlark-system deployment/rlark-agent`

### 跨集群网络不通

1. 检查 DomainPeer 是否已创建
2. 检查 Domain 证书是否签发成功
3. 检查 network-sidecar 是否注入到 Pod 中

## 14. 真机设备纳管

有关 GPU 节点、机器人、摄像头及其他物理设备的完整纳管流程、Embodied Runtime 配置和设备任务提交方式，请参阅[具身设备纳管指南](admin-guide/embodied-runtime.md)。
