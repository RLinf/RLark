# 配置项参考

## Gateway 直连地址

`--cluster-access-endpoints` 默认为 `*`，允许使用任意有效端口访问全局单播 IP 的 HTTPS 服务，包括私网地址。回环、链路本地、未指定和组播地址不在允许范围内。Gateway 为每个客户端固定一个符合规则的 IP。此策略不会将集群从 Relay 自动切换到 Direct。

显式参数替换默认值。可重复传入 `--cluster-access-endpoints=api.example.com:6443=192.0.2.10` 指定多组主机、端口和 IP。IP 必须匹配当前 DNS 解析结果。规则中包含 `*` 时仍允许其他地址。`--cluster-access-endpoints=` 禁止直连。`rlarkadm` 的 `gateway-cluster-access-endpoints` 每项对应一个参数，省略或填写 `[]` 使用 Gateway 默认值，`[""]` 禁止直连。

## Gateway 租户 MVP 模式

Gateway 的布尔参数 `--tenant-mvp` 默认为 `false`。设为 `true` 时，成员使用带租户名称的登录账号，令牌仅适用于登录时选择的租户。启用时，已有成员会话需重新登录。租户成员和租户管理员即使只属于一个租户，也必须使用 `用户名@租户名` 登录。只有内置成员（`u-user`）可用 `user` 简写 `user@default`，且须在 `default` 租户拥有有效成员关系。运营账号继续使用管理后台。

不同租户的成员和管理员可以使用相同的登录名。新开通的账号具有独立的凭据和用户 ID。所有租户均保留名称 `admin`。全局目录和 `default` 租户保留名称 `user`。其他租户中名为 `user` 的成员使用完整账号登录，例如 `user@Robotics`。改名和密码重置行为见[账号与成员名称](../api/reference.md)。

创建租户管理员或成员需要设置新账号的初始密码。首次登录后，账号可直接按其角色权限进入租户工作区。新成员初始角色为普通成员，租户管理员可以将成员设为管理员，或撤销已委派的管理员角色。MVP 接口提供账号与成员列表、创建成员以及管理员角色管理。暂停及恢复租户、修改租户信息、移除成员、转让所有者、设置默认租户、租户用量和事件查询接口关闭。已有成员关系、租户状态和审计记录保留。

## 数据库配置

Server 和 Controller Manager 通过 `--db-config` 加载核心 PostgreSQL 配置。Gateway 使用核心 HTTPS 服务；
其旧非空 `--db-config` 仅选择核心归档访问，不读取文件。

| 字段 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `host` | string | `localhost` | PostgreSQL 主机 |
| `port` | int | `5432` | PostgreSQL 端口 |
| `database` | string | `rlark` | 数据库名 |
| `user` | string | `rlark` | 数据库用户 |
| `password` | string | `rlark` | 数据库密码 |
| `sslMode` | string | `disable` | `disable`、`require`、`verify-ca` 或 `verify-full`；远程服务应使用 TLS |
| `maxOpenConns` | int | `25` | 最大打开连接数 |
| `maxIdleConns` | int | `5` | 最大空闲连接数 |
| `connMaxLifetime` | duration | `30m` | 连接最大生命周期 |
| `connMaxIdleTime` | duration | `5m` | 连接最大空闲时间 |
| `debug` | bool | `false` | 启用查询日志 |

!!! note "连接池调优"
    根据实际负载调整 `maxOpenConns` 和 `maxIdleConns`。高并发场景建议增大这两个值。

**示例：**

```yaml
host: postgresql
port: 5432
database: rlark
user: rlark
password: CHANGE_ME
maxOpenConns: 25
maxIdleConns: 5
connMaxLifetime: 30m
connMaxIdleTime: 5m
debug: false
```

## 租户默认网络

| 组件 | 选项 | 含义 |
| --- | --- | --- |
| Gateway | `--tenant-domain-pool-cidr` / `RLARK_TENANT_DOMAIN_POOL_CIDR` | 可选的 IPv4 预留网段，支持 /16 至 /24，用于在租户数据库中初始化 /24 子网。 |
| Gateway | `--tenant-domain-writer` / `RLARK_TENANT_DOMAIN_WRITER` | 现有的数据库角色。Gateway 初始化时为其授予建域权限。 |
| Controller Manager | `--tenant-domain-db-config` / `RLARK_TENANT_DOMAIN_DB_CONFIG` | 专用的租户数据库连接配置。路径非空时启用调和。 |
| Controller Manager | `--global-domain-cidr` / `RLARK_GLOBAL_DOMAIN_CIDR` | 平台预留网段，默认 `10.240.0.0/24`。 |

详见[网络管理](../admin-guide/network-security.md)。

## Gateway 应用数据库

Gateway 通过 `--application-db-config` 选择 PostgreSQL 存储系统设置及默认登录账号。
Gateway 提供 HTTP 服务前必须装配租户存储并通过路由租户语义校验。正式部署使用独立于核心的应用数据库，并启用核心归档及安全服务。

应用连接文件接受上表字段及 `sslMode`（`disable`、`require`、`verify-ca` 或 `verify-full`，默认 `disable`）。
未知字段、无效端口或连接池参数，以及空主机、数据库、用户或密码均被拒绝。`debug` 可用于兼容旧文件，
但不会启用应用数据查询日志。默认值与旧连接文件一致；请显式指定 Gateway 独立数据库和账号、替换密码，
并为远程连接选择 TLS。

```yaml
host: postgresql
port: 5432
database: rlark_gateway
user: rlark_gateway
password: CHANGE_ME
sslMode: require
```

迁移账号负责 schema/表创建；运行账号仅需应用数据读写权限，不需要 DDL 权限。
部署及迁移步骤见[升级指南](../admin-guide/upgrade.md)。

该库同时承载租户系统：租户、成员关系、用户租户偏好、配额、租户事件以及基础设施资源的租户归属绑定。
Gateway 在应用数据初始化阶段创建这些表及保留租户 `default`；配置了 `--application-db-migration-config`
时由其执行 DDL。配置应用库后，Gateway 在监听 HTTP 前必须连接该库并完成租户存储初始化。故障排查见[租户生命周期运维](../admin-guide/tenant-operations.md)。

示例 Compose 部署 `apps/rlark/docs/examples/docker-compose.yml` 将 `app-db-config.yaml` 挂载到
`/etc/rlark/app-db-config.yaml`，同时传入 `--application-db-config=/etc/rlark/app-db-config.yaml` 与
`--use-database-user-system`，并通过 `APP_DB_CONFIG` 指定宿主机文件路径。默认文件对 Compose 的 PostgreSQL
服务使用上述 camelCase 字段与 `sslMode: disable`。`KCP_IMAGE` 与 `POSTGRES_IMAGE` 覆盖 `kcp` 和
`postgresql` 服务镜像。

支持租户节点调度的配套镜像读取以下 Compose 配置。仅支持数据库用户系统的镜像会忽略这些环境变量，无法按节点分配调度。

