# 集群升级

RLark 支持对数据面集群进行批量升级。通过创建升级任务，可以指定目标镜像和配置，系统会自动在选定的集群上执行升级，并在失败时自动回滚。

本页说明运维操作流程。资源模型与组件边界见[技术架构](../architecture.md)的「集群升级」小节。如果只需手工升级单个 Agent 而不走升级任务，见 [Agent 安装与升级](agent.md)。

## 租户资源升级

### 升级前

1. 记录现有管理 API、命名空间、核心库和 Gateway 应用库的连接目标。备份两库、管理面资源及相关 Secret，核对恢复方法。保留原数据卷。以原 `user` 账号记录任务 ID、存储声明和镜像凭据名称，以便升级后比对。不要记录密码或密钥内容。
2. 对照 [Helm 配置示例](../../examples/control-plane-values.yaml)检查实际 values。按租户分配节点时配置 `nodeAllocationDB`，自动创建租户默认域时配置 `tenantNetwork`。两项默认均为空。外部 PostgreSQL 或已有数据卷需要提前在 Gateway 应用库准备独立的调度只读账号与建域写账号，分别授予数据库 CONNECT 和 public 模式 USAGE。角色权限见本页「控制面存储部署与恢复」。
3. 按[网络域规划](network-security.md)核对平台网段、租户地址池和已有网络，每个活跃租户预留一个可用的 /24，包括 `default`。按下方「共享命名空间与卷」处理存量负载，暂停受影响的任务提交和写入。

### 组件切换和恢复调度

1. 先升级每个数据集群的 Agent，确认集群和节点 Agent 就绪。集群 Agent 负责工作负载和凭据分发，所有相关集群完成租户凭据检查后再开放多租户任务。涉及 Server 存储或堡垒机切换时，同时遵循本页的核心归档和安全存储流程。
2. 依次升级 Controller Manager、Gateway 和 UI。Gateway 启动时初始化租户、成员和凭据，无需单独运行数据迁移 Job。在 Gateway 创建调度视图并完成授权前保持暂停调度。外部 PostgreSQL 需由管理员补授视图 SELECT 权限。确认 Gateway 所有副本就绪后再切换 UI。
3. 在管理后台核对节点分配。启用租户网络时，确认 `default` 租户的 `dm-default-default` 已就绪。保留历史任务引用的网络域，验证新任务的 Worker 可以互通。
4. 使用原密码以 `user@default` 登录[用户平台](../user-guide/tenant-accounts.md)。逐项核对历史任务、存储声明和镜像凭据。无租户标签的业务对象按 `default` 读取，原创建者标记为 `user` 的任务对应内置账号 `u-user`。缺失创建者的任务不会自动授予该账号修改权限。按个人归属单独核对 SSH 公钥。
5. 用小规模任务验证镜像拉取、挂载和数据读写、日志与终端，再逐租户恢复调度。核对失败时保持停写，检查连接目标、初始化日志及资源归属。回退镜像不会撤销数据库变更，恢复备份前先核对切换后的写入。

### 历史节点分配

Gateway 首次执行节点分配迁移时，会为内置 `default` 租户的历史节点创建可使用、可调度的独占分配。可在「集群管理 → 节点管理」核对结果。节点及其注册集群均须在默认租户创建时已经存在，节点的租户标签为 `default` 或未设置、名称在管理面唯一，且所属集群已上架、Agent 命名空间归属明确。迁移跳过正在删除的对象、已有任何绑定的节点，以及时间戳无法证明早于默认租户创建的对象（含同一秒内注册的对象）。升级前回收过且符合条件的节点也会补分配。迁移完成后，手动回收的节点留待重新分配，后续新注册的节点由管理员分配。管理 API 或数据库读取、写入失败时，Gateway 会在后续启动时重试，迁移完成后再提供服务。

### 共享命名空间与卷

切换 Agent 前，在各数据集群盘点共享命名空间的工作负载根对象（包括存量 DaemonSet）、Pod、Service、Secret、ConfigMap、PVC，以及关联的 PV 和 StorageClass。记录管理面 Task UID、所属租户、卷保留策略并验证备份。暂停受影响负载的新调度，趁旧 Agent 仍在运行时停止旧写入端，确认所有旧 Pod 均已退出。归属不明的对象保留，交由运维核查。切换后逐租户启动，核对命名空间、运行状态和卷数据。回退时先停新写入端，回拷并校验切换后写入的数据，恢复旧 Agent 和旧负载，验证后再开放调度。

