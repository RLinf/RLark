# API 约定

> **语言说明：** 本页为中文概要，[英文页](../../developer-guide/api-conventions.md)为权威来源。字段名、枚举值、错误码、分页参数和校验边界的精确定义以英文页为准，不要据本页实现代码。

本页帮助中文读者判断这一主题是否与自己相关：如果你要修改 API 类型、控制器的 status 写入、condition 语义、租户元数据或 Gateway 接口，就应当继续阅读英文页。

## 主题范围

英文页是 RLark 三个面——Kubernetes 兼容管理 API、REST Gateway、数据面 Agent——共享词汇与字段契约的权威参考。它描述**当前 `main` 上代码所保证的行为**：尚未实现的规则不属于这里，设计方向不是约定。

它与[项目设计原则](design-principles.md)互补而非替代：设计原则回答一条规则**为什么**存在，本主题回答一次改动必须遵守的**确切**名称、所有者和行为。

注册类型清单以 `api/rlark.io/v1alpha1/` 为准；注意 API group 是 `rlinf.io/v1alpha1`，尽管目录名为 `rlark.io`。

## 各节关键结论

**1. 术语** — 代码、API 字段、提交信息和文档中必须按同一含义使用这组术语，每个术语都附带明确的边界说明。

**2. 字段所有权** — 每个字段恰有一个写入者，写入者只 patch 自己拥有的字段，两个 reconciler 不会互相覆盖同一对象的 status。

- **2.1 角色** — `spec` 由客户端（Gateway/CLI/UI）或拥有它的父控制器写入；`status` 只由控制器和 Agent 写入；`status.conditions` 由负责该 condition 类型的控制器写入。
- **2.2 控制面 vs 数据面** — `Task` 是 status 所有权被拆分的资源，也是后续引入新拆分时应遵循的范式：数据面 cluster agent 拥有 `status.phase`、`status.message`、`status.observedNodes`；Runtime Provider 绝不自行 patch Task status。
- **2.3 确定性** — 相同输入必须产出逐字节相同的 status，否则比对永不相等、控制器每次 reconcile 都会写入。聚合字段必须对输入和结果排序。

**3. 身份** — Kubernetes 对象名即稳定业务身份，不存在第二个业务 ID 字段，也不应引入：并行标识符会让同一对象拥有两个权威句柄。

- **3.1 证明子对象归属** — 接管、修改或删除子对象/外部对象前，必须用最强可得证据（UID、owner reference、父名、模板身份、作用域元数据）证明归属；无法证明则什么都不做。由 name 派生的标签值一律记录 `sha256.` 前缀的摘要而非原样 name，原文在同一次写入中记入配套的 name 注解；注解 key 由标签 key 推导，只保留一个 `-name` 后缀，因此 `rlinf.io/job` 对应 `rlinf.io/job-name`，而本身已以 `-name` 结尾的 `rlark.io/task-name`、`rlark.io/local-pod-name` 对应同名注解，不会出现 `-name-name`。摘要不可逆，读取 name 只走注解、`OwnerReference` 等元数据。证明归属与写全检索元数据是两份独立契约：旧控制面写下的子对象可能归属证据完整但仍缺 UID 标签与 name 注解，因此控制器先证明归属，再在每次 reconcile 上收敛自己拥有的标签与注解，并逐 key 比对以保证已对齐的对象不产生多余写入。Web UI 按 UID 标签检索是「按实例身份检索」的选择，而不是因为浏览器算不出摘要；代价是只能命中已带 UID 标签的对象，不再被 reconcile 的父对象其子对象需按自身 name 或 namespace 列举。完整规则以[英文页](../../developer-guide/api-conventions.md)为准。
- **3.2 Finalizer** — finalizer 只声明某一个控制器自身的清理义务，控制器只检查和释放自己的那一个，义务完成即释放，不等待 finalizer 列表清空（否则会互相死锁）。
- **3.3 孤儿兜底** — 父驱动清理是主路径但并不完备（事件可能丢失、finalizer 可能被强制移除、旧控制器写入的子对象没有 `OwnerReference`），因此控制面对"父为集群级、子为命名空间级"的关系运行周期性清扫。
- **3.4 终态归档** — 终态资源由归档注册表从管理 API 中移除，把终态判定和 TTL 按 Kind 集中在一处，而不是每个 Kind 一个控制器。

**4. Phase 与 Condition**

