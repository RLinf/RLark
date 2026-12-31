# 用户、租户与业务命名空间

RLark 区分三种身份：**用户（user）** 是操作的执行者，**租户（tenant）** 是业务资源的
所有者，**命名空间（namespace）** 是工作负载在数据面集群中的放置位置。三者必须分开，
这是有意的设计：一个用户属于多个租户，一个租户跨多个集群，而命名空间放置是部署策略，
必须能够在不改写资源归属语义的前提下调整。

因此 RLark 的核心模型不要求 Tenant 与 Namespace 是同一个概念，也不阻止上层产品配置
Tenant 与 Namespace 的一对一映射。这类映射应放在显式的租户配置中，以便后续演进为
按集群放置或一对多放置时，不触碰归属语义。

Tenant、User、Membership、角色、能力、UsageBinding 等术语定义见
[核心概念](../concepts.md)。本页描述数据模型，以及改动租户相关代码路径时必须满足的
契约；请求与错误契约见 [API 约定](api-conventions.md)。

本地账号、自定义身份提供者与主体映射见[接入用户系统](user-system.md)。

## 身份矩阵

| 身份 | 事实来源 | 请求中的携带方式 | 决定什么 |
| --- | --- | --- | --- |
| 平台身份（`admin` / `user`） | 登录时签发的 JWT，权威目录模式逐请求复核平台角色 | `Authorization: Bearer` | 调用方能否触碰控制面配置，以及能否跨租户读取 |
| 当前租户 | PostgreSQL 中的 `tenants` 与 `tenant_memberships` | MVP 成员会话、显式选择或服务端回退 | 请求创建的资源归属哪个租户，以及按哪个租户的角色与能力求值 |
| Subject | 当前身份提供者返回的稳定用户 ID | 由 JWT subject 推导 | 写入 `rlark.io/created-by` 的稳定 ID |

请求头只是建议性输入。授权一律由服务端对照成员关系存储判定；调用方声明一个自己并非
成员的租户时会被拒绝，而不是被收窄。

## 数据模型

Agent 按管理面 Task 或租户 Delivery 的完整稳定租户 ID，在每个选定的数据集群解析出 `ns-<租户ID>`。例如 `te-0123456789abcdef` 对应 `ns-te-0123456789abcdef`。缺少租户标签的历史业务对象归属 `default`，使用 `ns-default`。数据面的 `rlark-system` 用于 RLark 系统组件和平台控制记录。

首次投放会创建命名空间。系统命名空间中的不可变 ConfigMap 提供归属记录，Agent 使用记录 UID、租户标签和命名空间注解核对归属。归属冲突或命名空间正在删除会阻止投放。删除单个 Task 会保留租户命名空间及记录，其他负载仍可使用。

管理面的 Task、上报 Pod、DomainPeer 和按集群分发的 Delivery 声明使用集群注册作用域。上报 Pod 记录实际数据面命名空间，供日志和终端定位。正常上报和恢复扫描均核对本地 Pod 的控制器链和 UID、集群注册作用域中的 Task，以及租户命名空间归属记录。维护期间，共享系统命名空间的旧 Pod 仍可通过携带当前 Task UID 且确属该 Task 的工作负载根对象上报。Kubernetes 的 CRD 定义、StorageClass 和 PV 属于集群级资源。维护窗口步骤见[集群升级](../admin-guide/upgrade.md)。

PostgreSQL 是租户关系的事实来源。管理 API 在每个业务对象上携带它的投影，因此读取一个
Job 的人无需访问数据库即可知道归属。