镜像凭据原位于 `rlark-system` 时，Delivery 先生成租户副本。仍有 Pod 引用旧拉取凭据时会阻止清理。停止原工作负载并等待 Pod 退出，再在租户命名空间中启动。

CSI StorageClass 仍引用 `kube-system` 时，Delivery 报告 `TargetPlacementFailed`。StorageClass 参数和已有 PV 的卷源不能原地修改。迁移期间保留原声明和凭据。针对同一后端创建一条新的租户存储声明，暂停写入，逐卷备份并校验数据。在租户命名空间使用新存储类重建 PVC，依存储提供方的恢复或重新绑定流程恢复数据，验证业务挂载、读取、写入及数据内容，并保留经过验证的回退路径。所有使用方切换后方可退役旧声明。显式删除旧 CSI 凭据前要核对所有 PV 引用，包括回收策略为 Retain 且已释放的卷。校验后由运维人员删除旧凭据。

rclone 制备器需要 PersistentVolume 的 `patch` 权限来调和删除终结器。如果已释放的卷停在 Terminating，且制备器报告 PV patch 被拒绝，请应用插件的 RBAC，等待卷清理完成后再退役 CSI 凭据。

## Gateway 应用数据迁移

应用数据库存储 Gateway 系统设置及默认登录账号，不存储 Job/Task/Node/Workflow 快照、SSH 公钥、
证书吊销记录、镜像仓库凭证或 StorageClass 声明。连接参数及支持范围见[配置参考](../reference/configuration.md)。

1. 安全备份 `rlark-system-config`、`rlark-ui-auth` 及已有应用数据库。备份包含凭证，不要输出到日志。
   创建 Gateway 数据库及账号，以受限权限挂载连接文件。已有核心数据库及 `--db-config` 保持不变。
2. 停止所有 Gateway 副本，并禁止通过其他工具修改应用设置或账号密码。不能同时运行 Secret 模式与数据库模式
   的副本，否则它们会读取不同的数据源。所有副本使用相同 `--application-db-config` 和管理 API 地址/Namespace。
3. 缺少 settings 表时，Gateway 启动仅导入 `ssh`、`log`、`deployment` JSON 分类中的已知字段。
   未知字段保留在不修改的原 Secret 中，不导入数据库，也不承诺分类更新保留它们；启动不清理已有数据库行。旧 `sshJumpHost`/`sshJumpPort`
   只在 `ssh` 分类不存在时补入。系统设置 Secret 不存在时导入空设置。`rlark-ui-auth` 必须含非空
   `admin-password`、`user-password`；原用户名、角色、默认租户及密码去除首尾空白的语义保持一致，长密码也保留。
   JWT 签名密钥仍在 Secret 中，不因导入而轮换。
4. 初始化成功后才启动监听。验证两个账号登录正常，系统设置和历史日志配置符合预期。导入失败会回滚；
    修复来源数据或连接问题后重启。已识别 JSON 或字段类型错误、不支持的 Secret 类型、无效密码哈希需要运维修复，
   不会自动替换数据。

初始化采用事务，并在多副本之间串行执行。已有 settings 表直接使用，不重复读取旧应用数据；
JWT 签名密钥仍单独加载。原 Secret 保留，但数据库模式的写入不更新它们。设置或登录所需数据库不可用时返回
`503`，不回退到 Secret。历史日志请求无法读取日志配置时也返回 `503`；日志后端实际查询失败仍按既有契约
回退到 Pod 日志。已有空表也跳过导入；缺少或损坏固定账号密码配置会阻止启动，需要运维修复。Gateway 将应用数据库中保存的固定账号哈希复制到缺失的租户凭据记录，登录时使用租户凭据。重启和并发初始化均保留已有密码及强制改密标记。登录支持包含长密码的 `bcrypt-sha256:` 格式和已有的原始 bcrypt 租户凭据。
实现细节见
[应用数据包](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/appdata/README.md)。

!!! warning "回滚需要核对数据"
    移除参数或运行仅支持 Secret 的版本会重新读取保留的 Secret，而这些数据在数据库写入后已过期。
    回滚前停止所有 Gateway 副本，将设置及账号核对并同步到选定的数据源。数据库密码哈希不可逆，必须保留
    安全的迁移前备份或显式重置账号密码。仅重新使用旧 Secret 不能保留迁移后的修改。

## WebTerminal 升级