| Compose 变量 | 默认值 | 容器内用途 |
| --- | --- | --- |
| `DB_CONFIG` | `./compose-db-config.yaml` | 容器通过服务名 `postgresql` 连接核心库。宿主机开发使用 `db-config.yaml` |
| `TENANT_DOMAIN_DB_CONFIG` | `./tenant-domain-db.yaml` | 控制器访问 Gateway 库的专用连接。Gateway 向 `TENANT_DOMAIN_WRITER`（默认 `rlark_domain_writer`）授予建域权限 |
| `TENANT_DOMAIN_POOL_CIDR` | `10.241.0.0/16` | 按 /24 切分的租户 IPv4 地址池。使用未被其他基础设施占用、网络地址对齐的 /16 至 /24 网段 |
| `GLOBAL_DOMAIN_CIDR` | `10.240.0.0/24` | 单独保留的平台网络 |
| `NODE_ALLOCATION_DB_CONFIG` | `./node-allocation-db.yaml` | 只读挂载到 Controller Manager 的 `/etc/rlark/node-allocation-db.yaml`。`RLARK_NODE_ALLOCATION_DB_CONFIG` 指向该路径 |
| `NODE_ALLOCATION_READER` | `rlark_node_reader` | Gateway 通过 `RLARK_NODE_ALLOCATION_READER` 获取要授予调度视图 SELECT 权限的角色名。显式设置为空表示由数据库管理员授权 |

## 容器镜像构建参数

`rlark`、`rlark-gateway` 与 `rlarkadm` Dockerfile 的构建阶段接受 `GOPROXY`（默认
`https://proxy.golang.org,direct`）与 `GOSUMDB`（默认 `sum.golang.org`）。各应用 Makefile 在其镜像构建目标中
暴露同名变量；快速开始脚本默认传入 `https://goproxy.cn,direct` 与 `sum.golang.org`。

## 托管控制面存储

`rlarkadm` 控制面安装/升级和控制面 Helm Chart 强制使用 PostgreSQL。自动化控制面存储部署仅支持 Kubernetes；
Docker/Raw 安装器因存储引导生命周期不完整而拒绝控制面配置。手工监督的独立二进制保留显式初始化命令及开发兼容模式，
但不构成自动化正式部署。

| DeployConfig 字段 | Helm 值 | 契约 |
| --- | --- | --- |
| `db` | `db` | 核心运行连接；已有核心数据库名称及位置必须保留 |
| `gateway-db` | `gatewayDB` | Gateway 运行连接；数据库及用户均与核心不同 |
| `db-migration` | `dbMigration` | 核心 schema 所有者；host/port/database/TLS 模式与 `db` 相同 |
| `gateway-db-migration` | `gatewayDBMigration` | Gateway schema 所有者，连接 Gateway 数据库 |
| `node-allocation-db` | `nodeAllocationDB` | 可选的节点调度只读连接。使用与 Gateway 相同的主机、端口、数据库和 TLS 模式，账号独立于四个应用账号和引导账号 |
| `postgresql.enabled` | `postgresql.enabled` | 显式部署安装器管理的 PostgreSQL；false/缺省表示外部数据库 |
| `postgresql.user`、`postgresql.password` | 相同 | 独立于全部应用账号的引导凭据；仅内置实例必填 |

各连接必须提供 `host`、`port`、`database`、`user`、`password`。DeployConfig 使用 `ssl-mode`，生成的连接文件及 Helm
值使用 `sslMode`；空模式表示 `disable`。数据库名及用户名为最长 63 字符的小写 SQL 标识符，密码不允许 NUL 或换行。
四个应用用户名必须各不相同。核心与 Gateway 可共用 PostgreSQL 实例，但不可共用数据库；迁移账号仅用于服务启动初始化。
外部数据库由其管理员创建并配置对象归属和授权。

内置 PostgreSQL 使用 `postgresql:5432`、单副本；没有存储覆盖时默认使用 30Gi PVC。不配置复制或 PostgreSQL TLS。
显式 `emptyDir` 是临时存储，不属于持久化部署。引导 SQL 仅在全新数据目录运行；修改 Secret 或配置不会轮换已有数据库密码、
重命名数据库、转移归属或迁移已填充的数据卷。

Kubernetes 凭据分为 `rlark-core-db`、`rlark-gateway-db`、`rlark-core-db-migration`、`rlark-gateway-db-migration` 四个
Secret。Server/Gateway 挂载自己的运行及初始化凭据，初始化后关闭所有者连接；Controller Manager 挂载核心运行凭据。配置节点调度连接时，仅 Controller Manager 额外挂载独立的 `rlark-node-allocation-db` Secret。
引导凭据供 PostgreSQL 使用，不提供给应用容器。
仍需配置 Kubernetes RBAC、静态加密及受限运维访问；使用 Secret 不等同于授权体系重构。

生成部署中的 Server、Controller Manager、Gateway 使用 `--storage-managed`，强制要求 PostgreSQL。Server/Gateway 在服务启动时
初始化自己的数据库，Controller Manager 校验核心迁移状态。Gateway 还要求 `--core-security`、`--core-archive`。`/readyz` 使用两秒超时检查
已配置数据库；数据库故障使 readiness 不可用，不改变 liveness，也不回退到 Secret。

Server 使用 `--db-migration-config=<owner-file>` 初始化核心表；SSH 公钥初始化保留稳定 ID 并记录租户归属，操作步骤见[核心安全存储切换](../admin-guide/upgrade.md)。Gateway 使用
`--application-db-migration-config=<owner-file>` 只在缺少 settings 表时建表并导入旧设置和固定账号密码哈希。已有表不再读取旧数据，即使表为空；没有旧数据
时创建初始状态。缺少 `rlark-ui-auth` 时 Gateway 创建随机初始凭据。读取失败或冲突阻止启动，修复后可重试，不当作空数据处理。
已有核心数据库原地保留，不复制数据库，不设应用初始化标记。不提供所有者连接参数时，独立进程使用配置的
数据库账号初始化。

Gateway 使用 `rlark_gateway_settings`：`key`（text 主键）、`value`（JSONB）、`revision`（bigint，默认 1）。
每个具体配置项使用点分 key，例如 `ssh.jumpHost`；数组、null 和空对象保留为 JSON 值，非空对象递归拆分。
字段名不接受字面点号或空字符串。预置 `admin`、`user` 的引导密码哈希存为
`auth.admin.passwordHash`、`auth.user.passwordHash`。普通系统配置接口不暴露或写入 auth 命名空间。
缺少或损坏密码哈希会阻止启动或登录，已有表不通过旧 Secret 自动修复。

Gateway 还拥有构成其用户目录的 `users` 与 `user_credentials` 两张表。`users` 保存 `id`、`username`（全局唯一）、
`login_tenant_id`、`username_changed_at`、`display_name`、`platform_role`、`status` 与时间戳；`user_credentials` 保存 `subject_id`、`password_hash`、
`must_change_password` 与 `updated_at`。两张表由 Gateway 启动初始化以 `IF NOT EXISTS` 创建。已有
`rlark_gateway_settings` 但没有这两张表的部署会在下次启动时补建，并从已存密码哈希播种；重复启动不改写已有行。
没有 `user_credentials` 行的账号可以被列出，但不能用本地密码认证。