- **4.1 Phase** — 单一、粗粒度、面向人的生命周期摘要；每个 phase 类型都是由 API Server 校验的封闭枚举。
- **4.2 Condition** — 承载 `Phase` 刻意省略的机器可读细节；所有 condition 类型集中声明在 `api/rlark.io/v1alpha1/` 的 API 类型旁，不得在实现包里临时定义。
- **4.3 ObservedGeneration** — 是**控制器契约，不是 API Server 保证**。它只表示"写入时该控制器已完成对这个 generation 的协调"。消费者必须把落后于 `metadata.generation` 的 status 视为陈旧，不得据此推断当前 spec。
- **4.4 Reason 基数** — reason 是**数据而非消息**，同一字符串会被用作 condition reason、Event reason 和指标标签值，取值集合必须有界；用对象名、节点名或错误串拼出的 reason 会让指标序列无限膨胀。

**5. 租户与创建者元数据** — 租户与创建者身份放在 `metadata` 而非 `spec`：租户用标签 `rlark.io/tenant-id`（缺失即逻辑上属于 `default`，以兼容租户元数据出现之前的对象），创建者用注解 `rlark.io/created-by`（稳定主体 ID），注解 `rlark.io/created-by-username` 保存创建时的用户名，可在无法获取当前名称时用于展示。用户名可能变更或被重新分配，授权依据稳定主体 ID。三者均由服务端按已认证身份写入并覆盖客户端提交的值；更新时从已存储对象重新对齐身份元数据，客户端无法通过改标签把对象搬到另一个租户。派生资源从父对象继承租户与创建者身份。

- **5.1 租户作用域** — 启用应用数据库时，Gateway 按当前租户的角色、资源归属和租户状态授权。暂停期间仍可读取，原本有权限的工作负载写入和执行请求返回 `403 TENANT_SUSPENDED`。平台管理员可跨租户读取工作负载记录；为目标租户管理存储声明等基础设施时需选择有效租户。工作负载写入能力 `workload.write` 和执行能力 `resource.execute` 仅授予相应租户角色。即使未配置应用数据库，平台管理员变更、执行租户工作负载仍返回 `403 FORBIDDEN`。Node 和 Domain 的列表与详情支持有效共享授权，快照查询也需要 `resource.read`。成员可在租户目录查看有 `tenant.read` 权限的所属租户。
  - MVP 模式的成员会话还受登录租户限制，请求头、路径或终端参数与之冲突时返回 404。详见[当前租户解析](tenancy.md)。
  - 更新成员时用 `If-Match` 携带上次读取的版本。遇到 409 时先重新读取成员。MVP 模式的 `last_admin` 保护最后一名有效管理员，完整 API 模式的 `last_owner` 保护最后一名有效 Owner。

**6. REST 契约** — Gateway REST API 是稳定业务视图，具有统一的错误结构、统一的分页结构和严格的查询参数校验。

- **6.1 错误** — 所有非 2xx 响应体结构一致，包含机器可读的 `code`、`message` 及可选 `details`。
- **6.2 分页** — 所有列表接口有界，`limit` 默认且上限为 500，单次请求无法触发无界扫描，响应总能检测出截断；数据库支撑的列表与另一类列表使用刻意不同的信封结构。
- **6.3 过滤与排序** — 非法查询参数以 400 `INVALID_QUERY_PARAMETER` 拒绝，并在 `details` 中指明参数和原因；**禁止**静默忽略无法解析的过滤条件。

**7. Schema 校验边界** — CRD schema 只封闭**结构性**语义（封闭枚举、列表语义、必填、类型、格式）；数量与大小配额属于产品策略，由 Gateway 或写入控制器在写路径上强制，不进 CRD schema。

**8. 兼容性闸门** — 生成产物是契约的一部分，CI 通过 `make verify-generated` 校验：它运行 `make generate`，当已提交的 CRD manifests、deepcopy、typed client、CRD 参考文档或 Helm chart 内的 CRD 副本与重新生成的结果不一致时失败，出现未跟踪的生成文件同样失败。

## 延伸阅读

- [英文权威页：API Conventions](../../developer-guide/api-conventions.md)
- [用户、租户与工作负载命名空间](tenancy.md)
- [项目设计原则](design-principles.md)
- [CRD 参考](../reference/crd.md)
- [Gateway API 参考](../api/reference.md)
