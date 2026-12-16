# 集群升级

RLark 支持对数据面集群进行批量升级。通过创建升级任务，可以指定目标镜像和配置，系统会自动在选定的集群上执行升级，并在失败时自动回滚。

本页说明运维操作流程。资源模型与组件边界见[技术架构](../architecture.md)的「集群升级」小节。如果只需手工升级单个 Agent 而不走升级任务，见 [Agent 安装与升级](agent.md)。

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
回退到 Pod 日志。已有空表也跳过导入；缺少或损坏固定账号密码配置会阻止启动或登录，需要运维修复，不能自动合并 Secret。
实现细节见
[应用数据包](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/appdata/README.md)。

!!! warning "回滚需要核对数据"
    移除参数或运行仅支持 Secret 的版本会重新读取保留的 Secret，而这些数据在数据库写入后已过期。
    回滚前停止所有 Gateway 副本，将设置及账号核对并同步到选定的数据源。数据库密码哈希不可逆，必须保留
    安全的迁移前备份或显式重置账号密码。仅重新使用旧 Secret 不能保留迁移后的修改。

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

### 核心安全存储切换

安全备份核心数据库和 `rlark-ssh-keys`。已有 `ssh_user_keys` 表直接使用，不读取或合并 Secret 数据。
只有缺少表时才在同一事务内建表并导入旧 Secret；公钥重复或数据错误使建表回滚，修复后重启即可。
导入期间不要直接编辑旧 Secret。成功后重启不再读取它，即使公钥表为空。

Server 初始化成功后，所有 Gateway 才启用 `--core-security=true`。更新后的 UI 使用稳定 `sk-...` ID；
核心数据库 API 删除要求稳定 ID，不接受数字索引。旧 Secret 写入遵循上述维护窗口约束。回滚前需核对
数据库修改并同步到选定的数据源。无数据库 Server 和 Secret 模式 Gateway 仍是兼容模式，不等同于持久化
安全服务。Gateway 证书吊销转发至 Server，要求核心存储。

删除堡垒机公钥或吊销证书影响后续认证检查，不终止已有连接，也不改工作负载注入的授权公钥。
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
- 批量升级仅支持 Kubernetes 数据面与 `kubernetes` DeployConfig。Docker/Raw 工作负载运行时和升级驱动未实现；控制面的部署环境不会扩大此支持范围。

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