配置应用库后，Gateway 默认通过租户存储管理本地账号。启用 `--use-database-user-system` 后，数据库插件负责登录、账号校验和改密，租户存储仍负责成员关系和角色。详见[接入用户系统](../developer-guide/user-system.md)。

RLark 自带官方数据库用户系统插件，在上述表之上实现完整的账号生命周期：账号的创建与
删除、密码策略与临时密码重置、账号 ID 规则、平台登录流程，以及控制台中的账号管理与
访问控制页面。用户 Provider 接口仍是库层面的扩展点，供需要替换该实现的部署使用；这些
flag 不提供插件配置。

数据库用户提供方为平台运营账号返回空的 `tenantIDs` 数组，即使数据库中仍有该账号的旧成员记录。内置 `admin` 使用不带租户后缀的用户名登录管理后台。租户管理员使用独立账号登录用户平台。

带租户后缀的数据库登录先按租户名称或 ID 匹配一个可见租户，再从该租户的有效用户成员中定位账号并校验密码。租户内按成员关系上的用户名登录，不同租户可以使用相同的成员名。目录中的全局用户名和成员名可以不同。旧版成员表没有用户名列时使用目录名。对于绑定了登录租户的账号，或短用户名匹配多个有效账号时，裸用户名登录返回 `401`。独立部署且没有租户表时，租户后缀可使用 `default` 或 `Default`。独立用户管理接口创建账号时要求用户名未被占用。删除账号须提供全局目录用户名。如果该名称在目录和有效成员关系中对应多个活跃账号，接口返回 `409`。仅匹配成员名无法删除账号。

租户 MVP 通过租户成员表单同时创建账号和成员关系，不开放独立目录账号的创建和删除接口，也不开放成员移除和所有权转移接口。普通账号须有有效成员关系才能登录。

未启用租户 MVP 时，创建独立目录账号不会授予成员关系。配置租户系统时，尚未加入租户的账号在创建、列表和详情中均返回空的 `tenantIDs` 数组。仅当独立目录的两张租户表均不存在时才使用默认工作区。租户表不完整时请求失败。删除仍有有效成员关系的账号返回 `409`。请先按需转移所有权，再通过租户管理移除成员关系后重试。请求与错误说明见[账号接口](../../api/swagger.yaml)。

数据库用户提供方在验证密码成功后，将该凭据的强制改密标记传给会话签发方。
数据库账号会话以不可变的账号 ID 标识用户。新账号首次登录后可以使用已分配的权限。标记为必须改密的会话可查看本人资料并修改密码，改密后的会话保留账号 ID 和原租户绑定。若使用用户名作为主体的旧会话无法读取资料，请重新登录。

## rlark-server

控制面服务器。管理 TLS/SSH 证书、Agent 注册和 Gateway API。

| 参数 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `--https-port` | int | `8443` | HTTPS 监听端口 |
| `--ssh-port` | int | `2222` | SSH 监听端口 |
| `--ssh-max-pending-targets` | int | `64` | 每个 SSH 连接的待完成上游 open 限额及独立的额外等待人数限额，必须为正；不计已建立 channel |
| `--ssh-admission-wait-timeout` | duration | `5s` | 等待 SSH open 额度的最长时间，必须为正，包含在共用的 30 秒 open context 预算内；等待队列也满时立即拒绝 |
| `--unsafe-http-port` | int | `8888` | 内部 HTTP：`/healthz`、`/readyz`、`/livez`、`/metrics` 和 Peer 代理 |
| `--auto-sign-tls-ca-cert` | bool | `false` | 若 TLS CA 证书不存在则自动签发 |
| `--tls-domains` | strings | `["localhost"]` | TLS 证书域名列表 |
| `--db-config` | string | `""` | 数据库配置文件路径 |
| `--storage-managed` | bool | `false` | 要求核心 PostgreSQL |
| `--db-migration-config` | string | 空 | 启动时使用并关闭的核心所有者连接 |
| `--peer-service` | string | `""` | 集群对等服务 DNS 名称 |
| `--peers` | strings | `[]` | 集群对等服务器地址列表 |
| `--kubeconfig` | string | `$KUBECONFIG` | kubeconfig 文件路径 |
| `--master` | string | `""` | Kubernetes API Server 地址 |
| `--in-cluster` | bool | `false` | 使用 in-cluster 配置 |
| `--kube-namespace` | string | `""` | Kubernetes 命名空间 |
| `--kube-qps` | float32 | `5000` | Kubernetes 客户端 QPS |
| `--kube-burst` | int | `8000` | Kubernetes 客户端 Burst |
| `--kube-timeout` | duration | `0` | Kubernetes 客户端请求超时 |

!!! tip "`--unsafe-http-port` 用途"
    该端点没有认证。应保持内部可见；Agent TLS 连接和证书操作使用 8443 端口。

**示例：**

```bash
rlark-server \
  --https-port=8443 \
  --ssh-port=2222 \
  --auto-sign-tls-ca-cert \
  --tls-domains=localhost,rlark.example.com \
  --db-config=/etc/rlark/db-config.yaml
```

## rlark-gateway

API 网关。处理所有 REST API 请求，包括集群管理、任务管理和存储操作。

| 参数 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `--addr` | string | `:8080` | API 网关绑定地址；`rlarkadm` 会覆盖为 `:8090` |
| `--db-config` | string | `""` | 旧归档标记；非空选择核心服务，不读取文件 |
| `--application-db-config` | string | `""` | Gateway 独立 PostgreSQL 连接；独立进程兼容启动导入旧应用 Secret |
| `--registry-self-service` | bool | `true` | 允许具备写权限的成员维护本租户镜像凭据。设为 false 可关闭租户维护入口。后台运营始终只读。 |
| `--storage-url-ttl-seconds` | int | `300` | 单个对象 GET URL 的最大有效期，1–300 秒 |
| `--storage-managed` | bool | `false` | 要求应用 PostgreSQL 及核心服务 |
| `--application-db-migration-config` | string | 空 | 启动时使用并关闭的 Gateway 所有者连接 |
| `--node-allocation-reader` | string | `RLARK_NODE_ALLOCATION_READER` 或空 | 需要 `--application-db-config`。初始化时向指定的已有角色授予调度视图 SELECT 权限。仅支持小写 PostgreSQL 标识符，禁止 `public` |
| `--tenant-mvp` | bool | `false` | 将成员会话绑定到单个工作区，租户管理范围见本页的 Gateway 租户 MVP 模式 |
| `--use-database-user-system` | bool | `false` | 已配置应用库时选用数据库用户插件 |
| `--core-security` | bool | `false` | 使用管理员双向 TLS 通过 Server 管理 SSH 公钥。使用 PostgreSQL 时必须启用。关闭时 Gateway 直接使用租户登记 Secret。 |
| `--core-archive` | bool | `false` | 使用核心快照查询与持久化 Job 恢复服务；要求 Server PostgreSQL |
| `--server-address` | string | `https://rlark-server.rlark-system.svc:8443` | 证书签名的 RLark Server 地址 |
| `--kubeconfig` | string | `$KUBECONFIG` | kubeconfig 文件路径 |
| `--master` | string | `""` | Kubernetes API Server 地址 |
| `--in-cluster` | bool | `false` | 使用 in-cluster 配置 |
| `--kube-namespace` | string | `""` | Kubernetes 命名空间 |
| `--kube-qps` | float32 | `5000` | Kubernetes 客户端 QPS |
| `--kube-burst` | int | `8000` | Kubernetes 客户端 Burst |
| `--kube-timeout` | duration | `0` | Kubernetes 客户端请求超时 |

