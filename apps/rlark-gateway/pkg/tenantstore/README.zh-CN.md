# 租户表结构存储

## 范围

本包负责初始化 Gateway 租户表、索引和内置数据。
它持久化 [`pkg/tenant`](../tenant/README.md) 声明的值类型；不定义业务域模型、不提供 HTTP，也从不读写
`jobs`、`tasks`、`workflows` 等核心资源表。

租户表位于 Gateway 扩展数据库，与 [`pkg/appdata`](../appdata) 持有的应用设置同库。它们由本包创建而非核心迁移，
这样核心数据面及其迁移历史不包含用户平台的关注点。

## 包内结构

| 文件 | 内容 |
| --- | --- |
| `schema.go` | 建表 DDL、索引语句、在 advisory lock 下执行它们的事务，以及默认租户和两个保留账号的初始数据。 |
| `models.go` | 与 DDL 对应的八个 `bun` 行模型。只用于读写映射，不含行为。 |
| `store.go` | 实现 `tenant.TenantStore`、`MembershipStore`、`PreferenceStore`、`UsageBindingStore` 的 `TenancyStore`，以及共用的转换与事件工具。 |
| `users.go` | 用户目录入口：`UserStore`、`CredentialStore`、`EventStore`、`OverviewStore`。 |
| `schema_test.go`、`store_test.go`、`users_test.go` | 由测试自启的一次性 PostgreSQL 容器上执行的端到端断言。 |

## 交互与契约

平台运营身份以保留账号 ID 或用户目录中的平台角色判定，不能作为成员写入目标。各租户的成员列表、Owner 查询、管理员配额和最后一名 Owner 校验都排除该身份，包括旧库中已有的成员行。

`Initialize(ctx, db)` 以空角色调用 `InitializeWithNodeReader(ctx, db, reader)`。指定角色时，每次启动都在同一事务中授予 `rlark_node_scheduling_v1` 的 SELECT 权限。授权失败会回滚初始化，停用角色需单独撤销权限。每个 Gateway 副本均可在启动时执行初始化。

任务准入通过一次查询从调度视图读取当前租户有调度权限的节点名，排除其他租户独占的同名节点。该查询不使用资源列表缓存，无分配时返回空集合。

- 在 `pg_advisory_xact_lock(72757461726779)` 上串行化——该 key 与应用设置锁不同，两个初始化器不会互相阻塞。
- 新库创建两个保留账号，只将普通账号作为 `Member` 加入默认租户。已有库幂等更新表结构并清理旧的 `(default, u-admin, User)` 成员关系，保留账号、凭据和审计记录。
- 所有 DDL 与初始数据在同一事务内执行，失败不会留下半建成的表结构。

`pkg/gateway` 在应用数据初始化器中调用 `InitializeWithNodeReader`，位置在应用设置表结构与历史数据导入成功之后、把租户存储交给路由之前。

- 连接池沿用 `pkg/appdata` 已打开的那个，通过 `Store.DB()` 取得，因此租户表与应用设置共用同一个池，也共用
  `Gateway.Run` 里的一次 `Close`。本包从不打开连接池、不读取运行时数据库配置、也不关闭连接。
- 配置了 `--application-db-migration-config` 时，DDL 改在该 owner 连接上执行，因为运行时角色可能没有 DDL 权限；
  两份配置必须指向同一个数据库，否则启动失败。
- 未配置迁移连接时 DDL 走运行时连接，此时运行角色需要拥有该 schema。

`directoryschema` 统一维护 `users` 和 `user_credentials` 表结构。独立部署在设置事务内调用 `CreateStandalone` 和 `Seed`，与租户初始化共用表定义和用户名索引。删除本地账号前须先移除其全部有效用户成员关系。新增成员时即使提供了成员名也要锁定本地用户行并复查状态。删除账号时持有同一行锁检查成员关系并删除凭据。所有权转移与成员移除各自执行角色校验并在事务内记录事件。

目录字段 `users.username` 全局唯一。本地成员使用 `tenant_memberships.username` 在租户内登录，该字段在同一租户内唯一。开通账号时优先使用所填名称作为目录名，若已占用则分配未被使用的 `account_<16 位十六进制数>`，成员名称保留用户输入。带租户后缀登录按活动成员关系解析，再按不可变的用户 ID 查询凭据。已有归属租户限制继续生效。旧会话和按短名执行的管理操作要求全局目录用户名。如果目录名和成员名命中多个主体，查询返回歧义错误。

升级先将历史用户名复制到本地成员关系，再处理重复的目录用户名。无归属限制的原账号优先保留目录名，否则按创建时间和 ID 选最早账号保留，其余使用空闲的 `account_<序号>`。用户 ID、密码和账号级 `username_changed_at` 冷却时间均保留。外部主体没有本地目录记录时，其成员关系没有本地密码登录名。同一租户内如存在名称冲突，初始化失败并回滚事务。

它产生的表结构是租户存储依赖的契约；修改列或索引属于表结构变更，不是重构。

`NewTenancyStore(db bun.IDB)` 是存储的构造函数，上面四组接口是它发布的契约。每个变更方法都在一个事务内执行，
`pkg/tenant` 的哨兵错误（`ErrNotFound`、`ErrConflict`、`ErrLastOwner`、`ErrInvalidTransition`、
`ErrInvalidArgument`）是调用方唯一需要分支处理的失败类别；驱动错误保留在错误链中。

存储层对写入提供以下保证。

