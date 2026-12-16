# API 参考

## Domain 凭据策略条件

Domain `status.conditions` 的 `CredentialPolicyReady` 表示最近一次 peer 策略维护结果，
不表示网络连通，也不表示已有会话立即失效。`True` / `PolicyApplied` 表示本轮维护完成，
包括必要的换证及过期 peer 清理。禁用 peer 保留已封禁凭据是正常策略结果，不证明凭据可用。

`False` 加策略配置原因表示需要修正输入；`False` / `PolicyReconcileFailed` 表示策略读取、签发、
凭据校验或 peer 写入/清理失败。一轮失败时部分 peer 可能已收到新策略，因此该条件不代表发布全成功或全失败。
仅配置错误定期复查，临时或混合故障按错误退避重试；维护成功后恢复 `True`。

`False` / `PodIdentityConflict` 表示多份可路由 Pod 上报声明同一本地身份。
分配与路由保持不变，仍尝试维护已有 peer 的策略和凭据；若维护也失败，条件优先显示身份冲突，
控制器错误保留两种失败。条件记录当前 generation；冲突解除且维护完成后恢复 `True`。
身份冲突按错误退避重试。

消费者须将此条件自己的 `observedGeneration` 与 Domain `metadata.generation` 比较判断过期，
不能用顶层 `status.observedGeneration` 或 `Validated` 替代；`Validated` 独立表示 CIDR 校验。
排查与恢复见[运维指南](../admin-guide/operations.md)。

## Server Domain 凭据策略接口

Server 的管理员专用 `POST /api/core/v1/certificates/domain-policy` 接收 `domainID` 和 `clusterID`，
成功返回 `publicKeys`、`deniedKeys`、`disabled`。这是 Server 接口，不是 Gateway 路由。
请求无效返回 `400`，非管理员返回 `403`。配置错误返回 `422`，响应为
`{"error":"Domain credential policy configuration requires correction","reason":"..."}`。
固定原因包括 `InvalidCA`、`CAConflict`、`InvalidFingerprint`、`ClusterAmbiguous`、`ClusterUnresolved`、
`PeerOwnershipUnproven`、`InvalidPeerCredential`、`DomainUnavailable`。
后端/API 故障返回 `503`，响应为 `{"error":"Domain credential policy unavailable","reason":"PolicyUnavailable"}`。
响应不包含内部错误字符串或密钥材料。恢复操作见[运维指南](../admin-guide/operations.md)。

Gateway HTTP API 的权威契约是 OpenAPI 文档 [`swagger.yaml`](../../api/swagger.yaml)。本页是该文档的分组导览：说明每个资源组的职责边界，指向权威 schema，并保留 OpenAPI 无法表达的契约。可运行请求参见 [API 调用样例](examples.md)；管理 API 提供的 CRD 字段 schema 参见生成的 [CRD API 参考](../reference/crd.md)。

## 为什么以 swagger.yaml 为准

Gateway 的 OpenAPI 一致性检查双向校验文档操作与已注册路由。未文档化路由只能来自只减不增的豁免基线，已失效豁免会导致检查失败。Schema 引用与错误码枚举也会被校验。实现与验证流程见 [Gateway 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/README.md)。

该基线并不为空。下表中标注 **OpenAPI** 的分组，其参数、请求体、响应和错误码均已按 Router 校验；标注 **豁免** 的分组未被该文档描述，支持的契约记录在本页，实现细节见 [Gateway 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/README.md)。

## 认证与授权

除 `POST /api/v1/auth/login` 和 `/metrics` 外，Gateway 路由均要求在 `Authorization: Bearer <token>` 请求头中携带登录返回的 JWT。token 默认 8 小时过期，可通过 `--jwt-token-ttl` 配置。缺失或无效 token 返回 `401`；已认证 `user` 调用仅管理员接口返回 `403`。

仅管理员操作包括 Node 和 Domain 变更、Node 与 Cluster 生命周期动作、数据面节点管理、升级任务，以及全部证书、镜像仓库、Addon 接口、系统配置更新和 StorageClass provider/变更接口。系统配置读取及全部 SSH 密钥操作允许任一已认证角色访问。

授权同时按角色与租户作用域执行。Workflow、Job、Task、Pod 路由被限定在调用方所属的租户内：作用域之外的 `?tenant=` 过滤或创建请求体返回 `403`，归属其他租户的具名对象返回 `404`，以免确认该名称存在。`admin` 调用方不受限制。其余资源（包括 SSH 密钥）仍只按角色授权，尚未按具体用户隔离。完整模型见[租户作用域强制](../developer-guide/api-conventions.md)。

路径参数用 `{name}` 表示；Router 源码中的 Gin 等价写法为 `:name`。Namespaced CRD 路由需要 `namespace` query 参数。

## 资源分组