**示例：**

```bash
rlark-gateway \
  --addr=:8080 \
  --core-archive=true \
  --server-address=https://rlark-server:8443
```

## rlark-controller-manager

Controller Manager 可通过 `--node-allocation-db-config=<file>` 从 Gateway 应用数据库读取版本化视图 `rlark_node_scheduling_v1`。配置文件应使用具有数据库 CONNECT、模式 USAGE 和该视图 SELECT 权限的账号。先启动 Gateway 初始化视图，再启用按分配调度。启用该视图后，只有当前有效的调度授权允许新派发，包括默认租户的历史节点。空授权集不允许派发。视图不可用时控制器停止新派发，在重新调谐时重试。命令行和环境变量都未提供连接时，控制器仅调度到任务所属租户拥有的节点。其他租户独占预留的节点不会入选；共享分配只在有效且具有 schedule 权限时生效。多个集群有同名节点时，按名称匹配的分配不能用于调度。

控制器管理器。调和 Job 和 Domain 资源。

| 参数 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `--server-address` | string | `https://rlark-server.rlark-system.svc:8443` | RLark Server 地址 |
| `--db-config` | string | `""` | 数据库配置文件路径 |
| `--storage-managed` | bool | `false` | 要求已迁移的 PostgreSQL 并拒绝 Secret 持久化；启动不执行 DDL |
| `--leader-election` | bool | `true` | 启用 Leader Election（高可用） |
| `--leader-election-key` | string | `rlark-controller-manager` | Leader Election 锁键（`name` 或 `namespace/name`） |
| `--node-allocation-db-config` | string | `RLARK_NODE_ALLOCATION_DB_CONFIG` 或空 | 节点调度只读连接文件。命令行参数优先于环境变量 |
| `--leader-election-id` | string | `""` | 预留的参与者标识；controller-runtime 当前自行生成标识 |
| `--metrics-bind-address` | string | `:8080` | Metrics 端点绑定地址 |
| `--health-probe-bind-address` | string | `:8081` | 健康检查端点绑定地址 |
| `--management-unreachable-grace-period` | duration | `5m` | 管理面持续不可达多久后 `/healthz` 失败、由 kubelet 重启容器；kubeconfig 以 `subPath` 挂载，重启后的容器读到的仍是同一地址，因此端点或 CA 变更需人工更新配置并重建 Pod。`0` 表示关闭该检查，负值非法 |
| `--job-controller-workers` | int | `8` | Job 控制器最大并发调和数 |
| `--task-controller-workers` | int | `8` | Task 控制器最大并发调和数 |
| `--workflow-controller-workers` | int | `8` | Workflow 控制器最大并发调和数 |
| `--node-controller-workers` | int | `8` | Node 控制器最大并发调和数 |
| `--domain-controller-workers` | int | `8` | Domain 控制器最大并发调和数 |
| `--job-sync-controller-workers` | int | `8` | Job 数据库同步控制器最大并发调和数 |
| `--task-sync-controller-workers` | int | `8` | Task 数据库同步控制器最大并发调和数 |
| `--workflow-sync-controller-workers` | int | `8` | Workflow 数据库同步控制器最大并发调和数 |
| `--node-sync-controller-workers` | int | `8` | Node 数据库同步控制器最大并发调和数 |
| `--orphan-sweep-interval` | duration | `10m` | 清扫父对象已消失的 DomainPeer 与 Task 的基准周期，实际间隔带 80–120% 抖动，取值必须为正 |
| `--orphan-sweep-page-size` | int | `200` | 单次孤儿清扫每页列举的子对象数量上限，取值必须为正 |
| `--orphan-stale-ttl` | duration | `15m` | 子对象被标记为孤儿后，清扫器删除它之前的等待时长，取值必须为正 |
| `--task-freshness-resync-interval` | duration | `2m` | 兜底重扫的基础周期：重新入队 Pending Task，使 Node watch 事件丢失不会让聚合的 `pullProgress`/`events` 无上界滞后；实际间隔带 80–120% 抖动，`0` 表示关闭扫描，负值非法 |
| `--task-freshness-resync-page-size` | int | `200` | Task 新鲜度重扫时每页最多列出的 Task 数量 |
| `--kubeconfig` | string | `$KUBECONFIG` | kubeconfig 文件路径 |
| `--master` | string | `""` | Kubernetes API Server 地址 |
| `--in-cluster` | bool | `false` | 使用 in-cluster 配置 |
| `--kube-namespace` | string | `""` | Kubernetes 命名空间 |
| `--kube-qps` | float32 | `5000` | Kubernetes 客户端 QPS |
| `--kube-burst` | int | `8000` | Kubernetes 客户端 Burst |
| `--kube-timeout` | duration | `0` | Kubernetes 客户端请求超时 |

!!! note "单实例部署"
    单实例部署时建议设置 `--leader-election=false` 以避免不必要的选举开销。

!!! note "Task 新鲜度由事件驱动"
    Task 控制器从 Pending Task 所观察的 Node 上聚合 `pullProgress` 与 `events`。其快路径是 Node watch：只唤醒上报进度或事件真正发生变化所涉及的 Pending Task，控制器自身不再按固定间隔重新入队。新鲜度重扫是 watch 事件丢失时唯一能为滞后设定上界的机制，且只在选举出的 leader 上运行。每一轮都会翻完所有分页，覆盖全部 Task，无论数量多大都不会漏掉任何一个；当控制器处理不过来时，扫描会等待而不是丢弃，因此一轮耗时可能超过 `--task-freshness-resync-interval`，下一轮随之推迟。设置 `--task-freshness-resync-interval=0` 会让聚合状态完全依赖 watch 投递，仅用于排障，不建议在生产环境使用。

**示例：**

```bash
rlark-controller-manager \
  --server-address=https://rlark-server:8443 \
  --db-config=/etc/rlark/db-config.yaml \
  --leader-election=false \
  --metrics-bind-address=:8080 \
  --health-probe-bind-address=:8081
```

## rlark-agent

数据面 Agent。部署在每个集群或节点上。管理节点注册、Task 执行和跨集群网络。