先升级所有 Gateway 副本，再发布控制台。回滚时先恢复控制台。使用 HTTPS/WSS，确保代理保留 WebSocket 升级、查询参数和 `Sec-WebSocket-Protocol` 请求头，并避免记录该头的值。握手约定见 [API 参考](../api/reference.md)。验证时，在另一个页签登录管理后台，确认 Worker 创建者仍能从用户平台打开终端。

## 创建升级任务

### 控制面存储部署与恢复

正式控制面部署使用独立的核心/Gateway PostgreSQL 数据库和四个应用账号：两个初始化 schema 所有者、两个仅有 DML
权限的运行账号。配置及默认值见[配置参考](../reference/configuration.md)。可共用 PostgreSQL 实例；授权策略重构和
PostgreSQL 复制管理不在此范围内。

部署工具提供数据库连接并启动服务，不要求单独执行存储迁移命令或 Job。Server/Gateway 在对外提供服务前初始化自己的数据库：

| 已有部署 | 启动行为 |
| --- | --- |
| 没有数据库 | 核心与 Gateway 初始化各自的数据库，有旧 Secret 数据则分别导入 |
| 已有数据库 | 原库继续作为核心数据库；Gateway 初始化独立应用库并导入旧设置和账号 |
| 已初始化 | 直接使用持久化数据，不重复导入旧数据 |

Gateway 使用 Recreate 部署策略，旧 Pod 退出后才启动新 Pod；该策略不覆盖此前 Server 的存储权威切换。
存储切换期间，管理员须保证没有旧存储写入，或明确接受期间的新变更丢失。在该约束下，不要求旧 Gateway 进程完全停止；
部署工具不验证写入静默。导入后以数据库为准，不再合并后续 Secret 变更。丢失的变更可能包括公钥删除／撤销、密码和配置修改；
升级后须通过新服务重新操作并确认必要的变更。
没有旧数据则创建初始状态；读取失败或数据冲突会阻止启动，修复后可重试。已成功步骤在重试时保留。

**租户节点分配** 使用[配置参考](../reference/configuration.md)中的 `node-allocation-db`（Helm 为 `nodeAllocationDB`）。升级时保留这项配置，手工修改的 Deployment 参数可能被覆盖。

1. 全新内置 PostgreSQL 会创建专用登录角色。已有内置数据卷不会重放初始化 SQL，需提前创建该角色，授予 Gateway 数据库的 CONNECT 和 public 模式的 USAGE 权限。Gateway 在每次启动时通过初始化连接授予调度视图 SELECT 权限。角色不存在时，请先创建角色，再重启 Gateway。
2. 外部 PostgreSQL 由管理员配置相同的角色和连接权限。先启动 Gateway 创建视图，再由管理员执行 `GRANT SELECT ON public.rlark_node_scheduling_v1 TO rlark_node_reader`（按实际角色名调整）。避免授予底表权限。
3. 用只读角色连接 Gateway 数据库，执行 `SELECT 1 FROM public.rlark_node_scheduling_v1 LIMIT 1`，空结果也表示成功。任务一直等待且没有 Worker 时，检查 Controller Manager 的参数、只读文件挂载和视图权限。恢复视图权限后控制器会重试。修改凭据后需重启使用该文件的 Pod。替换或停用读账号时，由管理员撤销旧授权。

保留已有核心地址和库名。外部 PostgreSQL 需要可用数据库及所有者/运行账号授权；内置引导只创建全新数据目录中的数据库。
所有者账号需要已有对象的权限，运行账号需要业务读写和序列权限及相应所有者默认授权。准备数据库不等于复制数据。
覆盖持久化部署前做常规备份，部署后检查就绪状态、已有历史和账号登录。

Helm 的 KCP 管理 API 引导仍使用 post-install hook，首次 KCP 安装不能使用 `--wait`/`--atomic`，因为服务需要该 hook 生成的
kubeconfig。Kubernetes 管理模式没有存储 hook 导致的就绪等待限制。

数据库故障使已配置的 `/readyz` 探针失败，liveness 不强制重启，保留 Secret 不是回退数据源。先恢复连接及凭据；运行账号没有 DDL
权限，缺少迁移状态时应使用有效初始化凭据重启归属方服务，而非提升运行账号权限。
凭据轮换需要同步修改 PostgreSQL 角色和对应 Secret；生成连接文件使用 `subPath`，之后应滚动重启服务 Pod。

回滚仅改变应用镜像，不回滚数据库历史、导入数据源或密码哈希。仅使用兼容已持久化 schema 及托管存储契约的二进制。
降级到 Secret 模式需要维护窗口和显式数据核对，保留 Secret 本身已过期。恢复数据库备份必须协调停止写入者并审查备份后的新增数据；
不得仅为升级通过而删除公钥、快照、吊销或应用配置记录。