| 分组 | 职责 | 契约 |
|------|------|------|
| Job | Job 增删改查、启动、日志查询与日志标签取值。`/jobs/tags` 属豁免。 | **OpenAPI** |
| Task | Task 增删改查。TensorBoard 反向代理属豁免。 | **OpenAPI** |
| Node | Node 增删改查，以及 `drain`、`undrain`、`uncordon`、`recover`、`patch-annotations`。`patch-labels` 属豁免。 | **OpenAPI** |
| Cluster | 集群概览，以及 `cordon`、`uncordon`、`drain`、`undrain`、`delist`、`delete`、`restore`。 | **OpenAPI** |
| 数据面节点 | 仅管理员可见的数据面 Kubernetes 节点清单（含未纳管节点）及单节点 `manage`/`unmanage`。 | **OpenAPI** |
| 升级任务 | 仅管理员可用的 UpgradeJob 列表、创建、读取与删除。 | **OpenAPI** |
| 镜像 | `/api/v1/images` 镜像目录列表。 | **OpenAPI** |
| Gateway 可观测性 | `GET /metrics` 以 Prometheus 文本格式暴露指标，由 metrics 监听器提供，而非 `RegisterRoutes`。 | **OpenAPI** |
| Workflow、Pod、Domain | 请求与响应形态沿用资源 Kubernetes 表示的 CRD 路由。Pod 另有 `events` 与 WebSocket `terminal`。 | **豁免** |
| 认证与身份 | `POST /api/v1/auth/login`，以及控制台用于解析调用方身份的只读 `/api/v1/users`、`/api/v1/tenants` 路由。 | **豁免** |
| SSH 密钥 | `GET`、`POST /api/v1/ssh-user-keys` 和 `DELETE /api/v1/ssh-user-keys/{id}`，任一已认证角色均可调用。 | **豁免** |
| 证书 | 仅管理员可用的 Agent 证书列表、读取与签发。 | **豁免** |
| 镜像仓库与系统配置 | 镜像仓库凭证记录，以及 `ssh`、`log`、`deployment` 配置分类。详见下文。 | **豁免** |
| 存储 | StorageClass 声明、提供商目录与存储桶文件操作。详见下文。 | **豁免** |
| Addon | `/api/v1/addons`、`/api/v1/installed-addons` 和 `/api/v1/clusters/{cluster_id}/addons` 下的 Addon 目录读取与按集群安装。 | **豁免** |
| API 参考元数据 | `GET /api/v1/api-reference` 返回本地化分类名称、接口方法与路径、描述及响应示例。Web UI 以此为数据源，不再单独维护接口列表。 | **豁免** |

## OpenAPI schema 之外的契约

以下行为对各分组通用，且无法表达为 OpenAPI 的操作或 schema：

- 创建 Job 时，Gateway 会将请求中的 `metadata.name` 保存为展示名，并在响应的 `metadata.name` 中返回系统生成的 `jo-<16 位十六进制字符>` 资源 ID。后续 Job API 请求应使用该返回 ID。
- Gateway Router 未暴露 CRD status 子资源路由；状态随普通资源响应返回。
- 证书吊销要求核心 PostgreSQL，契约见下文的安全接口说明。
- `GET /api/v1/rlinf.io/v1alpha1/pods/{name}/terminal` 是 WebSocket 升级请求，而非 JSON 接口。
- `/api/v1/rlinf.io/v1alpha1/tasks/{name}/tensorboard/{path}` 是指向 TensorBoard sidecar 的透明反向代理，接受所有 HTTP 方法。
- `patch-labels` 和 `patch-annotations` 经 Server 代理直接转发到数据面 Kubernetes Node，均不变更管理面 CR。注解请求及响应契约见 [`swagger.yaml`](../../api/swagger.yaml)。

## 集群管理

摘要字段与语义由 [`swagger.yaml`](../../api/swagger.yaml) 的 `ClusterInfo` 定义，管理资源
字段由 [CRD 参考](../reference/crd.md) 定义。Server 在登记写入前及后续认证
HTTP 请求中校验管理形态兼容性。NodeOnly 即使被直接 API 写成 Phase Online
也不能放置业务或排空／恢复。Gateway 证书流程签发统一 Kubernetes Agent 凭据，
不是 NodeOnly 凭据；限定范围的 Server 签发步骤见
[节点服务接入](../admin-guide/node-service-access.md)。

Gateway 拒绝已登记服务节点的身份／运行时变更及不支持的业务操作。直接管理
API 写入不能授予证书绑定授权或执行能力。单次编辑 relay 不是持久意图，写入边界见下文。机制见
[标签调谐包](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/node/README.md)。

## Node 元数据写入边界

### 有效描述与放置

城市／地区按**键是否存在**依次读取管理 annotations、管理旧 labels、观察 labels。
GPU／设备型号先按同一顺序读取专用键，再回退通用 `rlark.io/model`。
空字符串停止回退；删除 annotation 恢复旧值读取。后端标签／注解展示仍只读 Status。
这些有效描述规则用于 Gateway 汇总和 Job 匹配；控制台分组限制见
[集群与节点](../user-guide/clusters-nodes.md)。