| 参数 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `--server-address` | string | `https://localhost:8443` | RLark Server 地址 |
| `--server-hostname` | string | `""` | 服务器 TLS 预期主机名 |
| `--client-cert` | string | `""` | 客户端 TLS 证书路径 |
| `--client-key` | string | `""` | 客户端 TLS 私钥路径 |
| `--ca-cert` | string | `""` | CA 证书路径 |
| `--insecure-skip-tls-verify` | bool | `false` | 跳过 TLS 证书验证 |
| `--agent-type` | string | `kubernetes` | 启动 Runtime：kubernetes/docker/raw；兼容旧大小写输入；Docker/Raw 节点管理与显式启用 Docker 执行具有不同[合同](../api/reference.md) |
| `--node-state-dir` | string | `/var/lib/rlark/agent` | Docker/Raw 私有持久标签目录（0700），仅 Linux 服务进程 |
| `--docker-endpoint` | string | `""` | Docker 专用可选本机 `unix:///path` 端点，用于有界只读版本探测，不代表执行能力 |
| `--docker-execution-enabled` | bool | `false` | 显式启用 UniversalPod 节点执行 preview；要求 Docker node 模式和本机 unix Docker 端点，见[执行合同](../api/reference.md) |
| `--mode` | string | `cluster` | Agent 角色：cluster 或 node |
| `--node-startup` | string | `external` | cluster 专属节点部署责任：external 或 embedded；managed 不支持 |
| `--embedded-node-metrics-bind-address` | string | `:8082` | 仅 cluster+embedded；节点健康/metrics/pprof，与 cluster metrics 使用独立端口；`0` 禁用 |
| `--config` | string | `""` | 仅启动时读取的 v1 YAML 文件；显式 CLI 覆盖文件 |
| `--tensorboard-image` | string | `rlinf/tensorboard:2.15.1-rc1` | cluster 专属可信镜像；支持旧环境默认来源 |
| `--sidecar-containers` | string | `auto` | cluster 专属：声明的 Sidecar 以何种形式落地（`auto`/`enabled`/`disabled`）；契约参见本页「Agent Sidecar Container 模式」 |
| `--leader-election` | bool | `false` | 保留的历史选项，未接入当前 Agent manager（不执行选主门控） |
| `--leader-election-key` | string | `default/rlark-agent` | Leader Election Key（namespace/name） |
| `--leader-election-id` | string | `$HOSTNAME` / `$POD_NAME` / `node` | 选主参与者标识；每个参与者必须唯一 |
| `--metrics-bind-address` | string | `:8081` | Metrics 端点绑定地址 |
| `--task-pull-controller-workers` | int | `8` | Task pull 控制器最大并发调和数 |
| `--task-runtime-resync-period` | duration | `15m` | cluster 模式共享 Task Runtime 修复扫描的基础周期；实际间隔使用 80%–120% 抖动，`0` 表示禁用，负值无效；node-only 模式接受这个共享 flag，但不会运行扫描器 |
| `--addon-pull-controller-workers` | int | `8` | Addon pull 控制器最大并发调和数 |
| `--task-runtime-push-controller-workers` | int | `8` | 每个已注册 workload root 的 root/instance hint 调谐并发上限；RBAC preflight 与 flag 迁移见 [Agent 指南](../admin-guide/agent.md) |
| `--node-push-controller-workers` | int | `8` | Node push 控制器最大并发调和数 |
| `--pod-push-controller-workers` | int | `8` | Pod push 控制器最大并发调和数 |
| `--pod-orphan-sweep-interval` | duration | `5m` | 管理 Pod 孤儿扫描间隔，包含本地 Pod 已不存在的旧版（legacy）Pod CR |
| `--pod-orphan-sweep-page-size` | int | `200` | 每页扫描的管理 Pod 数量 |
| `--pod-stale-ttl` | duration | `15m` | 本地 Pod 缺失后以 `Unknown`/陈旧状态保留、再删除管理 Pod 的时长 |
| `--rlark-server-ssh-address` | string | `""` | RLark Server SSH 地址（user@host:port） |
| `--rlark-server-ssh-host-key` | string | `""` | RLark Server SSH Host Key |
| `--ssh-max-connections-per-domain` | int | `4` | 每个 Domain 的物理 SSH 连接上限；单连接 channel 负载增长时连接池会弹性增加 transport |
| `--image` | string | `""` | RLark tools/网络/SSH 镜像；Kubernetes cluster 模式 Task 装配在 preflight 前要求非空（无隐式默认值） |
| `--enable-same-cluster-direct` | bool | `true` | 启用同集群 Pod 直接访问 |
| `--enable-cross-cluster-direct` | bool | `true` | 尚未实现。该参数可以接受但不生效；跨集群流量始终走 SSH 中继 |
| `--kubelet-dir` | string | `""` | Kubelet 目录（用于查找 Pod UID） |
| `--image-pull-enabled` | bool | `true` | 启用镜像预拉取 |
| `--containerd-socket` | string | `/run/containerd/containerd.sock` | Containerd Socket 地址 |
| `--containerd-namespace` | string | `k8s.io` | Containerd 命名空间 |
| `--node-name` | string | `$NODE_NAME` | 本地节点名称 |
| `--nodeserver-unix-socket` | string | `/var/run/rlark/nodeserver.sock` | NodeServer Unix Socket 地址 |
| `--kubeconfig` | string | `$KUBECONFIG` | kubeconfig 文件路径 |
| `--master` | string | `""` | Kubernetes API Server 地址 |
| `--in-cluster` | bool | `false` | 使用 in-cluster 配置 |
| `--kube-namespace` | string | `""` | Kubernetes 命名空间 |
| `--kube-qps` | float32 | `5000` | Kubernetes 客户端 QPS |
| `--kube-burst` | int | `8000` | Kubernetes 客户端 Burst |
| `--kube-timeout` | duration | `0` | Kubernetes 客户端请求超时 |

Pod 孤儿扫描用于兜底处理遗漏的本地删除事件。它只删除 Agent 作用域内、本地 Pod UID 或已验证管理 Task UID 已失效的镜像。旧版镜像仅在以 UID 命名的镜像、存活本地 Pod 注解、管理命名空间、Task UID 以及可用的 Domain 全部一致时才会被接管；身份不明确的旧对象保持不变，需要手动清理。延迟删除会有意保留同名替代 Pod，因此旧镜像可能持续到下一次扫描。

SSH 连接池为每个活跃 Domain 从一条 transport 开始；单条 transport 持续承载较高 channel 负载时，连接池会在后台扩容，最多不超过 `--ssh-max-connections-per-domain`。扩容期间请求继续使用已有 transport，空闲 transport 会自动回收。

!!! tip "`--mode` 参数说明"
    - `cluster`：仅运行集群级 Agent，管理集群范围内的资源
    - `node`：NodeServer、网络、镜像预拉取与事件；没有节点本地 Task assignment controller
    - 用 `--mode=cluster --node-startup=embedded` 组合本机节点服务与集群控制器。默认 external 不发现或部署其他 Agent。旧组合角色值明确拒绝，不保留 alias。

**示例：**