- 更新租户时若指定预期 revision，会在行锁内比较版本，不匹配返回 `ErrConflict`。
- 重复创建成员关系返回 `ErrConflict` 并保留已有角色。更新与删除在事务内校验鉴权所用的成员 ID 和 revision，版本冲突返回 `ErrConflict`。移除或降级最后一名活跃所有者返回 `ErrLastOwner`。
- 租户 MVP 在租户行锁内重新校验操作者、目标成员版本及 1 至 5 名管理员的限制。仅本地有效用户账号的有效成员关系具备资格。解除最后一个有效内部所有者的管理员角色时，按成员创建时间、ID 选取最早的其余有效管理员接任。两份角色、版本及审计事件原子提交，返回所有受影响账号供缓存失效。重复提交相同角色不会产生副作用。各 Gateway 副本处理 MVP 鉴权和本人资料请求时读取当前成员关系。
- 新建节点独占绑定、释放节点绑定时，事务持有 `hashtext('rlark.node-scheduling.v1')` 排他锁直至提交。启用分配查询的 Job 调度从读取授权到创建 Task 期间持有对应的共享锁。新独占分配等待正在使用旧授权的调度结束，后续调度读取已提交的分配。
- 所有权转移在租户行锁内执行。新所有者的提升和其他所有者的降级在同一事务提交后生效。
- 暂停策略、原因、状态转换和审计事件一起提交。转换被拒绝时，原租户状态、revision 和审计记录均保留。

`TenantOverview` 从本数据库读取成员统计和最近的审计事件。Gateway 注入 `WorkloadCounter` 从管理 API 统计 Job 和 Workflow；未注入或计数失败时，概览不可用。仅缓存成功的统计结果。

部分索引把原本需要读-检查-写的不变量交给 PostgreSQL 强制：

- `idx_memberships_owner` 支撑最后所有者保护：每次成员变更都要统计活跃 `TenantOwner`，属于热路径。
- `idx_usage_bindings_exclusive` 保证同一资源至多一个独占绑定。
- `idx_memberships_tenant_subject` 与 `idx_usage_bindings_resource_tenant` 使 `(tenant, subject)` 和
  `(resource, tenant)` 唯一。

## 关键机制

**DDL 手写而非由模型生成。** 语句是纯文本 `CREATE TABLE IF NOT EXISTS`，本包创建的表结构与审阅者读到的文本
完全一致；没有 ORM 模型遮蔽它，也没有生成的迁移可能与之漂移。列类型与业务域依赖的 PostgreSQL 类型一致
（角色与操作列表用 `VARCHAR[]`，设置与事件载荷用 `jsonb`，事件标识用 `BIGSERIAL`）。

**顺序是显式的。** 租户表先建，随后建立带 `tenants(id)` 外键的表，因此从租户到成员与配额的
`ON DELETE CASCADE` 有效。`tenant_events` 与 `resource_usage_bindings` 有意不带外键，使审计记录与绑定历史
在存储层处理租户删除后依然保留。

**模型与 DDL 分离。** `models.go` 只描述列到字段的映射，SQL 仍集中在 `schema.go`；行模型不携带任何约束逻辑，
表结构的权威来源始终是 DDL 文本。

## 设计取舍

本包拥有 SQL，域包拥有类型：`schema.go` 从 `pkg/tenant` 导入标识符、保留用户 ID、角色名与状态字符串，
`pkg/tenant` 从不导入本包。这让业务域无需数据库即可测试，也让所有 SQL 字面量集中在一个文件里。

Gateway 初始化自己的表结构。`tenant_data_migrations` 记录已完成的一次性数据导入。历史节点授权在同一事务内占用迁移键，以默认租户创建时间为边界读取节点清单，并仅为无任何绑定的节点写入授权。事务持有调度协议的排他 advisory lock 与绑定表写锁，与其他副本上进行中的分配协调。导入失败会回滚迁移键，下次启动可以重试。导入提交后会跳过清单读取，空清单也只处理一次。

工作负载计数通过接口注入而非跨库查询。租户扩展不拥有核心资源表，若在本包内直接读 `jobs`/`workflows`，
既越过所有权边界，也把两个数据库放进同一个隐式事务假设；由装配处提供计数更符合扩展契约。

## 失败与恢复

`Initialize` 返回带步骤名的包装错误（`create tenancy schema`、`create tenancy index`、`seed ...`）。由于全部
在同一事务内执行，部分失败会回滚，下次启动从干净状态重试。

取消会被尊重：事务使用调用方 context，回滚时若事务已结束（`sql.ErrTxDone`）不会作为第二个错误上报。

存储层的读写错误保留在错误链中，调用方用 `errors.Is` 判断哨兵错误；乐观锁与最后所有者冲突在事务回滚后
不会留下部分写入，重试即可重新读取最新 revision。

## 依赖方向

本包导入 `database/sql`、标准库、`bun` 与 `pgdriver`（测试连接与存储驱动），以及 `pkg/tenant`。它不导入
Gateway 路由或 handler，`apps/rlark` 中也没有任何代码导入它，因此依赖严格从 Gateway 模块指向核心模块。

## 新增或修改实现

新列应同时出现在对应的 `CREATE TABLE` 语句、`models.go` 的行模型和租户存储的扫描目标中。PostgreSQL 能强制
的新不变量应写入 `indexStatements()`，并在 `schema_test.go` 中有一个证明违规行被拒绝的测试；表结构无法表达
的校验属于存储层。

在 `apps/rlark-gateway` 下运行 `make -C apps/rlark-gateway test-tenancy`（需要 Docker），或
`go test ./pkg/tenantstore/... -count=1`。保持本页与 `README.md` 一致。