| 表 | 内容 | 关键约束 |
| --- | --- | --- |
| `tenants` | ID、显示名、描述、状态、状态原因、settings、创建者、父租户、revision | 状态为 `Active` 或 `Suspended`；`revision` 支撑乐观并发 |
| `tenant_memberships` | 租户、subject、subject 类型、成员名、角色、状态、加入与过期时间、revision | 用户成员名在租户内唯一，带租户限定的登录按成员名匹配账号。MVP 模式保留最后一名有效管理员，完整 API 模式保留最后一名活跃 Owner |
| `users` | Subject ID、用户名、显示名、平台角色 | 账号 ID 不可变，目录用户名全局唯一 |
| `user_credentials` | 口令哈希、must-change-password 标记 | 与 `users` 分离，轮换口令不会改写身份记录 |
| `user_tenant_preferences` | 默认租户、最近使用租户 | 两者都只是解析提示，绝不作为授权输入 |
| `tenant_quotas` | 按租户的配额记录 | 仅平台运营方可写 |
| `tenant_events` | 只追加的租户审计轨迹 | 通过 `GET /api/v1/tenants/{id}/events` 读取 |
| `resource_usage_bindings` | 分配给租户的基础设施资源 | 部分唯一索引保证每个资源最多一条 `exclusive` 绑定 |

所有迁移语句使用 `IF NOT EXISTS`，所有种子数据使用 `ON CONFLICT DO NOTHING`，
因此在部分失败后重放迁移会收敛，而不是直接中止。

## ID 规范

ID 是永久的，显示名不是。不要从名称、用户名或标签值推导身份。

| 类别 | 格式 | 保留值 |
| --- | --- | --- |
| 租户 | `te-` + 16 位小写十六进制字符 | `default` |
| 人类用户 | `u-` + 后缀 | `u-admin`、`u-user` |
| 服务账号 | `sa-` + 后缀 | — |
| 成员关系 | `m-` + 后缀 | — |

`tenant.NewID` 生成 ID，`tenant.ValidateID` 拒绝非法 ID。生成冲突由 Store 层处理，
最多重试三次后让请求失败；handler 不得自行实现重试。

## 当前租户解析

MVP 模式下，成员会话绑定到登录时选定的租户。租户请求头、路径中的租户 ID 和终端租户参数必须与会话一致，冲突时返回 404。以下回退顺序适用于未绑定租户的请求。

1. 读取有效成员关系。MVP 管理员管理直接查库，完整 API 模式使用最长两秒的缓存并在写入时使本地缓存失效。
2. 若携带 `X-RLark-Tenant`，先校验格式。显式但非法的选择返回
   `400 INVALID_ARGUMENT`，绝不静默回退。
3. 从存储实时读取指定租户。租户状态刻意不做缓存，因此暂停在下一个请求即生效。
4. 拒绝正在删除的租户。
5. 要求调用方在该租户中拥有 Active 成员关系。平台 `admin` 无需成员关系即可选择任意租户。
6. 仅当请求头缺失时才执行回退选择，顺序为：用户默认租户、最近使用租户、唯一可访问
   租户、按 `(created_at, id)` 排序的第一个可访问租户。平台 `admin` 不携带请求头时
   保持跨租户只读视图，此时任何写入都必须显式指定租户。

第 3 至第 5 步统一返回 `404`，并通过 `details.reason` 区分 `tenant_not_found`、
`tenant_unavailable`、`not_a_member`，使得试探请求头无法区分"租户不存在"与
"租户不可用于该调用方"。完全没有任何成员关系的调用方返回
`403 TENANT_REQUIRED`，控制台据此跳转到无租户页面。

解析过程输出 `rlark_tenant_membership_cache_total`（按结果）与
`rlark_tenant_resolution_rejections_total`（按原因）两个指标，标签取值均来自固定集合。

租户目录会校验请求上下文并列出可读的成员关系。租户管理按路径 ID 校验对应租户的权限，MVP 成员会话还会检查登录时绑定的租户。

## 归属与派生

归属信息保存在业务对象的 Kubernetes 元数据中，因此 CRD spec 与既有存储载荷保持兼容：

```yaml
metadata:
  labels:
    rlark.io/tenant-id: te-0123456789abcdef
  annotations:
    rlark.io/created-by: u-9f2c1d
    rlark.io/created-by-username: alice
```

`rlark.io/created-by` 记录稳定的 subject ID。用户名是额外的展示用注解，不得用于授权。

租户元数据沿 Workflow → Job → Task → Pod 继承，并附加到 Task 创建的数据面工作负载。StorageClass 和镜像仓库资源也会展示所属租户。租户的 CSI 和镜像拉取 Secret 投递到解析出的工作负载命名空间。