### 核心归档与恢复切换

备份核心数据库，启动已配置数据库的 Server，确认同步 Job 恢复可用。原快照/历史表保留。
Gateway 启用 `--core-archive=true` 并连接可达的 admin-mTLS Server。旧非空 `--db-config` 选择相同服务
但不读取文件；Gateway 的 `--enable-secret-backend` 被拒绝。不会从旧观测生成不存在的历史。
应用数据库配置保持独立。核心数据库故障返回不可用，不降级为只查询活动对象。归档启动直接返回创建的 Job。
响应不确定时，重试前检查活动目标；没有恢复 worker 或操作记录。契约见 [API 参考](../api/reference.md)。

如果现有 Gateway 发送预览字段 `restoreCreatorId`，先更新 Gateway，使其通过快照前置条件标识已授权的版本，再更新 Server。Server 严格解码恢复请求，遇到未知字段返回 `400`。

### 核心安全存储切换

1. 备份核心数据库、管理命名空间中的 `rlark-ssh-keys` 和业务租户公钥 Secret，暂停公钥注册变更。启用业务租户公钥前，排空并停止所有旧版 Server／堡垒机副本。旧 SSH 监听器认证时可能不检查公钥所属租户。
2. 启动支持租户隔离的 Server。已有登记保留 ID、租户、注释和登记时间，缺少租户的行归属 `default`。缺少公钥表时还会导入默认租户的旧 Secret。业务租户公钥 Secret 按用途标签、规范名称和租户标签一次性导入。重复公钥、格式错误、归属冲突或读取失败会回滚事务，修复源数据后可重启重试。导入成功后，重启不会恢复随后删除的公钥。
3. Server 初始化成功后，所有 Gateway 启用 `--core-security=true`。用目标租户和 SSH 注册名验证公钥列表与认证，再恢复写入。数据库模式按稳定的 `sk-...` ID 删除公钥。无数据库的独立 Server 仅支持有限的安全服务，Gateway 转发证书吊销需要核心存储。
4. 回滚前停止 SSH 监听器和注册写入方，备份当前注册数据，将变更核对并同步到选定的数据源。公钥表非空时数据库拒绝降级。核对变更后恢复升级前备份。确认数据源只含默认租户公钥后，才将流量切到不支持隔离的 Server。

删除堡垒机公钥阻止新认证和已有连接的新 Pod 通道，已打开的流和注入公钥保留。证书吊销影响后续认证。
核心数据库故障时拒绝证书/公钥认证；HTTP 凭证检查返回 `503`，SSH 认证失败。恢复数据库服务后恢复访问。
实现见[安全包](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/security/README.md)。

进入 **管理后台 → 集群升级**，点击 **创建升级任务**。

### 基本配置

| 字段 | 说明 | 必填 |
|------|------|------|
| 备注 | 描述本次升级的目的，便于后续识别 | 否 |
| 升级镜像 | 含升级工作进程的 rlarkadm 镜像地址，例如 `registry/rlarkadm:v0.0.10` | 是 |
| 目标集群 | 选择要升级的集群，支持多选 | 是 |

升级 Job 按原值使用传入镜像引用，并显式运行 `/usr/local/bin/rlark-upgrade`。
只有运行中的 cluster Agent 已能为 Job 显式指定此命令时，才使用 `rlarkadm` 镜像。
已有独立 worker 镜像只要包含此可执行文件即可继续使用，运行中的 Job 不被重写。

#### 迁移依赖镜像默认入口的 Agent

旧 Agent 创建升级 Job 时不指定 `command`，依赖镜像默认入口。
不要向这些 Agent 提交统一 `rlarkadm` 镜像：其默认入口运行管理 CLI 而非升级 worker，
CLI 正常退出可能被误判为升级成功。

1. 保留默认入口运行 `/usr/local/bin/rlark-upgrade` 的已有独立 worker 镜像。
2. 使用该 worker 和完整 DeployConfig，将 `agent-image` 指向新核心镜像；也可
   [手工 rollout Agent](agent.md)。worker 镜像与 Agent 镜像必须区分。
3. 确认两个 Agent 工作负载均已完成 rollout。检查更新后的 cluster Agent 创建的 Job，
   确认 `spec.template.spec.containers[0].command` 为 `["/usr/local/bin/rlark-upgrade"]`，
   再依赖统一镜像。rollout 前创建的 Job 保持不变，不能作为新行为的验证依据。
