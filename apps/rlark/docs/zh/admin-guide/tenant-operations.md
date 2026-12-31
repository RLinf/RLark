# 租户生命周期运维

本页描述启用租户系统后，平台运维方需要观察、决策、执行与恢复的内容。数据模型、三身份矩阵、当前租户解析顺序与能力表见[用户、租户与工作负载命名空间](../developer-guide/tenancy.md)。

租户 MVP 模式要求在创建租户时创建首位管理员账号并填写初始密码。下文暂停、恢复、转让所有者和复用已有账号的 API 操作仅适用于完整 API 模式。参见 [Gateway 配置](../reference/configuration.md)。

## 前提条件

Gateway 启动时通过 `--application-db-config` 连接应用库，并初始化租户存储。控制面核心数据库使用独立配置。

| 观察到的状态 | 运维操作 |
| --- | --- |
| 托管 Gateway 在监听前退出 | 检查应用库配置、连接和迁移权限后重启 Gateway |
| 独立 Gateway 的租户写请求返回 501 `NOT_CONFIGURED` | 配置应用库并重启 Gateway 以启用租户管理 |
| 租户 API 正常响应 | 使用控制台管理数据库中的租户、成员和分配关系 |
| 已运行的 Gateway 的租户查询返回 503 `SERVICE_UNAVAILABLE`、`details.reason=store_unavailable` | 恢复应用库连接后重试原请求；Gateway 可在同一进程内恢复服务 |

从单租户部署升级时，先按[租户资源升级流程](upgrade.md)准备数据库、切换组件并核对原 `user` 账号的数据。配置方式见[部署指南的外部 PostgreSQL 章节](../deployment.md)，连接参数见[配置参考的 Gateway 应用库章节](../reference/configuration.md)。

## 创建租户

1. 用运营人员账号登录管理后台 `/admin`，打开「租户管理」，点击「创建租户」。填写租户名称，以英文字母开头，最多 31 位，只能使用英文字母、数字和下划线。
2. 填写首位租户管理员的成员名和初始密码。用户名格式与租户名称相同。表单会标明格式有误的字段，选填描述最多 200 字并显示字数。不同租户的首位管理员可以使用相同的成员名，每个账号都有独立的用户 ID 和密码。若提示租户名称已存在，请更换租户名称；只更改大小写仍会重名。
3. 把用户平台入口 `/` 和登录账号（例如 `AlexMorgan@RoboticsLab`）交给首位管理员。如果是新账号，通过私密渠道交付初始密码。管理员首次登录后即可从「用户 → 访问控制」添加本租户的其他成员。见[使用租户工作区和个人账号](../user-guide/tenant-accounts.md)。

![租户管理按名称筛选出 RoboticsLab，显示管理员和状态](../../images/ui/tenant/tenant-administration-zh.png)

![创建租户时填写首位管理员资料和初始密码](../../images/ui/tenant/tenant-create-zh.png)

租户默认按创建时间从新到旧排列，点击创建时间表头可切换排序。按名称搜索，点击首列租户 ID 或「详情」查看租户。ID 旁的按钮可复制该 ID。分配资源前，先核对首位管理员和成员列表。在「已分配的节点」中可按类型或集群筛选，检查分配结果。

![RoboticsLab 详情显示首位管理员、成员和当前尚未分配节点的状态](../../images/ui/tenant/tenant-detail-zh.png)

只有平台运维方可以创建租户。租户 ID 由服务端生成，格式为 `te-` 加 16 位小写十六进制字符；客户端提交的 `id` 或 `name` 一律拒绝，保留 ID `default` 不会被生成。

两种 API 模式下新建账号都要提供 `ownerUsername` 和 `initialPassword`。下面的 Bash 示例使用 `jq`，输入初始密码时不回显。先将 `GATEWAY` 设为 HTTPS 地址，将 `ADMIN_TOKEN` 设为运营账号令牌。

```bash
read -rs -p 'Initial password: ' initial_password
printf '\n'
printf '%s' "$initial_password" | jq -Rs '{
  displayName: "VisionLab",
  ownerUsername: "VisionAdmin",
  initialPassword: .
}' | curl -fsS "$GATEWAY/api/v1/tenants" \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -H 'Content-Type: application/json' --data-binary @-
unset initial_password
```

`ownerUsername` 为必填：租户与其首个 Owner 成员关系在同一个事务中创建，因此不会出现无人可管理的租户。`settings` 只接受已文档化的键，未知键以 400 `INVALID_ARGUMENT` 拒绝，而不是存下来却不生效。