| 管理 annotation 键 | 值 |
| --- | --- |
| `rlark.io/city`、`rlark.io/region` | 文本描述 |
| `rlark.io/gpu-model`、`rlark.io/device-model` | 专用硬件型号描述 |
| `rlark.io/node-category-cloud`、`rlark.io/node-category-edge`、`rlark.io/node-category-robot` | `true` 或 `false` |
| `rlark.io/model` | 旧通用型号回退；新配置使用专用键 |
| `rlark.io/node-category` | 旧逗号分隔的 `cloud`、`edge`、`robot` 值；新配置使用布尔键 |

管理 annotations 中任一规范 cloud／edge／robot 布尔键存在，就采用整组布尔键：
`true` 选中，`false` 不选，缺少的成员不选。否则使用第一个包含分类键的 map
（annotations、labels、观察 labels）；旧枚举与布尔形式仅在该 map 内合并。
非法值会报告，不改用其他来源。通过 API 保存完整分类选择时，一次写全三个布尔
annotations；Gateway 只校验提交值，不自动补齐缺少的成员。
旧值 `other` 不是此解析器支持的分类；未改变的历史值可以继续保留，但分类解析
会报告非法输入。

Job 放置仅对登记的描述采用这些兼容规则；其他键只匹配观察到的原生 labels，
不读取任意 annotations 或 Spec 期望。逗号候选去除首尾空白、去重，同键 OR、跨键 AND。
多值集合中空项非法，缺少的键不匹配 `""`。Pod 原生 selector 和 required affinity 保持原生语义。

Job 控制器通过 required affinity 的 `metadata.name` 把生成的 Pod 模板限制到匹配的原生
Node 名，并与每个原有 affinity 分支取 AND。名字不是 hostname 值，也不是 UID 隔离条件。
直接创建的 Task 必须使用原生放置；未解析的管理描述会被 Agent 编译拒绝。
描述／健康变化不重写运行中 Task 的已解析放置；Pending 派发及显式 restart／resume
重新选择候选。没有候选会阻止派发，不移除限制。污点、容量和 Pod 间 affinity 仍由
Kubernetes 调度器决定；原生 Node 同名重建需要新发现，仅靠名字 affinity 无法隔离实例。

### 写入与纳管

Node 保持现有 metadata、Spec 期望和 Status 观察的标签／注解 map。Kubernetes
自动发现只将底层值写入观察 map，管理 labels 中仅维护 `rlark.io/enabled` 查询
投影和来自配置的 `rlark.io/agent-type` 索引。不复制底层 tenant、cluster 或描述
键到管理 metadata；归属不明确的历史管理值保留。

Gateway 的 Node 创建、更新和 merge patch 遵守以下规则：

- 认证后的创建流程设置 `rlark.io/tenant-id` 和 `rlark.io/created-by`，普通资源
  创建不能初始化其他系统 metadata。
- 普通编辑不能修改或删除保留域 metadata 键及 `skip-sync`，替换整张 map 也
  不能绕过检查。未改变的历史值可以保留。
- 管理 annotations 允许 city、region、GPU／设备型号、旧 model 和现有分类键。
  新布尔分类值只接受 `true`／`false`，枚举只接受支持的分类。这些编辑不配置后端。
- 调用者提交的非空 Node UID／resourceVersion 必须与当前对象一致；过时值返回
  HTTP 409，不会被新版本替换。Gateway 将 merge patch 绑定到已校验的 UID／版本。
  未提交条件的调用者，不能防止 Gateway 本次读取之前发生的修改。
- 创建不能提交控制器 Status，普通 Node 写入也不能修改它。直接管理 API 仍需
  单独配置授权／admission；Gateway 校验不是该 API 的安全边界。

`patch-annotations` 的请求、限制、校验和响应以 [`swagger.yaml`](../../api/swagger.yaml) 为准。
豁免的 `patch-labels` 接口为
`PATCH /api/v1/rlinf.io/v1alpha1/nodes/{name}/patch-labels?namespace=<ns>`，
请求仅包含非空 `labels` map，值为字符串或 null 删除标记。成功返回 `success`、
`agentId`、`nodeName`，不是更新后的管理 Node。它单次修改原生 labels，不写 Spec，
受以下限制：

- 设置和 null 删除都检查保留域（`rlark.io`、`kubernetes.io`、`k8s.io` 及子域）、
  键格式、非字符串值及 `skip-sync`，非法输入返回 HTTP 400。一个禁止项会拒绝
  整个请求，不会跳过该项后报告成功。
- 当前 Spec 或合法底层 ownership 记录中的键返回 HTTP 409，包括已从 Spec 移除
  但尚未释放的键。损坏、不完整或属于其他实例的记录也阻止 relay，不自动删除。
- 所属 Cluster 是 `spec.agentNamespace` 等于管理 Node namespace 的唯一对象，
  不是与 namespace 同名的 Cluster。租户、管理形态及删除／下架状态必须允许编辑。
- 缺少底层 UID 观察或 UID 不一致时返回 HTTP 409。Gateway 读取底层 Node，复查
  管理状态和范围，再发送带底层 UID／resourceVersion 的 patch。底层 patch 错误
  返回调用者。这不构成两个 API 的原子事务：最后检查后仍可能出现新的管理期望，
  不确定是否成功的底层写入需要重新读取确认。