```bash
rlark-agent \
  --mode=cluster --node-startup=embedded \
  --server-address=https://rlark-server:8443 \
  --client-cert=/etc/rlark/agent-cert.pem \
  --client-key=/etc/rlark/agent-key.pem \
  --ca-cert=/etc/rlark/ca-cert.pem \
  --image=ghcr.io/rlinf/rlark:v0.1.1 \
  --node-name=worker-01
```

<a id="agent-startup-file-and-validation"></a>

### Agent Sidecar Container 模式

`--sidecar-containers` 用于选择 cluster Agent 在 Kubernetes Task 中以何种形式落地自己声明的 Sidecar。它是一个期望行为开关，并不代表数据面实际具备的能力。空值等同于 `auto`。

| 取值 | 解析方式 | 落地形式 |
| --- | --- | --- |
| `auto`（默认） | 读取数据面 API Server 版本一次 | `>= 1.29` 保留 restartable init container；更低版本把所有声明的 Sidecar 降级为普通 container。版本无法读取或无法解析时启动失败，不做猜测 |
| `enabled` | 不读取版本 | 始终使用 restartable init container |
| `disabled` | 不读取版本 | 始终使用降级形式 |

`auto` 只是依据 `SidecarContainers` feature gate 默认开启的版本推断预期行为，并不验证该 gate 是否真正生效。v1.29 及以上集群如果在 API Server 上关闭了该 gate，或者 kubelet/节点不遵守 `Container.restartPolicy`，声明的 restart policy 仍可能被忽略。此类集群应固定为 `disabled`。

该模式在 cluster Agent 装配运行时时解析一次并随后冻结，修改取值需要重启 Agent。`auto` 的版本读取遵循启动 context，并额外受 15 秒探测超时约束；若 context 已取消，则直接失败而不会发出请求。`enabled` 与 `disabled` 不会访问 API Server。

该选项仅适用于 cluster 模式：node 模式下显式设置会被拒绝。`rlarkadm` 在 DeployConfig 中以 `kubernetes.sidecar-containers` 暴露同一设置，并渲染为 cluster Agent 参数。已废弃的 `KUBERNETES_SUPPORT_SIDECAR_FEATURE` 环境变量仅在解析模式为 `auto` 时生效，严格为 `false` 时强制降级；请迁移到 `--sidecar-containers=disabled`。

各取值的运维后果与恢复步骤参见 [Agent 管理指南](../admin-guide/agent.md)；解析出的能力在 Task 降低过程中如何应用，参见 [Kubernetes Task Runtime 文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes/README.md)。

### Agent 启动文件与校验

这与 `rlarkadm` DeployConfig 是不同合同。文件必须是一个 YAML 文档，包含 `version: v1` 与 `options` 映射，键使用上述 Agent flag 名称但不含 `--`（不接受 CLI 诊断/help/version）。未知字段或选项、重复键、alias、null、集合和错误标量类型均拒绝。字符串和 duration 必须是 YAML 字符串；bool 与数字必须使用原生 YAML 类型。显式 `false` 和 `0` 不视为缺失。

```yaml
version: v1
options:
  mode: cluster
  agent-type: kubernetes
  node-startup: external
  server-address: https://rlark-server:8443
  client-cert: certs/agent.pem
  client-key: certs/agent-key.pem
  ca-cert: certs/ca.pem
  kubeconfig: kubeconfig
  image: ghcr.io/rlinf/rlark:v0.1.1
  sidecar-containers: disabled
  task-runtime-resync-period: 0s
```

执行 `rlark-agent check-config --config agent.yaml` 做本地校验，或 `rlark-agent print-config --config agent.yaml` 校验并输出脱敏有效选项及来源。两个子命令接受与正常启动相同的配置参数，可放在子命令前后；均不连接或启动 worker。旧诊断 flag 不再接受。`rlark-agent healthcheck --url http://127.0.0.1:8081/readyz` 用于容器健康检查，以有界超时（默认 2 秒）访问本地 Agent `/livez` 或 `/readyz` 端点；不加载凭据、不连接控制面，连接失败或非 200 响应返回非零退出码。文件路径相对于配置目录解析，CLI/环境路径相对于启动工作目录解析。不做 Shell/环境插值或文件热更新，配置变化需要重启。本加载器不支持 managed 部署、文件监听和共享 rollout desired 状态。

优先级为显式 CLI > 文件 > 下列兼容环境默认来源 > 内置默认值。诊断显示来源层，任意字符串（包括路径、身份和 SSH 密钥材料）脱敏；仅显示已校验角色/Runtime 枚举和 typed 数字/bool/duration。输出不能作为可复用配置文件。

| 环境变量 | 选项 | 适用范围 / 保留的解释 |
| --- | --- | --- |
| `KUBECONFIG` | `kubeconfig` | 本地 Kubernetes API；为空保留 client-go 的 in-cluster 回退 |
| `NODE_NAME` | `node-name` | node/embedded 本地 Kubernetes 节点名 |
| `HOSTNAME`，其次 `POD_NAME` | `leader-election-id` | cluster 选主参与者身份，否则为 `node` |
| `RLARK_TENSORBOARD_IMAGE` | `tensorboard-image` | cluster；去空白后非空值，否则内置镜像 |
| `KUBERNETES_SUPPORT_SIDECAR_FEATURE` | `sidecar-containers` | 已废弃。cluster；仅在解析模式为 `auto` 时生效，严格为 `false` 时强制降级，其余值不影响自动版本比较 |

node 模式拒绝显式新 cluster 专属选项，包括 `node-startup: external`；显式 embedded metrics 地址还要求 embedded。历史共享 flag 在不使用的角色中仍接受（例如 node 的 Task resync、external cluster 的预拉取），不因此启用服务。Kubernetes cluster 要求可信 tools 和 TensorBoard 镜像。node/embedded 要求 node-name、socket、正数 drain timeout、正数 SSH 连接上限，启用预拉取时要求 containerd 配置。in-cluster 不能与 kubeconfig/master 共存；QPS/burst 必须是有限正数，timeout 非负。监听地址必须是 host:数字端口或 `0`，embedded 使用独立的非零端口。必须提供证书及 HTTPS Server 地址；CA 省略时保留现有系统根信任行为，不安全 TLS 仍是显式风险选项。

本地诊断不证明凭据有效、授权、backend 身份或 API 可达。正常启动仍构建客户端，在 manager 启动前执行现有有期限的 Task 装配权限/metadata preflight。管理范围来自证书 namespace；节点名不是身份或授权证明。小写启动类型显式映射现有 `Kubernetes` API/Provider/claimant Kind，持久 selector 不变。

正常启动先检查本地依赖，再启动受监督的 bootstrap tunnel。成功握手确认 Server 已注册，之后才执行管理 API preflight；权限传播在期限内重试，绝不跳过。本地检查、注册等待、管理检查和节点 informer 初次同步各有 30 秒 deadline。业务 worker 启动前必须构建全部选定角色。失败时关闭/join bootstrap tunnel，不回滚注册对象；修正访问/配置并重启，见 [Agent 指南](../admin-guide/agent.md)。本地诊断子命令不连接、不注册，也不执行这些 API 检查。