仅完整 API 模式允许省略 `initialPassword` 来复用已有账号。此时请使用全局目录用户名。如果短名对应多个账号，接口会返回冲突。

用首位管理员账号登录，确认 `GET /api/v1/users/me` 列有对应的租户 ID 和预期能力。

## 授予与回收访问权

MVP 模式下使用[访问控制](../user-guide/tenant-accounts.md)。角色变更在下一次请求生效。若返回 `last_admin` 冲突，需先添加另一名有效管理员才能卸任。

以下示例仅用于完整 API 模式下的已有账号。`TENANT` 为租户 ID，`TOKEN` 为具备成员管理权限的令牌。移除前从成员列表读取 `MEMBER_ID` 和 `REVISION`。成员变更会使本地缓存失效，其他副本的缓存最长保留两秒。

```bash
# 授予
curl -sS -X POST "$GATEWAY/api/v1/tenants/$TENANT/members" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"username": "bob", "roles": ["Member"]}'

# 回收
curl -sS -X DELETE "$GATEWAY/api/v1/tenants/$TENANT/members/$MEMBER_ID" \
  -H "Authorization: Bearer $TOKEN" -H "If-Match: \"$REVISION\""
```

有两类拒绝属于预期行为，不应盲目重试：

- 409 `CONFLICT` 且 `details.reason` 为 `last_owner`——该写操作会让租户失去最后一个活跃 Owner。应先新增或提升另一个 Owner，或使用 `POST /api/v1/tenants/{id}/owner` 转移所有权。
- 409 `CONFLICT` 且无该 reason——`If-Match` 的 revision 已过期。应重新读取成员列表后再施加预期变更；不要去掉该请求头强行写入，否则会丢弃你尚未看到的并发修改。

Gateway 在服务端检查角色能力。

## 暂停与恢复租户

仅完整 API 模式提供暂停和恢复接口。暂停期间仍可读取。提交任务、打开 Worker 终端等原本已获授权的工作负载写入和执行请求会收到 403 `TENANT_SUSPENDED`。修改租户设置、添加成员等操作也受暂停限制。

如需停止所有变更，请另行协调账号和资源分配操作。成员仍可通过 `PATCH /api/v1/users/me` 修改本人用户名，平台运营人员仍可创建和释放资源使用绑定。账号规则、节点占用检查等原有约束仍然适用。

```bash
curl -sS -X POST "$GATEWAY/api/v1/tenants/$TENANT/suspend" \
  -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason": "quota review", "suspendPolicy": "LetRunningFinish"}'
```

Gateway 会记录 `suspendPolicy`。默认的 `LetRunningFinish` 允许运行中的工作继续。选择 `StopRunning` 会记录停止继续派生的意图；标准控制器没有装配租户门禁，已在运行的工作仍须单独检查和停止。

在 `reason` 中记录暂停原因，运维人员可在租户的 `statusReason` 中查看。

恢复只接受处于暂停状态的租户，且不带请求体：

```bash
curl -sS -X POST "$GATEWAY/api/v1/tenants/$TENANT/resume" -H "Authorization: Bearer $ADMIN_TOKEN"
```

当租户当前状态不被该流转接受时（例如恢复一个本就活跃的租户），两个接口都返回 409 `CONFLICT` 且 `details.reason` 为 `invalid_transition`。流转依据已存储状态而非调用方上次读到的状态校验，因此重复的暂停请求不会静默覆盖已暂停租户的原因。

目前没有租户删除接口。`Deleting` 与 `Deleted` 状态存在于模型中并会使租户对其成员不可用，但没有受支持的 API 驱动该流转；不要围绕删除设计退租流程。

## 把基础设施分配给租户

哪个租户可以使用某个 Domain、Node 或 Device 属于平台决策，因此只有平台运维方可以创建或释放使用绑定——租户 Owner 不能给自己的租户分配容量。

在后台**集群管理**中，可从集群详情的节点表或**节点管理**分配和回收节点。在**分配状态**列查看节点所属租户。点击列表头可筛选**已分配**或**未分配**，切换分配状态筛选会清空勾选并返回第一页。重置后两种分配状态都会显示。在行末**操作**列分配给有效租户或回收节点。勾选两个及以上节点，列表下方会出现批量操作栏。分配时核对符合条件的节点，按名称或 ID 搜索有效租户后确认分配。回收时核对每个节点与所属租户，再确认回收。执行结果逐项显示。关闭结果后，自动取消成功节点的勾选，失败或未参与本次操作的节点仍保持勾选。忙节点会保留绑定，清理负载后可重新回收。在节点详情的**概览**中，**分配状态**显示节点是否已分配。已分配节点展示所属租户名称和 ID，可点击**回收节点**。对可分配的空闲节点，可在同一处点击**分配节点**。