4. 后续升级使用统一 `rlarkadm` 镜像。若 Agent 回滚到旧版本，应恢复使用独立 worker，
   直到显式指定命令的能力恢复。

worker 使用 in-cluster 凭证。仅挂载 kubeconfig 的普通 Docker 直跑不受支持，
具体要求见[执行器契约](https://github.com/RLinf/RLark/blob/main/apps/rlarkadm/pkg/upgradeexecutor/README.md)。

### 高级配置

| 字段 | 说明 | 默认值 |
|------|------|--------|
| 并发数 | 同时升级的集群数量 | 1 |
| 失败容忍比例 | 允许的失败集群占比（0-1），超过后中止升级 | 0 |
| 超时（秒） | 每个集群升级的超时时间 | 600 |
| 失败时自动回滚 | 升级失败后是否自动回滚到之前版本 | 开启 |

### 部署配置

这里使用 `rlarkadm` **DeployConfig** 合同，不是 Agent 启动文件（`version: v1` + `options`）。升级从 DeployConfig 重新生成独立的 cluster Deployment 与 node DaemonSet，并重启进程；不会热加载 Agent 启动文件、保留自定义 embedded 拓扑，也不实现 `node-startup=managed`。手动添加的参数或配置文件挂载不会在生成的 workload 替换中保留。自定义启动文件/embedded 部署应使用各自的 rollout 流程，见 [Agent 启动配置](../reference/configuration.md)。

如需修改 agent 镜像或其他部署配置，在 **部署配置** 中填写 YAML。

**部署配置** 是完整的 `DeployConfig` YAML，用于指定升级后的部署参数。可以将升级过程类比为 Helm Chart 部署：
- **升级镜像**（rlarkadm，包含 rlark-upgrade）相当于 Chart 包
- **部署配置** 相当于 `values.yaml`，用于自定义部署参数

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://rlark-server.rlark-system.svc:8443
kubernetes:
  agent-image: registry/rlark:v0.0.67
  image: registry/rlark:v0.0.67
  image-pull-policy: Always
```

**注意事项**：
- 必须是**完整配置**，包含 `apiVersion`、`kind`、`plane` 等必填字段
- `control-plane-address` 必须填写
- `cert` 字段不需要填写（升级时证书已存在于集群中）
- 如果不需要修改配置，留空即可（使用当前配置）
- 批量升级仅支持 Kubernetes 数据面与 `kubernetes` DeployConfig。Docker 和 Raw 节点均不支持批量升级；控制面的部署环境不会扩大此支持范围。

## 查看升级任务

### 任务列表

任务列表按创建时间倒序排列，显示以下信息：

- **任务名称**：自动生成的唯一 ID（如 `up-xxxxx`）
- **状态**：
  - **等待中**：任务已创建，尚未开始
  - **升级中**：正在升级
  - **成功**：所有集群升级成功
  - **已回滚**：部分集群失败但已回滚成功
  - **失败**：部分集群失败且无法回滚
- **进度**：显示成功/失败/回滚的集群数量，如 `2/4 (1 失败, 1 回滚)`
- **创建时间**：任务创建时间

### 筛选与搜索

- **状态筛选**：点击状态列的筛选按钮，可多选显示特定状态的任务
- **搜索**：支持按任务名称或备注搜索

### 任务详情

点击任务名称进入详情页，查看：

- **进度**：各状态集群的占比条
- **任务信息**：备注、升级镜像、目标集群、并发数、超时时间、自动回滚设置
- **部署配置**：本次升级的配置内容
- **集群明细**：每个集群的状态、完成时间、详细信息

## 任务状态说明

### ClusterUpgradeJob（每个集群的执行状态）

| 状态 | 说明 |
|------|------|
| Pending | 等待执行 |
| Upgrading | 升级中 |
| Succeeded | 升级成功 |
| RolledBack | 升级失败但回滚成功 |
| Failed | 升级失败且回滚失败（或回滚未启用） |

### UpgradeJob（整体任务状态）

| 状态 | 说明 |
|------|------|
| Pending | 等待执行 |
| Upgrading | 有集群正在升级中，或有集群已完成但还有未创建的（受并发限制） |
| Succeeded | 所有集群升级成功 |
| RollingBack | 所有集群已完成，部分失败但已回滚成功 |
| Failed | 所有集群已完成，部分失败且无法回滚；或失败容忍度超限 |

**状态优先级**：
1. 有集群升级中 → **Upgrading**（即使有集群失败）
2. 全部完成 → 根据结果定 **Succeeded** / **RollingBack** / **Failed**
3. 未全部创建（并发限制）但有集群已完成 → **Upgrading**

具体每个集群的状态请查看详情页的集群明细。

## 复制创建

如需基于之前的任务快速创建新任务：

1. 在任务列表或详情页点击 **复制创建**
2. 表单自动填充之前任务的配置
3. 修改需要的字段后提交

## 删除任务

只能删除已完成的任务（非升级中/回滚中状态）：

1. 点击任务行的 **删除** 按钮
2. 确认后删除

**注意**：删除任务不会回滚已完成的升级。

## 自动回滚

当 **失败时自动回滚** 开启且存在已记录的回滚配置时，升级执行或验证失败的集群会按该配置原地恢复，随后报告为 **已回滚**。初始化或配置失败会在自动回滚前退出。如果恢复本身失败，集群报告为 **失败**，需要人工介入。关闭该选项时，失败集群报告为 **失败**，并可能停留在部分升级后的版本上。

运维注意事项：

- 回滚在升级工作负载内部执行，不是可以在控制台单独触发或取消的任务。
- 记录的状态只在确认成功后才推进，因此反复失败的尝试总是回滚到同一个已知可用版本。
- 从未成功完成过升级任务的集群没有可恢复的记录状态；请先升级一个非关键集群。
- 回滚配置无法加载时，worker 会退回本次请求配置；此时已回滚结果不证明旧版本已恢复。
  接受恢复结果前应检查 worker 日志以及实际部署的镜像和配置。

回滚为何以这种方式执行，见 [rlark-upgrade 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlarkadm/pkg/upgradeexecutor/README.md)。

## 常见问题

### Q: 升级失败，如何查看原因？

进入任务详情，查看 **集群明细** 中失败集群的 **信息** 字段。也可查看升级 Pod 的日志：

```bash
kubectl logs -n rlark-system <upgrade-pod-name>
```

### Q: 升级过程中可以取消吗？

当前不支持取消。可以删除 UpgradeJob，但已开始的升级会继续执行。

### Q: 回滚会恢复配置吗？

回滚使用上次升级成功时记录的配置，包括镜像和部署配置。

### Q: 如何修改控制面地址？

在 **部署配置** 中填写新的地址：

```yaml
control-plane-address: https://new-server:8443
```

### Q: 多个集群同时升级失败怎么办？

每个集群独立执行升级和回滚。失败的集群会根据配置决定是否回滚。可在详情页查看每个集群的具体状态。

### 将历史 SSH 登记归属到个人账号

切换前停止公钥写入和旧跳板，备份数据库与所有登记 Secret。移除 Server 的 `--ssh-membership-url`、Gateway 的 `--ssh-membership-addr` 和内部 Service 的 8091 端口。先启动 Server，再发布 Gateway 和 UI。不要让两个版本共用可写目录。回滚时停止所有监听器与写入方，核对增量变更后恢复升级前的数据库、Secret 和部署配置。

按租户比对稳定 ID 与 SHA256 指纹。已绑定账号的设备迁移到管理方配置，改用控制台提供的完整登录名。旧别名不再用于这些设备。历史认证时间与来源 IP 留空。Core 管理列表中 `managedBy=legacy-unverified` 的未绑定记录没有 Pod 授权。核验用户目录和设备清单后才可绑定，不从别名或注释推断归属。数据库目录全部属于同一已核验账号时，在核心数据库上用 `psql -X` 执行[归属脚本](https://github.com/RLinf/RLark/blob/main/hack/bind-ssh-key-owners.sql)。通过 `-v` 提供 `tenant_id`、`owner_id` 和包含全部 `id`、`alias`、`fingerprint`、可选唯一 `name` 的 `approved_keys` JSON 数组。清单不符会回滚。多人目录和 Secret 登记需逐条核验，通过 [Core 接口](../api/reference.md) 按版本绑定，保留拒绝策略直至 Gateway 核验成员。

Gateway 启动、成员或租户变更时同步个人策略，每 30 秒再次核对。身份查询失败时尝试下发拒绝策略。Gateway 不可用或写入失败期间，Server 沿用最后成功的策略，撤销可能延迟。检查 Gateway 同步错误和 Core 中实际生效的策略。上线前验证已选公钥的所有者可登录、未选设备和普通转发被拒绝。紧急撤销可删除登记并在需要时排空现有会话。