前端标签编辑器保留这个单次编辑路径。当前前端不提供 Spec 标签／注解编辑及
应用反馈控件。

## Node annotations

注解字段、校验预算和应用反馈的权威定义位于 [`swagger.yaml`](../../api/swagger.yaml)
的 `NodeSpec`、`NodeStatus`、`NodeAnnotationsStatus` 和
[CRD 参考](../reference/crd.md)。控制面 `metadata.annotations` 与底层期望、
观察相互独立。Kubernetes 自动发现首次登记和后续更新都不会将底层 annotations
导入该 metadata。归属不明确的历史元数据保留，不自动接管或删除。
`patch-annotations` 执行一次性原生编辑，持续维护使用 Spec。见[注解操作流程](../admin-guide/nodes.md)。

注解反馈区分非法期望输入、持久 ownership 冲突与后端失败。分类由
[`swagger.yaml`](../../api/swagger.yaml) 的 `NodeAnnotationsStatus.reason` 描述定义；
非法输入应修正 Spec，而不是接管后端 ownership。

## 镜像仓库与系统配置

### 快照与恢复服务

这些显式启用的接口处于预览阶段。保存的 `object` 是用于兼容和诊断的类型化资源观测，不是稳定业务对象 API
或数据库行契约。

`--core-archive` 启用核心快照读取。Gateway 的旧非空 `--db-config` 也选择该服务，不再打开或读取数据库文件。
核心不可用返回 `503`，不回退活动状态。原列表/详情接口适配 `latest` 快照。
`POST /api/v1/snapshots/query` 接收 `kind`、`view`（`latest` 或 `instances`）及 `filters`：
`limit` 1–500、非负 `offset`，可选 `namespace`、`fields`、`labels`、`tags`、`order`。
字段条目为 `path/op/value`，标签为 `key/op/value`，业务标签为 `key/value`。
字段仅支持 `status.phase`、`metadata.name`、`metadata.uid`、`spec.domain`，运算符为 `=`/`!=`。
排序支持 `name`、`namespace`、`created_at`、`uid`、`status.phase` 及 `asc`/`desc`。
标签支持 `=`/`!=`/`in`；Job 业务标签同键 OR、不同键 AND。不支持的字段/排序返回 `400`。
计数和单页共享一致读取，不同页之间仍可能变化。每项返回 `ref`（kind/namespace/name/uid）、`tenant`、
`revision` 及已保存的 `object`。快照不是活动状态，实例历史仅保留每个 UID 最后保存的状态，不是完整变化流水。

归档 Job 启动根据最新保存状态同步创建同名 Job，以 `200` 直接返回创建结果。范围由服务端推导。
具有父资源归属的 Job 和含不支持期望字段的快照被拒绝，不认领或覆盖已有目标。创建失败直接返回，
没有恢复操作持久化、状态查询或后台重试。响应不确定时，重试前先检查活动 Job。创建成功不表示工作负载运行。
保存的 Task 管理侧放置选择器须满足本页节点选择器契约。对于管理侧选择器非空的 Task，恢复检查源租户下当前 Node、
唯一的 Cluster 命名空间归属、Cluster 工作负载可用性、Node 调度条件、运行时／设备能力及原生 Pod 放置约束。
没有合格候选节点时返回 `409` 且不创建 Job；管理 API 读取失败返回 `503`。没有管理侧选择器的 Task 保持控制器阶段放置。
前置检查不是容量预留，也不保证后续调度成功。恢复保留原生 Pod 放置约束，最终候选节点由 Job 控制器解析。
内部元数据（包括保留域的子域及 `skip-sync`）不重放；用户自定义元数据及 display-name/job-type 字段保留。

`POST /jobs/{name}/start` 恢复活动 Job 的运行或同步重建归档 Job，均返回 `200`。
Server 核心接口要求已验证 admin 客户端证书，仅信任该调用方委托的租户范围。
Job 标签发现合并授权租户范围内的值，不按租户分组，结果没有分页。匹配集合较大时查询开销可能较高，
列表分页不限制标签聚合计算。限制及设计建议见下方实现契约。
实现见[包契约](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/archive/README.md)。

启用 `--core-security` 后，SSH 公钥响应含稳定 `id`（`sk-...`），删除使用该 ID 加 `user`。
核心数据库路径不接受数字索引；Secret 路径保留索引契约。
Gateway 保留原已认证角色检查，以自己的 admin mTLS 身份转发；未实现个人归属隔离。
核心存储不可用返回 `503`，不回退 Secret。Gateway 的 `POST /api/v1/certificates/revoke` 将
`cert_type`（`x509` 或 `ssh`）、`serial_number`、可选 `subject_key_id` 和 `reason` 转为核心显式匹配模式。
持久化吊销成功返回 `{"ok":true}`，未配置存储返回 `503`，无效输入返回 `400`。
省略或留空 `subject_key_id` 时，吊销指定类型/序列号的所有主题密钥；非空值只吊销匹配主题。
重复提交同一吊销记录保留第一次写入的原因及时间。