## rlark-network-sidecar

网络 Sidecar。与每个 Task Pod 一起运行，通过 TUN 设备和 gVisor netstack 实现跨集群 Pod 到 Pod 网络通信。

| 参数 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `--sidecar-unix-socket` | string | `/var/run/rlark/nodeserver.sock` | NodeServer Unix Socket 路径 |
| `--sidecar-tun-name` | string | `gnet0` | TUN 设备名称 |
| `--sidecar-tun-mtu` | int | `1500` | TUN 设备 MTU |
| `--sidecar-proxy-listen` | string | `:5700` | Proxy TCP 监听地址 |
| `--sidecar-metrics-listen` | string | `:5790` | Metrics 与 pprof HTTP 监听地址；设为空值可禁用 |
| `--sidecar-hosts-sync-enabled` | bool | `true` | 启用 hosts 文件同步 |
| `--sidecar-hosts-sync-interval` | duration | `30s` | NodeServer 不支持 hosts watch 接口时的兜底轮询间隔 |
| `--sidecar-hosts-file` | string | `/etc/hosts` | hosts 文件路径 |

新版 sidecar 通过 NodeServer 的 `/watch_hosts` 长轮询接口接收 hosts 变化，通常可在约一秒内完成更新。如果接口不可用，会自动退回配置的轮询间隔，从而兼容旧版 NodeServer。

**示例：**

```bash
rlark-network-sidecar \
  --sidecar-unix-socket=/var/run/rlark/nodeserver.sock \
  --sidecar-tun-name=gnet0 \
  --sidecar-tun-mtu=1500
```

## rlark-tools sshd

`sshd` 子命令提供对运行中 Task Pod 的 SSH 访问。Agent 总是将 `rlark-tools` 注入到 `/rlark-tools/rlark-tools`，需要 SSH 的工作负载通过 `rlark-tools sshd` 启动服务。

| 参数 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `--port` | string | `22` | SSH 监听端口 |
| `--shell` | string | `""` | Shell 二进制路径（默认 /bin/bash） |
| `--authorized-key-file` | string list | `/var/run/rlark/ssh/authorized_key` | 每次认证时重新打开的 authorized-key 文件；可重复传参或使用逗号分隔列表 |

Kubernetes workload Environment Handler 会在默认路径挂载归当前 Task incarnation 所有的 Secret。该 mount 使用目录 projection 且不使用 `subPath`，从而允许 kubelet 发布 Secret 更新。空文件不贡献任何 key；所有已配置来源均为空时关闭公钥认证。每个显式配置文件都必须保持可读；任一文件读取失败时，本次认证会 fail-closed，而不是静默使用其余文件。更新受 kubelet Secret projection 的最终一致性影响，不保证瞬时撤销访问。`RLARK_SSH_PUBLIC_KEY` 和用户目录下的 `~/.ssh/authorized_keys` 不再作为 fallback；在内置 workload 路径之外启动 `rlark-tools sshd` 时，可重复传入 `--authorized-key-file`。

```bash
rlark-tools sshd \
  --authorized-key-file=/var/run/rlark/ssh/authorized_key \
  --authorized-key-file=/etc/rlark/admin_authorized_keys
```

## 集群管理形态

Agent 角色（`--mode=cluster|node`）和运行时（`--agent-type`）不选择集群管理拓扑。
资源字段合同见 [CRD 参考](crd.md)，接入和显式配置步骤见
[节点服务接入](../admin-guide/node-service-access.md)。

## Agent Task 执行环境变量

| 变量 | 默认值 | 说明 |
| ------ | -------- | ------ |
| `RLARK_TENSORBOARD_IMAGE` | `rlinf/tensorboard:2.15.1-rc1` | 可信 TensorBoard 镜像，在 Agent 启动边界解析一次并注入 Task 装配。空值/空白值使用默认值，非空值会去除首尾空白。环境变量仍是过渡的运维配置接口。 |
| `KUBERNETES_SUPPORT_SIDECAR_FEATURE` | 未设置 | 已废弃的 `--sidecar-containers` 覆盖项，仅在模式为 `auto` 时读取。严格为 `false` 时将 restartable init sidecar 降低为普通 container 并打印废弃告警，其余值保留自动 API Server 版本比较。请改用 `--sidecar-containers=disabled`。 |
| `RLARK_ENABLE_UNSAFE_TASK_PRIVILEGES` | `false` | 仅当值严格等于 `true` 时开启旧版 unsafe Task 模式。 |

unsafe Task 模式会在 Workload 编译阶段为 Task Pod template 中已经声明的 container 和 init container 授予 privileged 权限，并为 Ray Head 以外的任务启用宿主机网络。之后由 Environment binding 注入的 container 不受该旧版特权覆盖逻辑影响；每个可信 Environment Handler 会自行声明所需的 security context。特别是，跨 Domain Network sidecar 仍通过可信 Network profile 获得 privileged 和 `NET_ADMIN`，RLark Tools 与 TensorBoard 则保持各自声明的权限。仅应在可信集群中启用该模式。

## 存储 Provider 配置

Gateway 使用的对象存储后端配置。

| 字段 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `accessKeyId` | string | `""` | 访问密钥 ID |
| `secretAccessKey` | string | `""` | 访问密钥 Secret |
| `bucket` | string | `""` | Bucket 名称 |
| `endpoint` | string | `http://localhost:9000` | 存储端点 |
| `region` | string | `us-east-1` | 区域 |
| `usePathStyle` | bool | `false` | 使用路径风格寻址 |
| `provider` | string | `""` | 存储提供商名称 |

!!! tip "MinIO vs AWS S3"
    使用 MinIO 时建议设置 `usePathStyle: true`，使用 AWS S3 时无需设置。

## rlarkadm 部署配置

`rlarkadm install -f` 使用的 YAML 配置文件。使用方法参见 [CLI 参考](cli.md)。

### 顶层字段

下表名称是 `rlarkadm` 接受的准确 YAML 键名。

| 字段 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `apiVersion` | string | — | API 版本（必填）；仓库示例使用 `rlark.io/v1alpha1` |
| `kind` | string | — | 必须为 `DeployConfig` |
| `plane` | string | — | 必填：`control`（控制面）或 `data`（数据面） |
| `control-plane-address` | string | `""` | Server HTTPS/WSS 地址；数据面部署时必填 |
| `server-address` | string | `https://rlark-server.<命名空间>.svc:8443` | Gateway 与 Controller Manager 访问 Server 使用的地址；默认指向部署命名空间内的 Server Service |
| `db` | DBConfig | 未设置 | 核心运行连接。完整的连接字段见本页「托管控制面存储」 |
| `kubernetes` | KubernetesEnv | 未设置 | Kubernetes 部署环境 |
| `docker` | DockerEnv | 未设置 | Docker 部署环境 |
| `raw` | RawEnv | 未设置 | Raw 部署环境 |
| `cert` | CertConfig | 未设置 | 证书配置；数据面部署时必填 |
| `insecure-skip-tls-verify` | bool | `false` | 跳过 Server TLS 验证 |