使用 API 时，将 `TENANT` 设为租户 ID。通过 `GET /api/v1/tenants/{id}/usage-bindings` 核对绑定。若回收时返回 `node_in_use` 冲突，还需检查是否有等待中的 Task 已预留节点。确认运行中的 Pod 和预留任务均已释放节点后重试。调度只读账号配置见[配置参考](../reference/configuration.md)。

```bash
curl -sS -X POST "$GATEWAY/api/v1/tenants/$TENANT/usage-bindings" \
  -H "Authorization: Bearer $ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{
        "resourceKind": "Node",
        "resourceName": "gpu-node-01",
        "bindingType": "exclusive",
        "allowedOperations": ["use", "schedule"]
      }'
```

可见性与可调度性是两项独立决策。绑定使资源对租户可见；只有同时授予 `schedule` 的绑定才允许租户把 Task 放到该资源上。若 Task 指向租户可见但不可调度的资源，会在**创建时**以 403 `FORBIDDEN` 拒绝并指明该资源，而不是先接纳再长期 Pending——让失败出现在运维方能处理的位置。

`bindingType` 为 `exclusive` 表示该资源独占给一个租户，`shared` 表示多个租户可共用。释放绑定使用 `DELETE /api/v1/tenants/{id}/usage-bindings/{bindingId}`；重复释放返回 404，含义是「该绑定已不存在」，而不是「释放失败」。应通过绑定列表确认，而不是重试删除。

业务资源不通过这种方式绑定。Workflow、Job、Task、Pod 已由其租户标签隔离，因此 `resourceKind` 只接受 `Domain`、`Node`、`Device`。

## 观察租户

概览和事件接口仅在完整 API 模式开放。两种模式均支持查询当前账号。

| 接口 | 用途 | 注意 |
|------|------|------|
| `GET /api/v1/tenants/{id}/overview` | 租户的聚合计数 | 来自 30 秒进程内缓存，属于看板数字而非结算数字 |
| `GET /api/v1/tenants/{id}/events` | 最新租户审计记录，`?limit=` 限制条数 | 审计记录，与 Kubernetes 资源事件和日志是不同角色 |
| `GET /api/v1/users/me` | 服务端视角下某用户的租户与有效能力 | 用户反馈「看不到租户」或「少了某操作」时的权威答案 |

## 故障排查

| 现象 | 检查 | 处理 |
|------|------|------|
| 所有租户请求返回 503 `SERVICE_UNAVAILABLE` | Gateway 到数据库的连通性 | 恢复数据库；Gateway 无需重启即可恢复，且绝不回退到内置租户 |
| 用户进入「无租户」页面 | 以该用户身份调用 `GET /api/v1/users/me` | 新增一个 Active 成员关系；403 `TENANT_REQUIRED` 表示该主体没有任何租户归属 |
| 用户反馈某租户「消失了」 | 以该用户身份调用 `GET /api/v1/tenants/{id}` | 404 的 `details.reason` 区分 `tenant_not_found`、`tenant_unavailable`、`not_a_member`；三者统一为 404 是有意设计，避免通过探测枚举租户 |
| 写操作被 403 `TENANT_SUSPENDED` 拒绝 | 租户的 `status` 与 `statusReason` | 若暂停原因已解决则恢复租户；读取保持可用属于预期 |
| 列表数量少于 `kubectl` 所见 | 调用方的当前租户 | 列表在服务端收窄且信封中的 `total` 与收窄结果一致；怀疑数据丢失前请先以平台运维方身份对比 |
| Job 被拒绝且指明某个租户可见的 Node | 该绑定的 `allowedOperations` | 为绑定补上 `schedule`，或改用租户可调度的资源 |

## 延伸阅读

- [用户、租户与工作负载命名空间](../developer-guide/tenancy.md)——数据模型、解析顺序、能力表
- [API 约定](../developer-guide/api-conventions.md)——租户作用域、错误信封、`If-Match`
- [生产控制面](control-plane.md)——控制面拓扑与数据库部署
- [运维与故障排查](operations.md)——平台级健康检查