Gateway 在创建时写入归属，并拒绝请求体声明一个调用方无权操作的租户；在更新时从存储
对象重新对齐身份元数据，而不信任请求体，因此客户端无法通过 patch 标签把对象迁移到
其他租户，`created-by` 注解也不会被覆盖。

启用应用数据库时，Gateway 以当前租户为资源访问范围。租户目录供成员选择有权进入的工作区。资源授权、共享读取和错误码见[租户作用域](api-conventions.md)。

归属沿派生链 Workflow → Job → Task → Pod 继承，并进一步传递到为 Task 创建的数据面
工作负载。父对象没有租户标签（即租户体系之前写入的资源）时，子对象回退为 `default`。
该回退只在内存中计算，绝不回写旧记录。

## 成员关系与读取范围

一个主体可以同时是多个租户的成员。成员身份按租户记录，因此同一主体在一个租户是
Owner、在另一个租户是普通成员；唯一约束是 `(tenant_id, subject_id)` 组合，主体本身
不唯一。在租户 Owner 或平台管理员加入成员记录之前，用户不属于任何租户。

启用应用库后，工作负载的读写都限定在所选工作区。即使用户在其他工作区也有成员关系，仍须先选中对应工作区才能访问其工作负载。目录可以列出多个成员关系。MVP 模式下，`GET /api/v1/users/me` 返回会话绑定的成员关系。平台运营账号在该响应中的成员列表为空。

## 隔离底线

按 [Gateway 作用域规则](api-conventions.md)校验资源，包括共享的 Node 和 Domain。验证当前范围外的具名工作负载返回 404，越界列表过滤被拒绝，平台运营账号无法变更或执行租户工作负载。`default` 回退用于无标签的存量资源。没有可用工作区的成员收到 `TENANT_REQUIRED`。

## 生命周期

租户状态为 `Active` 或 `Suspended`。`tenant.TransitionStatus` 显式声明允许的源状态集合，
因此遇到非预期的当前状态会直接失败，而不是被强行纠正。

暂停状态持续到租户恢复，读取仍然可用。验证原本有权限的工作负载写入和执行请求会返回 `403 TENANT_SUSPENDED`。账号和分配接口需要单独验证。成员仍可修改本人用户名，平台运营人员仍可创建和释放资源使用绑定，各操作仍须通过原有校验。参见[租户生命周期运维](../admin-guide/tenant-operations.md)。

暂停策略描述控制器如何处理正在进行的工作。

| `suspendPolicy` | 效果 |
| --- | --- |
| `LetRunningFinish` | 运行中的工作继续执行 |
| `StopRunning` | Gateway 记录该开关；在注入了 `tenant.WorkloadGate` 的部署中，控制器同时停止继续派生，并在受影响的 Workflow 上写入 `TenantSuspended` condition |

第二行刻意跨两个进程：Gateway 拥有租户记录，因而拥有判定权，但它不派生 Job。核心控制器
不读取租户存储，而是声明一个窄接口：

```go
// apps/rlark/pkg/tenant
type WorkloadGate interface {
	StopNewWorkloads(ctx context.Context, tenantID string) (bool, error)
}
```

核心二进制目前不配置该门控：controller-manager 注册 Workflow reconciler 时传入 nil 的
`WorkloadGate`。nil 门控不阻断任何派生，返回错误的门控同样不阻断 —— 一次租户存储故障
不应冻结所有 Workflow。只有明确的肯定回答才会停止派生。因此在默认部署中，`StopRunning`
只改变租户控制台记录的内容，在拥有租户管理的一方注入查询存储的门控之前不会真正暂停 Job。

恢复时按幂等方式重放派生：控制器从当前状态收敛，已创建的对象不会被重复创建。该 condition
在解除时被移除而不是置为 `False`，使"不再门控"与"门控判定失败"保持可区分。

Gateway 拒绝 `settings` 中的未知键。`defaultRuntime`、`defaultLabels`、`defaultImageRegistryID` 和 `terminalStateRetentionDays` 仅校验并保存，写入后不会自动应用默认值或安排数据清理。

