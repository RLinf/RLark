# 快速开始

核心镜像保留 `rlark` 名称，只包含 Server、Controller Manager、Agent、network-sidecar
和 rlark-tools。Gateway 使用 `rlark-gateway`，管理工具使用 `rlarkadm`。
快速开始通过各 app 的 Dockerfile 分别构建并推送核心和 Gateway。
Compose 使用 `CORE_IMAGE` 和 `GATEWAY_IMAGE`，不再使用共享 `IMAGE`，
命令路径为 `/usr/local/bin/`。

!!! warning "开发版本"
    RLark 当前尚无稳定版本。本文面向最新的 `main` 分支；该分支是开发快照，可能发生不保证向后兼容的变更。请克隆或更新 `main`，并基于同一提交构建所有组件。

选择以下两种方式之一完成 RLark 的最小完整闭环：

| 方式 | 说明 | 适合 |
|------|------|------|
| [**A: 一键部署（CLI）**](#a-cli) | 一个脚本完成所有部署：控制面、数据面、跨集群测试 | 快速体验、CI/CD |
| [**B: UI 交互式**](#b-ui) | 启动控制面 + UI，在管理后台纳管集群，在业务平台提交任务 | 理解流程、演示 |

---

## 环境要求

| 工具 | 版本 | 说明 |
|------|------|------|
| Docker | >= 24.0 | 运行容器 |
| kind | >= 0.20 | 运行本地 k8s 数据面 |
| kubectl | >= 1.28 | 与集群交互 |
| jq | >= 1.6 | 解析 JSON |
| curl | >= 7.68 | 调用 Gateway REST API |
| python3 | >= 3.8 + PyYAML | 处理 kubeconfig |
| node + npm | >= 18 | UI 开发服务器（仅方式 B） |

无需 root 权限，但当前用户必须有权访问 Docker daemon（例如加入系统的 Docker 用户组，或使用 Docker Desktop）。开始前请验证：

```bash
docker info
```

如果命令提示权限不足，请按操作系统的 Docker 指引修复用户权限，不要使用 `sudo` 运行整个快速开始流程。

### 失败后恢复

首次运行请使用空目录的绝对路径。两个控制面脚本都会在目录内写入 `.rlark-quickstart` 标记。再次运行会覆盖生成的文件并重建本地 Compose 数据卷，其他文件会保留。目录缺少标记、包含符号链接或属于其他用户时，请换用新的空目录。手动删除旧文件前请先备份需要保留的凭据。修复报错原因后，重新运行同一脚本即可。如果自动清理无法继续，请先手动清理本地环境：

```bash
docker compose -f apps/rlark/docs/examples/docker-compose.yml down -v
kind delete cluster --name rlark-data-1
kind delete cluster --name rlark-data-2
docker rm -f local-registry
# 核对运行目录中的文件，仅手动移除不再需要的快速开始文件。
```

清理时提示资源不存在可以安全忽略。上述命令会删除快速开始环境的状态，包括本地 PostgreSQL 数据卷；需要保留数据的环境请勿执行。

---

<a name="a"></a>
## A: 一键部署（CLI）

一个脚本构建镜像、启动控制面、创建 kind 集群、部署 Agent 并执行跨集群连通性测试。请先克隆 RLark 代码仓库，并在克隆后的仓库目录内运行：脚本会以脚本自身所在路径的仓库为源码，编译二进制并构建容器镜像。

### 1. 运行脚本

```bash
bash apps/rlark/docs/examples/quickstart.sh
```

脚本自动完成以下步骤：

| 步骤 | 说明 |
|------|------|
| 0 | 检查前置依赖 |
| 1 | 创建运行时目录 `~/.rlark/quickstart`（或 `$RLARK_RUNTIME_DIR`） |
| 2 | 启动本地 Docker Registry |
| 3 | 编译 5 个二进制文件，构建 Docker 镜像并推送到本地 Registry |
| 4 | 确保 kind 节点镜像可用 |
| 5 | 启动 kcp 和 PostgreSQL |
| 6 | 配置 kubeconfig，安装 CRD，创建 UI 认证凭据 |
| 7 | 启动控制面组件（server、gateway、controller-manager） |
| 8 | 创建 kind 集群（`rlark-data-1`、`rlark-data-2`） |
| 9 | 部署 Agent（签发证书、RBAC、集群 Agent Deployment 与节点 Agent DaemonSet） |
| 10 | 核对 kind 节点身份并确认默认租户的独占调度授权 |
| 11 | 创建跨集群测试资源（Workspace、Domain、Job） |
| 12 | 验证跨集群网络连通性 |

#### 高级选项

一键脚本通过环境变量接受高级配置，而不是命令行参数：

```bash
# 创建 3 个数据面集群，而不是默认的 2 个
CLUSTER_COUNT=3 bash apps/rlark/docs/examples/quickstart.sh

# 使用其他 kind 节点镜像（默认：kindest/node:v1.31.0）
KIND_IMAGE=kindest/node:v1.32.0 bash apps/rlark/docs/examples/quickstart.sh

# 同时设置两项
CLUSTER_COUNT=3 KIND_IMAGE=kindest/node:v1.32.0 \
  bash apps/rlark/docs/examples/quickstart.sh

# 为示例工作负载镜像指定其他 Ray 版本（默认：2.9.0）
RAY_VERSION=2.9.3 bash apps/rlark/docs/examples/quickstart.sh

# 将生成文件和 kubeconfig 存放到其他目录（默认：~/.rlark/quickstart）
RLARK_RUNTIME_DIR="$HOME/rlark-quickstart" bash apps/rlark/docs/examples/quickstart.sh

# 从其他镜像仓库拉取 kcp 或 PostgreSQL（Compose 默认：ghcr.io/kcp-dev/kcp:v0.30.0、postgres:15）
KCP_IMAGE=registry.example.com/kcp:v0.30.0 POSTGRES_IMAGE=registry.example.com/postgres:15 \
  bash apps/rlark/docs/examples/quickstart.sh
```

`CLUSTER_COUNT` 控制创建多少个 `rlark-data-N` 集群。`KIND_IMAGE` 必须是 kind 兼容的节点镜像；脚本会先检查本地 Docker 镜像缓存，再尝试从 Docker Hub 和配置的镜像源拉取。`RLARK_RUNTIME_DIR` 把所有生成文件（kubeconfig、kind 配置、数据库与应用配置文件、证书）集中在一个目录下；默认值位于 `$HOME` 下，因为 Docker Desktop 只与容器共享 `$HOME`，`/tmp` 中的文件无法挂载。`APP_DB_CONFIG` 指定 Compose 挂载的 Gateway 应用数据库配置文件，默认为 `docker-compose.yml` 同目录的 `app-db-config.yaml`。`KCP_IMAGE` 与 `POSTGRES_IMAGE` 用于在无法访问默认镜像仓库的受限网络中覆盖 Compose 镜像。`RAY_VERSION` 决定示例跨集群工作负载使用的 `rayproject/ray` 标签；脚本会追加 `-py310`（ARM 主机上追加 `-py310-aarch64`），并以 `localhost:5555/ray:quickstart` 推送到本地 registry。该镜像有数 GB，首次运行需要预留磁盘空间和拉取时间。

两个控制面启动脚本都将节点调度读账号文件复制到 `$RLARK_RUNTIME_DIR/node-allocation-db.yaml`（默认位于 `$HOME/.rlark/quickstart`）。使用支持节点分配的配套镜像时，Controller Manager 通过该账号读取 Gateway 的调度视图。直接运行 Compose 或复用已有数据卷时，参见[控制面部署](admin-guide/control-plane.md)。

示例为平台预留 `10.240.0.0/24`，并从 `10.241.0.0/16` 为租户逐个分配 /24 网段。复用 PostgreSQL 数据卷时，启动租户版本镜像前须创建建域专用账号，授予数据库 CONNECT 和 schema USAGE 权限。详见[配置参考](reference/configuration.md)。

镜像构建期间的 Go 模块下载通过 `GOPROXY` 与 `GOSUMDB` 构建参数控制。快速开始脚本默认传入 `GOPROXY=https://goproxy.cn,direct` 与 `GOSUMDB=sum.golang.org`。在受限网络环境中可通过同名环境变量显式覆盖。直接在各应用 Makefile 中运行 `make docker-build` / `make docker-push` 时，也可以用 `GOPROXY=... GOSUMDB=...` 传入相同值。

### 2. 登录 UI

脚本完成后，启动本地 UI：

```bash
cd apps/rlark-ui
npm install
VITE_DATA_MODE=backend npm run dev
```

打开 `http://localhost:5173/admin`。使用脚本输出中的凭据：

| 服务 | 地址 | 用途 |
|------|------|------|
| 管理平台 | `http://localhost:5173/admin` | 集群纳管、节点、证书 |
| 业务平台 | `http://localhost:5173` | 任务、Worker、存储 |
| Gateway API | `http://localhost:9000` | 自动化 |

### 3. 清理环境

```bash
docker compose -f apps/rlark/docs/examples/docker-compose.yml down
kind delete cluster --name rlark-data-1
kind delete cluster --name rlark-data-2
docker rm -f local-registry
# 核对运行目录中的文件，仅手动移除不再需要的快速开始文件。
```

---

<a name="b-ui"></a>
## B: UI 交互式

这种方式将控制面和数据面分开，让你通过管理平台创建集群，通过业务平台下发任务。

### 1. 启动控制面和 UI

```bash
bash apps/rlark/docs/examples/quickstart-cp.sh
```

脚本会：
- 构建并推送 Docker 镜像
- 启动 kcp、PostgreSQL 和控制面（server、gateway、controller-manager）
- 启动 UI 开发服务器（`http://localhost:5173`）
- 打印管理员凭据

!!! tip "保持终端打开"
    UI 开发服务器运行在前台。请保持此终端打开以便使用 UI。完成后按 `Ctrl+C` 停止。

如果只需启动控制面、不安装 Node.js 或运行 UI 开发服务器，请传入 `--no-ui`：

```bash
bash apps/rlark/docs/examples/quickstart-cp.sh --no-ui
```

输出示例：

```
控制面：
  kcp:                      localhost:6443
  rlark-server:             localhost:8443
  rlark-gateway (REST API): localhost:9000
  UI（管理平台）：            http://localhost:5173/admin
  UI（业务平台）：            http://localhost:5173

凭据：
  admin / <随机密码>
  user  / <随机密码>

后续步骤：
  1. 打开 http://localhost:5173/admin 以 admin 登录
  2. 进入集群管理 → 创建集群
  3. 输入集群名称（如 my-cluster）并创建
  4. 复制集群名称，运行：bash quickstart-dp.sh --cluster-id my-cluster
  5. 返回 UI 创建域和下发任务
```

### 2. 在管理平台创建集群

1. 打开 `http://localhost:5173/admin`，以 `admin` 登录
2. 打开**集群管理**中的集群列表，选择**创建集群**
3. 在浮动面板中选择**集群统一接入（Kubernetes）**并输入集群 ID（如 `my-cluster`）
4. 点击**创建集群** — 仅创建空集群，不签发凭据。手工部署时在**接入管理 → 添加接入凭据**显式签发并安全复制部署文本；下方脚本会自行申请凭据
5. 记下输入的集群名称（如 `my-cluster`），供下一步使用

### 3. 部署数据面

使用步骤 2 中的集群名称运行数据面脚本：

```bash
bash apps/rlark/docs/examples/quickstart-dp.sh --cluster-id my-cluster
```

脚本会：
- 创建 kind 集群
- 根据集群 ID 向 Gateway 自动申请 Agent 证书（无需 UI 中的 deploy-conf.yaml）
- 部署 Agent 并配置证书
- 验证节点注册

!!! note "deploy-conf.yaml 的用途"
    UI 创建集群时显示的 `deploy-conf.yaml` 用于**手动部署**（如在真实集群上部署 Agent）。脚本模式下，证书由脚本自动向 Gateway API 申请，无需此文件。

如需部署多个数据面集群，先在 UI 中创建所有集群，然后将所有集群 ID 一次性传给脚本：

```bash
# 在 UI 中创建 cluster-1 和 cluster-2 后，运行：
bash apps/rlark/docs/examples/quickstart-dp.sh \
  --cluster-id my-cluster-1 \
  --cluster-id my-cluster-2
```

脚本根据重复传入的 `--cluster-id` 数量确定 kind 集群数量。可用 `--cluster-name` 修改 kind 集群名称前缀（默认 `rlark-data`）；即使只有一个集群，也始终会追加序号：

```bash
# 为两个集群 ID 创建 edge-1 和 edge-2
bash apps/rlark/docs/examples/quickstart-dp.sh \
  --cluster-id my-cluster-1 \
  --cluster-id my-cluster-2 \
  --cluster-name edge

# 覆盖 kind 节点镜像（默认：kindest/node:v1.31.0）
KIND_IMAGE=kindest/node:v1.32.0 \
  bash apps/rlark/docs/examples/quickstart-dp.sh --cluster-id my-cluster
```

分步部署时，控制面与数据面脚本使用相同的 `RLARK_RUNTIME_DIR`。控制面脚本在该目录根部生成 `kcp-kubeconfig.yaml`，供数据面 Agent 使用。

`CLUSTER_COUNT` 不是 `quickstart-dp.sh` 的输入；该脚本会根据传入的集群 ID 在内部计算它。仅在运行一键脚本 `quickstart.sh` 时设置 `CLUSTER_COUNT`。

### 4. 验证集群和节点

**通过 UI：** 管理平台 → 集群与节点。确认两个集群均在线且节点已同步。在**节点管理**中将示例节点分配给默认租户，再提交任务。一键脚本会自动执行此步骤，无法确认授权时会停止。

**通过 API：** 除 `/api/v1/auth/login` 外，所有 `/api/v1` 路由都需要 JWT，因此需先登录，并把返回的 token 作为 bearer token 发送。`admin` 密码由 quickstart 脚本打印，同时保存在 `rlark-ui-auth` Secret 中。

```bash
TOKEN=$(curl -fsS -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<admin-password>"}' \
  "http://localhost:9000/api/v1/auth/login" | jq -r .token)

curl -fsS -H "Authorization: Bearer $TOKEN" \
  "http://localhost:9000/api/v1/rlinf.io/v1alpha1/nodes" | \
  jq '.items[] | {name: .metadata.name, cluster: .metadata.labels["rlark.io/cluster-id"]}'
```

`quickstart-dp.sh` 会自行完成上述登录。如需复用已有的 admin token，可通过导出 `RLARK_TOKEN` 指定。

### 5. 通过 UI 创建任务

1. 打开 `http://localhost:5173`，以 `user` 登录
2. 进入**任务** → **创建任务**
3. 选择**自定义任务**作为任务类型
4. 在**角色与资源**步骤中点击**添加角色**，命名为 `worker`。首个角色自动即为主角色，无需额外设置。
5. 在 **Worker 配置**步骤中：
   - **目标集群**：选择你的集群（例如 `rlark-agent-my-cluster-1`）
   - **调度方式**：选择**选择节点**并勾选 1 个节点，即为 1 个 Worker
   - **镜像**：`localhost:5555/ray:quickstart`（由 quickstart 脚本推送到本地镜像仓库）
6. 在**公共配置**步骤中，将**运行脚本**设置为 `echo hello from RLark; sleep 3600`

> **截图说明：** 截图来自示例环境，资源名称和数据仅供说明，实际环境会有所不同。

![配置任务 Worker 与调度位置](../images/ui/create-job-worker-configuration.png)

7. 检查 YAML 预览，点击**提交任务**

详细步骤参见 [RL 训练最佳实践](user-guide/best-practices.md)。

### 6. 创建并验证跨集群网络

部署两个数据面集群后，通过创建 Domain 和跨集群任务完成 UI 全流程，并验证 Pod 跨集群通信。

#### 6.1 创建 Domain

1. 登录管理平台（`http://localhost:5173/admin`）
2. 进入**网络域** → **创建域**

![进入网络域并创建 Domain](../images/ui/domain-ui.png)

3. 输入名称和 CIDR（如 `cross-cluster-net`，`10.200.0.0/24`）

#### 6.2 创建跨集群任务

1. 打开 `http://localhost:5173`，以 `user` 登录
2. 进入**任务** → **创建任务**
3. 选择**自定义任务**作为任务类型
4. 添加两个角色：
   - **server**：主角色（首个添加的角色），目标集群选 `rlark-agent-my-cluster-1`，
     镜像 `localhost:5555/ray:quickstart`，运行脚本：
     ```bash
     python -u -m http.server 8000 --bind 0.0.0.0
     ```
   - **client**：目标集群选 `rlark-agent-my-cluster-2`，镜像 `localhost:5555/ray:quickstart`，
     运行脚本：`sleep infinity`
5. 在**公共配置**步骤中，选择刚创建的 Domain
6. 检查并提交；在任务详情页确认 Worker 已在所选节点运行。

![确认 Worker 与 Pod 运行状态](../images/ui/job-details-worker-and-pod.png)

#### 6.3 验证跨集群连通性

此示例使用默认租户。两个负载运行后，在 `ns-default` 中找到客户端 Pod，从该 Pod 向服务端发送请求。使用业务租户时，两个数据面均使用 `ns-<租户 ID>`。

```bash
# 查找 client pod
kubectl --kubeconfig ~/.rlark/quickstart/kind-kubeconfig-2 get pods -n ns-default

# 从 client pod 测试连通性
kubectl --kubeconfig ~/.rlark/quickstart/kind-kubeconfig-2 exec -n ns-default \
  <client-pod名称> -c main -- \
  python -c "import urllib.request; print(urllib.request.urlopen('http://<server-pod名称>.rlark-domain:8000').status)"
```

预期输出：`200`

> **Kubernetes 运行时约束。** Kubernetes 运行时当前仅支持 `rlinf.io/ray` 工作负载。Job 控制器总会重写
> `workload.parameters`，使 main 容器以 `rlark-tools ray-launcher` 作为主进程，因此 Pod 模板中的 `command` 会被替换，
> 且工作负载镜像必须自带 Ray CLI、`bash` 和 `python`。请把工作负载命令写入 `workload.parameters.run.inline`
> （UI 中的「运行脚本」字段）；只有 Ray head 会在其 Ray 集群达到 `parameters.totalNodes` 个节点后执行该脚本。

详见 [网络与安全](admin-guide/network-security.md)。可复用清单：[domain.yaml](../examples/domain.yaml) 和 [cross-cluster-ping.yaml](../examples/cross-cluster-ping.yaml)。

### 7. 清理环境

```bash
# 停止控制面
docker compose -f apps/rlark/docs/examples/docker-compose.yml down

# 停止 UI 开发服务器
kill $(lsof -ti:5173) 2>/dev/null || true

# 删除 kind 集群
kind delete cluster --name rlark-data-1
kind delete cluster --name rlark-data-2

# 删除本地 Registry
docker rm -f local-registry

# 核对运行目录中的文件，仅手动移除不再需要的快速开始文件。
```

---

## 跨集群网络

数据面集群间跨集群网络通信配置：

### Agent 配置

```yaml
spec:
  hostNetwork: true
  hostPID: true
  dnsPolicy: ClusterFirstWithHostNet
  containers:
  - args:
    - "--server-address=https://rlark-server:8443"
    - "--rlark-server-ssh-address=client@rlark-server:2222"
    - "--network-sidecar-image=<image>"
```

### 数据流

```
客户端 Pod（集群 2）                        服务端 Pod（集群 1）
  ├── HTTP → Domain IP（10.200.0.x）          ├── Python HTTP 服务 :8000
  ├── gVisor netstack 拦截                    │
  ├── TUN 设备 → NodeServer socket            │
  └── NodeServer → SSH 隧道 → ────────────────→ Proxy → localhost:8000
```

## 下一步

- 阅读 [平台使用指南](user-guide/index.md) 通过图形界面管理资源和任务
- 阅读 [管理员指南](admin-guide/index.md) 了解生产部署、集群接入与运维
- 阅读 [核心概念](concepts.md) 了解资源模型和命名约定
- 阅读 [部署指南](deployment.md) 了解生产环境部署和真机设备纳管
- 阅读 [RL 训练最佳实践](user-guide/best-practices.md) 查看端到端的完整操作示例