### Server 核心资源接口

这些预览接口描述保存的资源，不是另一套活动管理 API。不注册旧 `/api/archive/v1/*`、
`/api/security/ssh-user-keys`、`/api/sign` 或 `/api/revoke` 路由。

| 方法 | 路径 |
| --- | --- |
| GET | `/api/core/v1/snapshots/jobs` |
| GET | `/api/core/v1/snapshots/jobs/resources/{name}/latest` |
| GET | `/api/core/v1/snapshots/jobs/resources/{name}/instances` |
| GET | `/api/core/v1/snapshots/jobs/resources/{name}/instances/{uid}` |
| GET | `/api/core/v1/snapshots/jobs/tag-values` |
| POST | `/api/core/v1/snapshots/jobs/resources/{name}/restore` |
| GET | `/api/core/v1/snapshots/workflows` |
| GET | `/api/core/v1/snapshots/workflows/resources/{name}/latest` |
| GET | `/api/core/v1/snapshots/workflows/resources/{name}/instances` |
| GET | `/api/core/v1/snapshots/workflows/resources/{name}/instances/{uid}` |
| GET | `/api/core/v1/snapshots/tasks` |
| GET | `/api/core/v1/snapshots/nodes` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/tasks` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/tasks/resources/{name}/latest` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/tasks/resources/{name}/instances` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/tasks/resources/{name}/instances/{uid}` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/nodes` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/nodes/resources/{name}/latest` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/nodes/resources/{name}/instances` |
| GET | `/api/core/v1/snapshots/namespaces/{namespace}/nodes/resources/{name}/instances/{uid}` |
| GET, POST | `/api/core/v1/ssh-public-keys` |
| GET, DELETE | `/api/core/v1/ssh-public-keys/{id}` |
| POST | `/api/core/v1/certificates/issue` |
| POST | `/api/core/v1/certificates/revocations` |

快照集合接受 `view=latest|instances`（默认 latest）、`limit`（默认 100、最大 500）、`offset`、
`name`、`uid` 及 JSON 编码的 `fields`、`labels`、`tags`。可重复 `order` 支持 `name`、`namespace`、
`uid`、`status.phase`、`savedAt`、`resourceCreatedAt`，可带 asc/desc。`savedAt` 使用既有持久化时间，
不是资源创建时间或事件时间线；`resourceCreatedAt` 使用保存资源的创建时间。`spec.domain` 仅对 Job／Node
开放，tags 过滤仅对 Job 开放；其他字段及操作符规则同上方快照查询契约。
带 Namespace 的路径固定资源位置，冲突的 namespace 查询被拒绝。全范围 Task／Node 集合支持 Namespace
过滤，同名匹配全部返回，不擅自选取。具名实例集合固定 instances 视图与名称。精确快照 GET
仅接受 JSON 编码的 `scope`，集合也接受该特权委托参数；Namespace 不定义 Tenant 身份。
响应中的 `object` 是诊断用保存 Kubernetes 载荷；`resource` 提供标签、phase、资源创建时间及适用的 Domain。
两者都不是活动状态。

恢复 POST 接受 scope，根据路径中的 Job 名称读取最新保存状态并创建目标，以 `200` 直接返回 Job。
目标已存在返回 `409`。仅支持 Job 恢复。

SSH 列表接受 subject、limit、offset，返回分页。创建请求为
`{"subject":{"kind":"ssh-user","name":"alice"},"publicKey":"ssh-ed25519 ...","notes":"..."}`。
主体是既有 RLark SSH 身份，不推断为 Gateway 用户或 Tenant。响应含稳定 ID、主体、规范公钥、算法、
SHA-256 指纹、创建时间及备注，不含旧索引。创建返回 201；按稳定 ID 删除返回 204；不存在返回 404。

证书同步签发接受 profile：admin／peer 不带载荷；agent 使用 agent.clusterID；node-service 使用
node.clusterID、node.nodeID、node.runtime 和可选 node.tenantID；domain 使用 domain.clusterID／domainID；
ssh-guest 使用 sshGuest.subject／keyID。只允许对应 profile 的载荷。响应含 type、serialNumber、subjectKeyID、
certificatePEM、privateKeyPEM。Server 生成密钥并直接返回，不提供签发查询、证书目录、CSR 签发或签发持久化；
重试可能生成另一张证书。

签发 Agent 证书时，`agent.clusterID` 只允许 1–57 个小写字母、数字或连字符，首尾必须为字母或数字。
不接受点、下划线、大写或空白；长度限制为派生的 `rlark-<ID>` Namespace 预留六个字符。
该值是集群身份，不是展示名称，后端不会自动去除空白或转小写。非法 Agent 签发输入在签名前返回 `400`，
Gateway 的 Agent 证书入口也遵循该规则。管理表单在去除输入首尾空白后，对统一 Agent 和 NodeOnly 创建
执行同一校验。已有凭据解码和 Agent 注册不执行此创建时格式校验；Node、Domain 证书遵循各自的校验契约。

撤销接受 certificate（type、十进制 serialNumber）、subjectMatch（mode=exact|any，
只有 exact 要求非空 subjectKeyID）及可选 reason。复用既有撤销表，不提供签发记录、撤销查询或取消撤销。

系统设置使用 Gateway 启动配置选择的应用存储。数据库模式下，设置或默认登录的依赖不可用时返回
`503` 和 `UPSTREAM_UNAVAILABLE`，不回退到旧 Secret；密码错误返回 `401`。并发设置写入会重新读取
当前版本并合并，保留未提供的分类及脱敏凭证；冲突重试耗尽返回 `409` 和 `RESOURCE_CONFLICT`。
日志后端请求无法加载日志配置时也返回 `503`。配置及迁移步骤分别见[配置参考](../reference/configuration.md)
和[升级指南](../admin-guide/upgrade.md)。

系统配置分为 `ssh` 和 `log` 两类。`ssh.jumpHost` 必须是不含协议、用户、路径和端口的主机名或 IP；设置 `ssh.jumpPort` 时，其值必须为 1 到 65535 之间的整数。将 `log.backend` 设置为 `none` 可关闭历史日志查询，设置为 `sls` 时必须提供完整的 SLS 连接参数。响应中的 SLS 敏感凭据显示为 `****`，将该占位符原样提交表示保留已存储值。`PUT` 成功后返回最终生效且已掩码的配置。

可选的 `deployment` 分类沿用 `rlarkadm` `DeployConfig` 中与数据面 Agent 相关的子集，用于控制签发数据面 Agent 集群后展示的部署 YAML 默认值。仅接受 `controlPlaneAddress`、`sshAddress`、`insecureSkipTlsVerify`，以及 Kubernetes 下的 `kubeconfig`、`agentImage`、`image`、`imagePullPolicy`、`imagePullSecrets`、`containerdSocket` 和 `sidecarContainers`。控制面组件、数据库、证书、Docker 和 Raw 部署字段会被拒绝。`controlPlaneAddress` 为空时使用签发接口返回的 Server 地址；镜像拉取策略可为 `Always`、`IfNotPresent` 或 `Never`。

镜像仓库凭证使用不可变的 `ir-<16 位小写十六进制字符>` ID；展示 `name` 可以重复或修改。创建请求必须包含 `name`、`registry`、`username`、`password` 和 `clusterSelection`：

```json
{"name":"生产 Harbor","registry":"harbor.example.com","username":"robot","password":"secret","clusterSelection":{"mode":"Selected","clusters":["cluster-a"]}}
```

`clusterSelection.mode` 可为 `None`（仅保存）、`Selected`（一个或多个逻辑集群名）或 `All`（当前及未来集群）。`None` 和 `All` 模式下 `clusters` 必须为空。响应不返回密码，但会返回 `id`。`POST` 返回 `201 Created`。执行 `PUT` 时，省略 `password` 表示保留原密码，显式空密码非法。`DELETE` 返回 `202 Accepted`，因为 Replication 和 Delivery 会异步删除已分发的 Secret。

## 存储

StorageClass 接口管理控制面声明。Replication 和 Delivery 控制器会将生成的 rclone CSI 资源异步分发到已配置的目标集群；列表返回的是已管理声明，而非实时查询 Agent 的结果。文件路由会直接访问声明的存储桶。下面各小节分别给出各自的方法与路径。可直接复制的请求示例见 [API 示例](examples.md)，控制台操作流程见[挂载存储](../user-guide/storage.md)。

### 获取 StorageClass 列表

`GET /api/v1/storage/storageclass` 从控制面列出由 RLark 管理的 StorageClass 声明。该接口不会查询 Agent，也不会校验数据面资源的实时状态。

查询参数：

- `clusters`（可选）：逗号分隔的集群 ID 列表，例如 `?clusters=agent-beijing,agent-shanghai`。提供该参数时，响应仅包含其已配置目标集群与指定 ID 有交集的声明；不传则返回全部已管理声明。

```json
{
  "data": {
    "ceph-rbd": {
      "name": "ceph-rbd",
      "storageClassName": "sc-0123456789abcdef",
      "clusters": ["agent-beijing", "agent-shanghai"],
      "description": "Ceph RBD StorageClass",
      "bucket": "",
      "provider": "s3",
      "endpoint": "https://s3.amazonaws.com",
      "region": "us-east-1",
      "pathStyle": false,
      "accessKeyId": "AKIA..."
    }
  },
  "success": true
}
```

| 字段 | 类型 | 说明 |
|------|------|------|
| `name` | `string` | 供人阅读的 StorageClass 声明名称 |
| `storageClassName` | `string` | 已下发到目标数据面集群的生成式 `sc-<id>` Kubernetes StorageClass 名称；PVC 的 `spec.storageClassName` 必须使用该值 |
| `clusters` | `[]string` | 该 StorageClass 已配置的目标集群 ID 列表 |
| `description` | `string` | 可读描述 |
| `bucket` | `string` | 存储桶名称 |
| `provider` | `string` | 存储提供商类型（s3、gcs、azureblob 等） |
| `endpoint` | `string` | 存储服务端点地址 |
| `region` | `string` | 存储区域 |
| `pathStyle` | `bool` | 是否使用 path-style 寻址 |
| `accessKeyId` | `string` | 已掩码的 Access Key ID（`<前两个字符>*****<后两个字符>`）；不会返回 Access Key Secret |

### 获取存储提供商列表

`GET /api/v1/storage/storageclass/provider` 列出支持的存储提供商。所有已认证用户均可读取该目录，以及创建、更新和删除 StorageClass。该目录是创建、更新 StorageClass 时 `provider` 合法取值的唯一来源：提交 `value`，`name` 仅用于展示。rclone 遇到无法识别的 provider 不会报错，只会打印告警并回退到通用配置，因此 Gateway 会直接拒绝不在该目录中的 `provider`。

```json
{
  "data": [
    { "name": "AWS S3", "value": "AWS" },
    { "name": "阿里云 OSS", "value": "Alibaba" },
    { "name": "MinIO", "value": "Minio" }
  ],
  "success": true
}
```

### 创建 StorageClass

`POST /api/v1/storage/storageclass` 在控制面创建 StorageClass 声明。Replication 和 Delivery 控制器会将生成的 rclone CSI StorageClass 及其 Secret 异步分发到请求指定的目标集群。

Gateway 在存储前会对 S3 配置做规范化和校验：

- `provider` 必须命中提供商目录。canonical 取值、展示名以及旧客户端写入的历史拼写都会被接受，但记录中始终保存 canonical 取值；无法识别的取值返回 `400`。
- `endpoint` 必须是不含存储桶名的 `http`/`https` URL，缺少 scheme 时默认补 `https`。存储桶名绝不会拼进 endpoint，因为 Gateway 的 S3 客户端和 rclone 都会自行拼接 virtual-hosted URL。
- 只有发布了区域 endpoint 格式的提供商（如阿里云 OSS）才允许 `endpoint` 留空，此时必须提供 `region`，endpoint 由 region 推导得出。
- 对仅支持 virtual-hosted 寻址的提供商（如阿里云 OSS、腾讯云 COS、华为云 OBS），`path_style` 会被强制置为 `false`；其他提供商保留提交的取值。
- 完成结构校验后，Gateway 会在有界超时时间内发起带认证的 `HeadBucket` 请求。若配置的凭据无法访问存储桶，创建和更新请求会返回 `400 INVALID_REQUEST`；响应不会包含提供商错误详情或任何凭据。

该校验上线前写入的历史记录会在读取时做 canonical 化，确保 Gateway 的 S3 客户端与下发到数据面的 rclone 配置在 provider 和寻址方式上保持一致。

校验失败会使用稳定的机器可读错误码和不含敏感信息的结构化详情。缺少必填字段时，接口返回 `400`、错误码 `STORAGE_CLASS_REQUIRED_FIELDS` 以及 `details.fields`，例如：

```json
{
  "code": "STORAGE_CLASS_REQUIRED_FIELDS",
  "message": "bucket are required",
  "details": { "fields": ["bucket"] }
}
```

客户端必须使用 `code` 和 `details.fields` 生成本地化字段提示，而不是翻译面向人类的 `message` 文本。

### 更新 StorageClass

`PUT /api/v1/storage/storageclass/{name}` 更新指定 StorageClass 声明的对象存储配置和目标集群。请求中的 `clusters` 是期望的最终目标集群集合；分发流程会从未包含的集群清理资源。更新时 `access_key_id` 和 `access_key_secret` 均可留空；Gateway 会读取并复用相应的已存储值，不会将凭据替换为空值。列表返回的 `accessKeyId` 使用五个星号掩码；客户端提交的 `access_key_id` 只要包含 `*****`，Gateway 就会将其视为未变更，而不是替换值。保留凭据时，Gateway 会使用之前存储的 Access Key ID 和 Secret 校验更新后的连接。

### 删除 StorageClass

`DELETE /api/v1/storage/storageclass/{name}` 删除 StorageClass 声明。分发 finalizer 会异步移除其 Delivery 声明，以及所有关联集群中的生成 StorageClass 和 Secret。

### 列出存储桶文件

`GET /api/v1/storage/storageclass/{name}/list` 列出 StorageClass 存储桶中的文件。Gateway 会直接从控制面 StorageClass 声明读取存储桶。

路径参数：

- `name`：StorageClass 名称

查询参数：

- `prefix`（可选）：要列出的对象键前缀。非根目录前缀使用 `/` 分隔且以 `/` 结尾，例如 `a/b/c/`。
- `delimiter`（可选）：对象键分隔符。默认值为 `/`；使用该分隔符时，直属子目录会在 `common_prefixes` 中返回。
- `maxKeys`（可选）：返回的对象和公共前缀的最大数量。

对象存储使用前缀而不是真实目录。文件浏览器将非空目录前缀视为以 `/` 结尾的 canonical 值。例如，目录路径 `a/b/c` 表示为 `a/b/c/`；其上级目录为 `a/b/`，面包屑目标依次为 `a/`、`a/b/` 和 `a/b/c/`。即使某个前缀不包含直属对象或子前缀，上述导航仍然可用。

```json
{
  "data": [
    {"name": "model-checkpoint.pt", "size": 1048576, "modified": "2026-07-30T10:00:00Z"},
    {"name": "logs/training.log", "size": 2048, "modified": "2026-07-30T09:30:00Z"}
  ],
  "success": true
}
```

### 上传文件

`POST /api/v1/storage/storageclass/{name}/upload` 向指定 StorageClass 存储桶上传文件。`name` 为 StorageClass 名称，请求体为 multipart/form-data，字段 `file` 为上传的文件。

```json
{
  "data": {"key": "model-checkpoint.pt", "size": 1048576},
  "success": true
}
```

### 下载文件

`GET /api/v1/storage/storageclass/{name}/object/{key}` 下载指定存储桶中的对象，返回原始文件内容。`name` 为 StorageClass 名称，`key` 为对象路径（如 `model-checkpoint.pt` 或 `logs/training.log`）。路由中该键注册为通配段（`/object/*key`）。

- `200`：文件内容（二进制流）
- `404`：文件不存在

### 删除文件

`DELETE /api/v1/storage/storageclass/{name}/object/{key}` 删除指定存储桶中的对象，路径参数与下载接口一致。

```json
{
  "data": {"deleted": true},
  "success": true
}
```

### 分发行为

1. Gateway 校验 StorageClass 请求，并在控制面保存复制声明。
2. Replication Controller 为已配置目标集群创建 Delivery 声明。
3. 各 Delivery Controller 将生成的 rclone CSI Secret 和集群级 StorageClass 应用到本地 Kubernetes 集群。
4. 更新会替换期望目标集群集合；删除通过分发 finalizer 触发异步清理。

因此，列表中的声明表示已配置的分发意图，并不代表目标集群中已确认可用。PVC 能够绑定前目标集群需要满足的前置条件，见[挂载存储](../user-guide/storage.md)。
## UniversalPod 控制面预览

`rlinf.io/v1alpha1` UniversalPod（`universalpods`，简称 `upod`）是命名空间级的期望执行资源；现有 Pod 仍然只表示观测实例。本预览仅持久化控制面意图，不向节点分发、不执行 Docker 容器、不发布真实后端观测，也不闭合后端清理流程，不增加 Gateway 执行接口。

对于 `Task.spec.runtime.kind: Docker`，控制面 Task Host 接受 workload kind 和 carrier type `rlinf.io/universal-pod`，两者版本均为 `v1`。Carrier parameters 只包含显式整数 `replicas`，范围 0 到 1000。Workload parameters 为空；Environment 和 drain 操作未实现。Pod 模板至少包含一个具有唯一名称和镜像的容器。每个副本保留完整多容器组。持久化 Pod 字段不代表 Docker 支持这些字段；运行时专属校验和转换不属于本预览。

放置要求 `template.spec.nodeName`，或者仅有一个 required node-affinity term 且包含 `metadata.name In [单个节点]`。全部原生放置约束必须匹配该节点。绑定要求租户身份一致、Docker Node 具有稳定业务身份及 UID，并证明其归属于唯一的、同租户 NodeOnly Cluster。新放置拒绝 cordoned/draining Cluster、unschedulable Node 和存在待处理操作的 Node。在线或连接状态本身不授予执行权限。ClusterAgent 管理及 Kubernetes 运行时执行保留现有 Agent 路径。

Task 控制器拥有 UniversalPod Spec 与 Task controller owner reference。单元名由 Task UID 和副本序号稳定派生，重建 Task 不继承旧单元。节点绑定不可变；模板修改保留单元和运行身份并递增期望版本。缩容、暂停或删除 Task 会为所属单元请求停止和删除。没有匹配的后端消失证据时，`rlinf.io/universal-pod-cleanup` 保留这些单元。本预览没有提供该证据的运行时消费者，暂停和删除可能持续等待。恢复停止单元或扩容至正在删除的单元不会隐式创建新运行。不要仅因 Agent 断连而移除 finalizer。

观测通过 status 子资源写入，包含资源 UID、generation、运行 ID 和期望版本。观测缺失或不匹配时 Task 保持 Pending，不代表 Running 或清理完成。成员容器是单个聚合实例的细节。生命周期校验由可信类型化存储执行，不是保护任意直接 Spec 写入的 admission webhook；直接写权限应限于可信控制面身份。本资源没有生产节点授权或分发 API。

实现契约见 [UniversalPod 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/universalpod/README.md)及[共享执行框架](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/README.md)。

Task 新鲜度扫描也会重新入队 Pending 以外状态的 UniversalPod Task，以重新评估丢失的子资源事件及过期观测。禁用该扫描会移除此修复路径；正常触发仍由 watch 事件承担。