| 键 | 允许的值 | 行为 |
| --- | --- | --- |
| `defaultDomain` | 字符串 | Gateway 在[选择 Job 网络域](../api/reference.md)时检查该值。直接提交的 Task 模板不继承该值 |
| `defaultRuntime` | 字符串 | 不自动选择运行时 |
| `defaultLabels` | 键和值均为字符串的映射 | 不为新资源追加标签 |
| `defaultImageRegistryID` | 字符串 | 不自动选择镜像仓库 |
| `terminalStateRetentionDays` | 正整数 | 不控制终态记录的保留或删除 |
| `suspendPolicy` | `LetRunningFinish` 或 `StopRunning` | 记录上文所述的暂停策略 |

## 租户存储的测试前提

端到端测试应为 Gateway 配置独立的 PostgreSQL 应用库，并从正常登录的客户端访问租户 API。验证缺少应用库配置时托管模式在监听前退出，独立单租户模式的租户写请求返回 501。恢复路径应在已运行的 Gateway 上断开应用库连接，检查租户查询返回 503 和 `store_unavailable`，恢复连接后用同一会话重新读取原租户。部署前提见[租户生命周期运维](../admin-guide/tenant-operations.md)。

## 新增或修改租户相关代码路径

- 使用 `tenant.Allows` 按能力判定授权。handler 中不得比较角色字符串，UI 中不得按角色
  分支。
- 从已解析的请求上下文取当前租户。不要读请求头，也不要硬编码 `default`。
- 通过公共的创建/更新辅助函数写入归属，保证稳定 subject ID 与 `created-by` 注解一致。
- 变更操作用资源 revision 配合 `If-Match` 做并发保护，不匹配时映射为 `409 CONFLICT`。
- 补充失败路径测试。隔离行为就在 handler 所在处覆盖：`apps/rlark-gateway/pkg/httpapi/tenant_scope_test.go`
  覆盖作用域解析、跨租户列表过滤、他租户对象拒绝，以及无标签旧对象的回落；
  `apps/rlark-gateway/pkg/httpapi/tenant_admin_test.go` 覆盖租户创建、成员变更、
  最后所有者规则、暂停，以及未配置时的应答。新的租户作用域入口应加入其中之一。
  执行 `make test-go`；涉及存储与迁移路径时执行 `make test-tenancy`。

## 用户系统 SPI

接入步骤及旧接口适配方式见[接入用户系统](user-system.md)。`access.UserSystemProvider` 的契约如下。

```go
type UserSystemProvider interface {
	ResolveIdentity(ctx context.Context, creds AuthCredential) (*User, error)
	GetUser(ctx context.Context, subjectID string) (*User, error)
	ListUsers(ctx context.Context) ([]User, error)
}
```

`ResolveIdentity` 校验凭据，`ListUsers` 提供用户列表。权威目录模式下，每次受保护请求都通过 `GetUser` 复核 JWT 的稳定主体 ID 和平台角色，用户名可以变化。仅含用户名的旧令牌需要重新登录。停用账号可返回 `User.Disabled = true`，账号不存在或被停用也可返回 `access.ErrInvalidCredentials`。身份无效、主体 ID 不符或平台角色变化时返回 `401`。目录故障返回 `503`，恢复后下次请求重新查询，期间不会回退到本地账号。

配置租户存储时，成员关系、租户角色和租户状态仍由租户存储决定。`GET /api/v1/users/me` 根据有效成员关系返回租户列表，并遵守登录时绑定的租户范围。

`AuthCredential` 将识别字段分开存放：

```go
type AuthCredential struct {
	Type     string
	Username string
	Password string
	Token    string
}
```

本地 Provider 可实现 `AuthenticateInTenant(ctx, username, qualifier, password)`，在校验密码前，按租户选择账号。适配器为只读及支持账号管理的 Provider 保留这一可选方法和返回的租户 ID。

`CredentialTypePassword` 是内置 Provider 解析的类型。插件可以定义更多类型并从 `Token` 读取内容。不支持的类型必须以 `ErrInvalidCredentials` 报告。

登录时，凭据被拒绝应返回匹配 `access.ErrInvalidCredentials` 的错误，映射为 `401`。其他目录错误映射为 `503`。