!!! warning "运行时支持范围"
    配置 schema 仍保留 `kubernetes`、`docker` 和 `raw`，但当前仅支持 Kubernetes 工作负载路径。现阶段部署不应使用 Docker 或 Raw；这两种路径不受支持，也不推荐使用。Kubernetes 数据面还必须提供 `control-plane-address` 和 `cert`。

### DBConfig

| 字段 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `host` | string | `postgresql` | PostgreSQL 主机 |
| `port` | int | `5432` | PostgreSQL 端口 |
| `database` | string | `rlark` | 数据库名 |
| `user` | string | `rlark` | 数据库用户 |
| `password` | string | `rlark` | 数据库密码 |

### KubernetesEnv

| 字段 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `management-api` | string | `kcp` | 管理 API 模式：`kcp` 部署 kcp 和可选 etcd；`kubernetes` 将 RLark 资源存储在目标集群中，且不部署 kcp/etcd |
| `kubeconfig` | string | `""` | kubeconfig 文件路径；空值使用 client-go 常规加载规则 |
| `gateway-image` | string | `""` | Gateway 镜像 |
| `controller-manager-image` | string | `""` | Controller Manager 镜像 |
| `server-image` | string | `""` | Server 镜像 |
| `agent-image` | string | `""` | Agent 镜像 |
| `image` | string | `""` | RLark 共享镜像回退值；在数据面还会启用网络 Sidecar 和 SSH 支持 |
| `kcp-image` | string | `""` | kcp 镜像 |
| `etcd-image` | string | `""` | 内置 etcd 镜像；仅设置该字段且未配置外部地址时启用内置 etcd |
| `postgresql-image` | string | `""` | PostgreSQL 镜像；仅设置顶层 `db` 块时启用 PostgreSQL |
| `ui-image` | string | `""` | UI 镜像 |
| `image-pull-secrets` | 字符串列表 | 空 | `rlark-system` 命名空间中已有的镜像拉取 Secret 名称，应用到所有组件 Pod |
| `replicas` | int | `0`（解析为 `1`） | 组件默认副本数 |
| `storage` | StorageConfig | 未设置 | 默认存储配置 |
| `kcp` | ComponentConfig | 未设置 | kcp 当前限制为单副本。未配置 `etcd` 时使用 StatefulSet 并支持持久化存储；部署或指定外部 etcd 时使用 Deployment |
| `etcd` | EtcdConfig | 未设置 | etcd 组件配置。`address` 为空时部署 etcd，非空时使用外部 etcd |
| `postgresql` | ComponentConfig | 未设置 | PostgreSQL 组件配置 |
| `containerd-socket` | string | `/run/containerd/containerd.sock` | 节点 Agent 的 Containerd Socket 路径 |
| `sidecar-containers` | string | `""`（解析为 `auto`） | cluster Agent 的 Sidecar 落地形式：`auto`、`enabled` 或 `disabled`；参见本页「Agent Sidecar Container 模式」 |

!!! tip "镜像优先级"
    `gateway-image` 等组件专用镜像优先于 `image`。

### DockerEnv

!!! warning "当前不支持"
    这些字段为兼容性保留在 schema 中，但 Docker 不是当前支持的工作负载路径，不建议用于部署。

| 字段 | 类型 | 说明 |
| ------ | ------ | ------ |
| `gateway-image` | string | Gateway 镜像 |
| `controller-manager-image` | string | Controller Manager 镜像 |
| `server-image` | string | Server 镜像 |
| `agent-image` | string | Agent 镜像 |
| `image` | string | RLark 共享镜像回退值 |
| `kcp-image` | string | kcp 镜像 |
| `etcd-image` | string | etcd 镜像 |
| `postgresql-image` | string | PostgreSQL 镜像 |
| `ui-image` | string | UI 镜像 |

### RawEnv

!!! warning "当前不支持"
    这些字段为兼容性保留在 schema 中，但 Raw 不是当前支持的工作负载路径，不建议用于部署。请使用 Kubernetes。

| 字段 | 类型 | 说明 |
| ------ | ------ | ------ |
| `gateway-artifact` | string | Gateway 二进制路径 |
| `controller-manager-artifact` | string | Controller Manager 二进制路径 |
| `server-artifact` | string | Server 二进制路径 |
| `agent-artifact` | string | Agent 二进制路径 |
| `network-sidecar-artifact` | string | Network Sidecar 二进制路径 |
| `kcp-artifact` | string | kcp 二进制路径 |
| `etcd-artifact` | string | etcd 二进制路径 |
| `postgresql-artifact` | string | PostgreSQL 二进制路径 |

### CertConfig

数据面部署时必须提供。

| 字段 | 类型 | 说明 |
| ------ | ------ | ------ |
| `ca-cert` | string | 内联 CA PEM 或已存在的文件路径 |
| `agent-cert` | string | 内联 Agent 证书 PEM 或已存在的文件路径 |
| `agent-key` | string | 内联 Agent 私钥 PEM 或已存在的文件路径 |

### StorageConfig

| 字段 | 类型 | 默认值 | 说明 |
| ------ | ------ | -------- | ------ |
| `type` | string | | 存储类型：emptyDir、hostPath、pvc |
| `host-path` | string | `""` | hostPath 类型的主机路径 |
| `storage-class` | string | `""` | PVC 类型的 StorageClass；空值使用集群默认值 |
| `size` | string | `""` | 存储大小 |
| `node-selector` | map | 空 | 工作负载节点选择器 |

### ComponentConfig

| 字段 | 类型 | 说明 |
| ------ | ------ | ------ |
| `replicas` | int | 副本数 |
| `storage` | StorageConfig | 存储配置 |

### EtcdConfig

| 字段 | 类型 | 说明 |
| ------ | ------ | ------ |
| `address` | string | etcd 地址 |
| `replicas` | int | 副本数 |
| `storage` | StorageConfig | 存储配置 |

**示例（控制面）：**

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: control
kubernetes:
  gateway-image: ghcr.io/rlinf/rlark-gateway:v0.1.1
  controller-manager-image: ghcr.io/rlinf/rlark:v0.1.1
  server-image: ghcr.io/rlinf/rlark:v0.1.1
  kcp-image: kcp:v0.30.0
  postgresql-image: postgres:15
  ui-image: ghcr.io/rlinf/rlark-ui:v0.1.1
  replicas: 1
db:
  host: postgresql
  port: 5432
  database: rlark
  user: rlark
  password: CHANGE_ME
```

**示例（数据面）：**

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://rlark.example.com:8443
cert:
  ca-cert: /path/to/ca-cert.pem
  agent-cert: /path/to/agent-cert.pem
  agent-key: /path/to/agent-key.pem
kubernetes:
  kubeconfig: ~/.kube/config
  agent-image: ghcr.io/rlinf/rlark:v0.1.1
  image: ghcr.io/rlinf/rlark:v0.1.1
```

新建本地账号获得稳定的 `u-` 标识，可使用初始密码登录。更换密码后，后续请求使用改密返回的新令牌。
