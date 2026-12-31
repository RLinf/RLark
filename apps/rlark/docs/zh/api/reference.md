# API 参考

## 集群访问（预览）

管理员通过 `/api/v1/clusters/{cluster_id}/access` 下的接口管理每个 Cluster UID 的独立配置。首次保存使用 `expectedProfileID: null` 和 `expectedRevision: 0`，冲突后重新读取元数据。保存不会启用 Direct，手动测试不执行命令、不切换模式。

Pod 日志和终端新请求在无配置或首次查库失败时使用 Relay。选定 Direct 后失败直接报错，不重放。Agent 离线本身不阻止访问已核实的目标。日志读取末尾 1,000 行，每个 Pod 上限 4 MiB，聚合上限 32 MiB。参阅[部署指南](../deployment.md)。

直连终端下载要求绝对路径。上传除绝对路径外还支持容器默认工作目录下的 `./文件名`，文件名须匹配 `[A-Za-z0-9._-]+`，不允许 `.`、`..` 或子目录。单个文件上限为 16 MiB。即使上传被拒绝，也需在二进制帧后发送 `file-upload-end`。普通传输失败返回 `file-transfer-done` 和 `success: false`，终端仍可使用。授权或目标复检失败、传输帧边界丢失可能导致会话关闭。

## Domain 身份

通过 Gateway 创建业务 Domain 时，服务端生成不可变 ID（`dm-` 加 16 位小写十六进制字符），写入 `spec.id` 和 `metadata.name`。创建请求中可选的名称保存到 `rlark.io/display-name` 注解。修改显示名时，以返回的 ID 为键更新该注解。Kubernetes 名称、Job 引用及现有 DomainPeer 的身份保持稳定。同名重建的 Domain 具有新的 Kubernetes UID，不能接管原实例拥有的 Peer。

通过 Gateway 删除平台 `default` 域或租户默认域会返回 `409`。此检查适用于 Gateway 请求。直接访问 Kubernetes 的主体需单独配置管理 API 权限。默认域供应及旧域迁移见[网络安全管理](../admin-guide/network-security.md)。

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

除 `POST /api/v1/auth/login` 和 `/metrics` 外，Gateway 路由均要求登录返回的 JWT。HTTP 客户端通过 `Authorization: Bearer <token>` 请求头传递。Pod 终端也支持浏览器在 WebSocket 握手时传递身份。token 默认 8 小时过期，可通过 `--jwt-token-ttl` 配置。缺失或无效 token 返回 `401`；已认证 `user` 调用仅管理员接口返回 `403`。

仅管理员操作包括 Node 和 Domain 变更、Node 与 Cluster 生命周期动作、数据面节点管理、升级任务，以及全部证书与 Addon 接口以及系统配置更新。系统配置允许已认证角色读取；个人 SSH 密钥按当前租户和账号授权。

授权同时按角色与租户作用域执行。Workflow、Job、Task、Pod 路由被限定在调用方所属的租户内：作用域之外的 `?tenant=` 过滤或创建请求体返回 `403`，归属其他租户的具名对象返回 `404`，以免确认该名称存在。`admin` 调用方不受限制。存储、镜像仓库和 SSH 公钥目录均按当前租户授权。完整模型见[租户作用域强制](../developer-guide/api-conventions.md)。

路径参数用 `{name}` 表示；Router 源码中的 Gin 等价写法为 `:name`。Namespaced CRD 路由需要 `namespace` query 参数。

## 资源分组

| 分组 | 职责 | 契约 |
|------|------|------|
| Job | Job 增删改查、启动、日志查询与日志标签取值。`/jobs/tags` 属豁免。 | **OpenAPI** |
| Task | Task 增删改查。TensorBoard 反向代理属豁免。 | **OpenAPI** |
| Node | Node 增删改查，以及 `drain`、`undrain`、`uncordon`、`recover`、`patch-annotations`。`patch-labels` 属豁免。 | **OpenAPI** |
| Cluster | 集群概览、显式 NodeOnly 范围创建，以及 `cordon`、`uncordon`、`drain`、`undrain`、`delist`、`delete`、`restore`。 | **OpenAPI** |
| 数据面节点 | 仅管理员可见的数据面 Kubernetes 节点清单（含未纳管节点）及单节点 `manage`/`unmanage`。 | **OpenAPI** |
| 升级任务 | 仅管理员可用的 UpgradeJob 列表、创建、读取与删除。 | **OpenAPI** |
| 镜像 | `/api/v1/images` 镜像目录列表。 | **OpenAPI** |
| Gateway 可观测性 | `GET /metrics` 以 Prometheus 文本格式暴露指标，由 metrics 监听器提供，而非 `RegisterRoutes`。 | **OpenAPI** |
| Workflow、Pod、Domain | 请求与响应形态沿用资源 Kubernetes 表示的 CRD 路由。Pod 另有 `events` 与 WebSocket `terminal`。 | **豁免** |
| 认证与身份 | `POST /api/v1/auth/login`，控制台用于解析调用方身份的只读 `/api/v1/users`、`/api/v1/tenants` 路由，以及 `/api/v1/users` 下仅管理员可用的用户创建与删除路由。 | **豁免** |
| SSH 密钥 | `/api/v1/ssh-user-keys` 支持列出、新建、改名和删除个人密钥；`/directory` 提供调用者可选的个人公钥目录。 | **OpenAPI** |
| 证书 | 仅管理员可用的 Agent 证书列表、读取与签发。 | **豁免** |
| 节点服务证书 | 仅管理员可为已有 NodeOnly 范围内的一个 Docker／Raw 节点签发凭据，私钥仅随本次响应交付。 | **OpenAPI** |
| 镜像仓库与系统配置 | 镜像仓库凭证记录，以及 `ssh`、`log`、`deployment` 配置分类。详见下文。 | **豁免** |
| 存储 | StorageClass 声明、提供商目录与存储桶文件操作。详见下文。 | **豁免** |
| Addon | `/api/v1/addons`、`/api/v1/installed-addons` 和 `/api/v1/clusters/{cluster_id}/addons` 下的 Addon 目录读取与按集群安装。 | **豁免** |
| API 参考元数据 | `GET /api/v1/api-reference` 返回本地化分类名称、接口方法与路径、描述及响应示例。Web UI 以此为数据源，不再单独维护接口列表。 | **豁免** |

## OpenAPI schema 之外的契约

租户 MVP 启用且成员存储支持事务性管理员角色变更时，`GET /api/v1/users/me` 返回 `peerAdminManagement: true`。客户端还需检查当前租户下的 `member.write_admin` 能力，判断登录账号能否操作。字段缺省时客户端应视为未声明支持。角色请求、成员资格字段与冲突原因见[成员接口](../../api/swagger.yaml)。

回收节点收到 `409` 且 `details.reason=node_in_use` 时，请先停止占用或预留该节点的任务，待负载退出后重试。回收成功前节点仍归原租户使用。

创建租户时，如果收到 HTTP 409 且 `details.reason=tenant_name_taken`，请更换租户名称。检查名称冲突时不区分大小写。

全局账号目录为每个账号保存不可变的 `id` 和唯一的 `username`。成员关系中的 `subjectId` 是同一个账号 ID，修改角色使用成员关系自身的 `id`。成员关系的 `username` 用于该租户内的登录和展示。不同租户的普通成员和管理员均可同名。使用 `用户名@租户名` 登录时，先在指定租户定位成员，再校验密码。改密和任务归属均使用账号 ID。

绑定租户的会话不读取账号偏好，也不返回 `defaultTenantId`。未绑定租户的会话仅在成员资格有效且对应租户未进入删除流程时返回已保存的默认租户。

绑定租户的会话在个人资料的 `tenantUsername` 中返回租户内名称。`GET /api/v1/users/me` 返回的 `tenants` 列表通过各成员项的 `username` 提供对应租户内名称。改名作用于会话绑定或显式选择的租户。未绑定且未选择租户的请求修改全局目录用户名。每个账号的各次改名之间须间隔七天。

只有活跃的目录账号可以重置密码。账号不存在、已停用或已删除时返回 HTTP 404。平台管理员使用成员的 `subjectId` 调用 `POST /api/v1/users/by-id/{userId}/reset-password` 重置指定账号的密码。旧的按名重置接口要求全局目录用户名。若只匹配一个成员别名，接口返回 HTTP 404。若目录和成员关系中的同一名称对应多个账号，按名重置返回 HTTP 409 和 `details.reason=ambiguous_username`。

以下行为对各分组通用，且无法表达为 OpenAPI 的操作或 schema：

- 创建 Job 时，Gateway 会将请求中的 `metadata.name` 保存为展示名，并在响应的 `metadata.name` 中返回系统生成的 `jo-<16 位十六进制字符>` 资源 ID。后续 Job API 请求应使用该返回 ID。
- Gateway Router 未暴露 CRD status 子资源路由；状态随普通资源响应返回。
- 证书吊销要求核心 PostgreSQL，契约见下文的安全接口说明。
- `GET /api/v1/rlinf.io/v1alpha1/pods/{name}/terminal` 将连接升级为 WebSocket。浏览器可在 `tenant` 查询参数中传入当前页签选择的租户 ID；显式传入的 `X-RLark-Tenant` 请求头优先。Gateway 在升级连接前检查租户访问权、执行权限和 Worker 创建者身份。
  - 控制台携带 `auth=tab`，按顺序发送 `Sec-WebSocket-Protocol: rlark.terminal.v1, rlark.bearer.<JWT>`。Gateway 只协商返回 `rlark.terminal.v1`。令牌不得放入 URL，该协议请求头按凭据保护。
  - 带有 `auth=tab` 却缺少协议请求头、协议格式无效或同时传入协议和 `Authorization` 时，即使 Cookie 有效也返回 `401`。未传该标记且未提供子协议的客户端可使用显式 Bearer 请求头，缺省时使用登录 Cookie。
- `/api/v1/rlinf.io/v1alpha1/tasks/{name}/tensorboard/{path}` 是指向 TensorBoard sidecar 的透明反向代理，接受所有 HTTP 方法。
- `patch-labels` 和 `patch-annotations` 经 Server 代理直接转发到数据面 Kubernetes Node，均不变更管理面 CR。注解请求及响应契约见 [`swagger.yaml`](../../api/swagger.yaml)。

## 集群管理

摘要字段与语义由 [`swagger.yaml`](../../api/swagger.yaml) 的 `ClusterInfo` 定义，管理资源
字段由 [CRD 参考](../reference/crd.md) 定义。Server 在登记写入前及后续认证
HTTP 请求中校验管理形态兼容性。NodeOnly 即使被直接 API 写成 Phase Online
也不能放置 Kubernetes 工作负载或排空／恢复。只有显式启用的 UniversalPod Docker 预览支持指定节点放置。`/certificates/agent` 签发统一 Kubernetes Agent 凭据；
`/certificates/node-service` 签发限定范围的 Docker／Raw 凭据。配置步骤见
[节点服务接入](../admin-guide/node-service-access.md)。

### 节点服务配置

`POST /api/v1/clusters` 创建显式 ClusterAgent 或 NodeOnly 空范围，不产生凭据、Secret、Node、
Namespace 或部署效果，也不依赖签发配置。类型化请求与失败合同以 Swagger 为准，NodeOnly 专用路由保留兼容。

`POST /api/v1/clusters/node-service` 与 `POST /api/v1/certificates/node-service`
的请求和响应字段由 [`swagger.yaml`](../../api/swagger.yaml) 定义，两者均要求管理员 JWT。
节点签发使用 Server 客户端 CA 验证返回的客户端证书。响应 `ca_cert` 是 Agent 验证
出站 HTTPS 所用的 Server TLS CA，不要求与客户端证书签发 CA 相同。Gateway 调用
签发器前，两套 CA Secret 均须可读且包含有效证书。
管理员可访问全局租户，但显式凭据租户必须与权威 Cluster 和已有 Node 一致，不从 namespace
推断租户。Cluster 摘要提供当前 UID 和租户，供客户端选择对象实例，不作为授权依据。
摘要 `id` 是集群路由使用的 Cluster CR 名称；`clientId` 是签发的逻辑 `cluster_id`，
其规范范围为 `rlark-<client_id>`。仅当经过校验的规范 `agentNamespace` 派生合法 ID 且
不存在 `agentNamespaceConflict` 时，Gateway 才返回该字段。客户端签发和读取已保存 Agent
材料时使用 `clientId`，不得假定它与 Cluster CR 名称的关系；旧 Gateway 缺失该字段时，
只允许受控解析规范的 `rlark-<client_id>` `agentNamespace`，禁止从 `id` 推导。

范围创建不接管已有 Cluster、不转换 mode、不预建 Node，也不部署 Agent。签发要求已有唯一范围，
在 Server 调用前后校验范围 UID、租户、mode、生命周期及已有 Node 的身份和 ownership。
这些读取不是原子事务、接入预留或证书中的永久 Cluster UID 绑定。Server 在首次接触及后续请求中
仍校验访问；签证成功不代表已纳管。

私钥由 Server 生成，仅随成功响应交付。Gateway 不保存私钥、不提供重取接口，也不透明重试签发。
响应标记 `no-store`；客户端必须保护下载材料并使用 HTTPS。request ID 仅用于关联，不用于去重。
重复 POST 可能产生新凭据，且不会吊销旧凭据。签发结果不确定时，应检查当前状态并明确决定是否
签发新凭据；此流程没有签发回执或 CSR API。`details.signingResult` 区分 Server 明确拒绝和签发
结果未确认，不返回敏感上游错误正文。原 Kubernetes Agent 签证流程保持独立。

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

Core 根据最新归档快照同步创建同名、新 UID 的**暂停** Job，以 `200` 返回创建结果。范围由服务端推导。
具有父资源归属的 Job 和含不支持期望字段的快照被拒绝，不认领或覆盖已有目标。创建失败直接返回，
没有恢复操作持久化、状态查询或后台重试。响应不确定时，重试前先检查活动 Job。创建成功不表示工作负载运行。
用于恢复的 spec 中，Task 管理侧放置选择器须满足本页节点选择器契约。启用租户存储时，Gateway 在恢复和启动前按任务所属租户的当前节点调度授权校验**最终配置**。自动放置没有授权候选节点、显式选择器匹配了未授权节点或无法唯一确定节点时返回 `403`。仅暂停现有任务的补丁无需节点授权。检查项包括 Cluster 归属和可用性、Node 调度条件、运行时／设备能力及原生 Pod 放置约束。
没有合格候选节点时返回 `409`；预检无法读取 Cluster 或 Node 时返回 `503`。两种情况都不启动 Job。没有管理侧选择器的 Task 保持控制器阶段放置。
前置检查不是容量预留，也不保证后续调度成功。恢复保留原生 Pod 放置约束，最终候选节点由 Job 控制器解析。
内部元数据（包括保留域的子域及 `skip-sync`）不重放；保留用户自定义元数据、display-name/job-type 字段及创建者注解。

`POST /jobs/{name}/start` 启动活动 Job；对归档 Job 则先恢复，再写入启动状态。`200` 返回启动写入的结果。
如果启动期间控制器更新了状态、终结器或 `managedFields`，Gateway 可对同一 UID 的 Job 最多重试写入四次。
每次重试都会读取最新版本，重新核验归属、调度授权和放置条件。每个请求最多恢复一次归档。
若有并发修改改变了 spec 或用户元数据、同名 Job 已被替换，或版本冲突持续存在，接口返回 `409`。请刷新 Job 并核对配置后再启动。

启用 Job 归档读取时，`DELETE /jobs/{name}` 按调用者的租户范围和创建者权限核验最新快照与活动 Job。若活动实例存在，Gateway 先申请删除匹配实例。成功后，列表、计数、标签、详情及恢复均排除该最新快照，Worker 可继续异步清理。若活动实例已不存在，直接删除获准的快照。快照不存在返回 `404`。发生冲突或服务不可用时，活动实例可能已开始删除，请刷新核对后再重试。

启用 Job 归档读取且活动 Job 不存在时，`PUT` 和 `PATCH` 先恢复再执行原写入。只改标签或显示名会保持暂停；后续写入失败不会回滚已恢复的 Job。

配置租户网络地址池后，创建 Job 或通过控制台编辑 Job 时，若没有指定或沿用已有网络域，Gateway 会选用租户已就绪的默认网络域。单角色 Job 和明确标注租户为 `default` 的 Job 也适用这一规则。Gateway 检查规范的租户默认域 ID、`DefaultDomainReady=True` 以及实际域的归属。无租户标签的旧任务保留其网络设置。显式指定或沿用原网络域时仍执行域和调度授权检查。

若默认网络域未就绪，对于包含至少两个 Ray Task 模板（含未填写工作负载类型的旧模板）的 Job，Gateway 在创建、更新或恢复前返回 `409 RESOURCE_CONFLICT`，其中 `details.reason=tenant_domain_not_ready`。待默认域就绪后可重新提交。其他 Job 可以不配置网络域。读取租户或网络域状态失败时返回 `503`。

Job `PUT` 默认替换 spec、用户标签和注解。控制台通过 `?mergeMetadata=true` 保留未编辑的元数据键。启用租户系统后，编辑时若 `spec.domainId` 和 `spec.domain` 均为空，Gateway 保留现有任务或归档快照中的网络域。若原任务也未配置网络域，则按创建时相同的规则选取租户网络域。Gateway 在恢复前和写入前均对最终选定的网络域执行调度检查。其余 spec 字段仍为全量替换。
若请求携带 `metadata.uid` 或 `metadata.resourceVersion`，必须匹配活动 Job，或在其不存在时匹配可见快照；恢复后写入绑定到新实例。
没有可见快照返回 `404`；实例或版本不匹配、同名目标被占用时返回 `409`。
Server 核心接口要求已验证 admin 客户端证书，仅信任该调用方委托的租户范围。
Job 标签发现合并授权租户范围内的值，不按租户分组，结果没有分页。匹配集合较大时查询开销可能较高，
列表分页不限制标签聚合计算。限制及设计建议见下方实现契约。
实现见[包契约](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/archive/README.md)。

SSH 密钥列表返回当前租户的个人公钥。仅所有者可见最近一次成功跳板认证的时间和来源 IP，无历史记录时省略。运营人员选择单个租户后可见指纹和密钥类型。个人选钥目录 `/directory` 省略状态与备注。创建时确认公钥内容重复，返回 409 和 `details.reason=ssh_public_key_registered`。个人写操作从已认证的租户用户取得稳定账号 ID。兼容字段 `user` 表示设备名，名称在租户内按账号唯一，公钥材料在租户内唯一。Gateway 验证所有者后按版本改名或删除。列表和选钥目录跳过 Gateway 管理配置无法通过校验的记录。对该记录改名或删除时返回 `409`。存储不可用时返回 `503`。

Gateway 会检查提交的 Job、Task 和 Workflow 模板里的 SSH 公钥是否由当前调用者在目标租户登记且成员身份有效。编辑已有工作负载可以在原模板中保留历史公钥；新建工作负载或在其他模板中新增公钥需要有效的目录记录。

Gateway 的 `POST /api/v1/certificates/revoke` 将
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
| GET, DELETE | `/api/core/v1/snapshots/jobs/resources/{name}/latest` |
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
| GET, POST | `/api/core/v1/tenants/{tenantId}/ssh-public-keys` |
| GET, PATCH, DELETE | `/api/core/v1/tenants/{tenantId}/ssh-public-keys/{id}` |
| GET, POST | `/api/core/v1/ssh-public-keys` |
| GET, PATCH, DELETE | `/api/core/v1/ssh-public-keys/{id}` |
| POST | `/api/core/v1/certificates/issue` |
| POST | `/api/core/v1/certificates/access` |
| POST | `/api/core/v1/certificates/access/{id}/revoke` |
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

Job 最新快照 DELETE 的 JSON 请求体须包含 `scope`、`sourceUID` 和 `sourceRevision`。Core 将该最新快照标记为已删除后返回 `204`，保留已有实例历史。缺少来源字段返回 `400`，快照不存在或超出授权范围返回 `404`，实例或修订变化返回 `409`。Gateway 使用此操作前需先更新 Server 和同步控制器。

恢复 POST 要求传入 `scope`、`sourceUID` 和 `sourceRevision`。从指定 Job 的最新快照读取 `ref.uid` 与 `revision`。完整 `PUT` 按快照所属租户核验新 spec 的调度授权，并通过 `replacementSpec` 传给 Core。Core 用新 spec 创建暂停的 Job，因此不要求旧节点或旧网络域仍然存在。`/start` 和 `PATCH` 不传 `replacementSpec`，仍按快照中的 spec 授权并恢复。两种方式都必须匹配源快照，创建成功返回 `200`。UID 或修订号变化返回 `409`，需重新读取最新快照并重新检查授权后再试。缺少来源字段返回 `400`。Gateway 和 Server 均需支持来源字段才能启动归档作业。启用租户账号时，Gateway 校验调用者是否为快照记录的创建者。若不匹配，Gateway 在发送恢复请求前返回 `403`。Core 从指定 UID 和修订号对应的快照恢复创建者注解。
目标已存在返回 `409`。仅支持 Job 恢复。

通过管理员双向 TLS 认证的管理方可直接使用 Core。公钥接口按路径选择租户，无租户路径固定为 `default`，跨租户 ID 返回 `404`。列表支持 `subject`（精确登录名）、`limit`（1–500）和 `offset`。POST 与完整替换的 PATCH 接受 `loginName`、`publicKey`、可选的 `managedBy`、`managerRef`（提供时在租户、管理方和登录名内唯一）、`managerConfig`（最多 16 KiB 的不透明 JSON，不得含秘密）及 `accessPolicy`。管理方元数据不授予权限。多把公钥可以共用登录名。登录格式为 `<loginName>@<tenantID>`，两部分均非空，仅含一个 `@`。登录名不含空白或控制字符，最多 256 字节。

`loginPodSelector`、`forwardPodSelector` 分别按 Kubernetes 标签选择器匹配本租户已核验的 Pod 上报对象。省略或设为 null 拒绝对应操作，显式 `{}` 匹配全部合格目标。未知策略字段或非法表达式返回 `400`。Core 仅依据认证公钥与所属 Task 的 SSH 声明计算 `ssh.rlark.io/authorized-key=true`。Gateway 个人策略要求登录匹配此标签，禁止普通转发。其他身份类标签必须有可信写入路径。

响应含只读 `tenantID`、`id`、`version`、UTC 时间 `createdAt`、`updatedAt`，以及 `status` 下的 `fingerprint`、`keyType`、可选的 `lastAuthenticatedAt` 与 `lastAuthenticatedIP`。跳板认证成功仅更新所用公钥的摘要，更换材料清空摘要。PATCH、DELETE 必须在 `If-Match` 传入当前 `version`，冲突返回 `409`，需重新读取并计算完整输入。POST 返回 `201`，PATCH 与 DELETE 返回 `204`。

证书同步签发接受 profile：admin／peer 不带载荷；agent 使用 agent.clusterID；node-service 使用
node.clusterID、node.nodeID、node.runtime 和可选 node.tenantID；domain 使用 domain.clusterID／domainID；
ssh-guest 使用 sshGuest.subject／keyID。只允许对应 profile 的载荷。响应含 type、serialNumber、subjectKeyID、
certificatePEM、privateKeyPEM。`agent` 和 `node-service` 携带 `scope`（`cluster_uid`、`tenant_id`）时启用受管签发。
省略 `node.tenantID` 时按 `default` 处理。受管签发要求最终租户与 `scope.tenant_id` 一致。
Server 校验唯一的当前 Cluster、租户和管理模式，在交付前保存公开元数据。无范围的引导签发和其他类型不登记。
不支持 CSR 签发。Core 接入管理接口以 JSON 接收 [Gateway 查询字段](../../api/swagger.yaml)，
由 Server 将证书指纹解析为精确的序列号和主体密钥 ID。`valid` 仅表示在有效期内且未查到吊销记录，
不保证通过准入。过期状态优先于吊销。Gateway Agent 签发除 `cluster_id` 外还接受 `cluster_uid`、
`tenant_id`，控制台同时传入两者。读取 Agent 材料时 `credential_id` 用于核对指纹，受管部署包需传相同的 UID 和租户。
未指定范围和指纹时，优先读取当前实例，仅默认租户缺少部署包时回退到旧材料。创建集群前读取引导材料。
Agent 签发后复核失败时，Gateway 返回 `details.signingResult=Unconfirmed`：集群实例冲突为 `409`，管理 API 故障为 `503`。重试前请先核实签发记录。
旧 Agent 列表每个逻辑 ID 最多展示一条，所选部署包与无查询参数的详情读取一致。受管签发历史请通过接入凭据接口查询。
材料不存在返回 `404`，归属或指纹冲突返回 `409`，存储读取失败返回 `503`。
Server 生成密钥并直接返回；
重试可能生成另一张证书。

签发 Agent 证书时，`agent.clusterID` 只允许 1–57 个小写字母、数字或连字符，首尾必须为字母或数字。
不接受点、下划线、大写或空白；长度限制为派生的 `rlark-<ID>` Namespace 预留六个字符。
该值是集群身份，不是展示名称，后端不会自动去除空白或转小写。非法 Agent 签发输入在签名前返回 `400`，
Gateway 的 Agent 证书入口也遵循该规则。管理表单在去除输入首尾空白后，对统一 Agent 和 NodeOnly 创建
执行同一校验。已有凭据解码和 Agent 注册不执行此创建时格式校验；Node、Domain 证书遵循各自的校验契约。

撤销接受 certificate（type、十进制 serialNumber）、subjectMatch（mode=exact|any，
只有 exact 要求非空 subjectKeyID）及可选 reason。撤销不可逆，需要持久存储。

系统设置使用 Gateway 启动配置选择的应用存储。数据库模式下，设置或默认登录的依赖不可用时返回
`503` 和 `UPSTREAM_UNAVAILABLE`，不回退到旧 Secret；密码错误返回 `401`。并发设置写入会重新读取
当前版本并合并，保留未提供的分类及脱敏凭证；冲突重试耗尽返回 `409` 和 `RESOURCE_CONFLICT`。
日志后端请求无法加载日志配置时也返回 `503`。配置及迁移步骤分别见[配置参考](../reference/configuration.md)
和[升级指南](../admin-guide/upgrade.md)。

系统配置分为 `ssh` 和 `log` 两类。`ssh.jumpHost` 必须是不含协议、用户、路径和端口的主机名或 IP；设置 `ssh.jumpPort` 时，其值必须为 1 到 65535 之间的整数。将 `log.backend` 设置为 `none` 可关闭历史日志查询，设置为 `sls` 时必须提供完整的 SLS 连接参数。响应中的 SLS 敏感凭据显示为 `****`，将该占位符原样提交表示保留已存储值。`PUT` 成功后返回最终生效且已掩码的配置。

可选的 `deployment` 分类沿用 `rlarkadm` `DeployConfig` 中与数据面 Agent 相关的子集，用于控制签发数据面 Agent 集群后展示的部署 YAML 默认值。仅接受 `controlPlaneAddress`、`sshAddress`、`insecureSkipTlsVerify`，以及 Kubernetes 下的 `kubeconfig`、`agentImage`、`image`、`imagePullPolicy`、`imagePullSecrets`、`containerdSocket` 和 `sidecarContainers`。控制面组件、数据库、证书、Docker 和 Raw 部署字段会被拒绝。`controlPlaneAddress` 为空时使用签发接口返回的 Server 地址；镜像拉取策略可为 `Always`、`IfNotPresent` 或 `Never`。

当前租户的成员可读取镜像仓库列表和详情，以及基于本租户 Job 生成的近期镜像记录。仓库密码始终隐藏。运营人员仅可读取凭据，选定租户后仍为只读。默认启用 `--registry-self-service`，具备 `resource.write` 的成员可在用户平台维护本租户凭证，`/users/me` 通过 `registrySelfService` 和 `registrySelfServiceWrite` 告知控制台。读取其他租户的仓库返回 404。

删除凭据时，Gateway 会在投放控制器并发更新同一凭据后重试。若持续冲突，接口返回 HTTP 409，可刷新凭据后再次删除。

镜像仓库凭证使用不可变的 `ir-<16 位小写十六进制字符>` ID；展示 `name` 可以重复或修改。创建请求必须包含 `name`、`registry`、`username`、`password` 和 `clusterSelection`：

```json
{"name":"生产 Harbor","registry":"harbor.example.com","username":"robot","password":"secret","clusterSelection":{"mode":"Selected","clusters":["cluster-a"]}}
```

`clusterSelection.mode` 可为 `None`（仅保存）、`Selected`（已向本租户分配节点的一个或多个集群的 agent client ID）或 `All`（所有此类集群，包含将来新增的分配）。指定当前分配范围以外的集群会返回 `403`。`None` 和 `All` 模式下 `clusters` 必须为空。响应不返回密码，但会返回 `id`。`POST` 返回 `201 Created`。执行 `PUT` 时，省略 `password` 或传空字符串均保留原密码。`DELETE` 返回 `202 Accepted`，因为 Replication 和 Delivery 会异步删除已分发的 Secret。

凭据响应包含所属租户 `tenantID`。有记录时还会返回创建者 ID（`createdBy`）、创建时的用户名快照（`createdByUsername`）和原始创建时间（`createdAt`，RFC 3339 UTC）。编辑凭据会保留创建信息。

## 存储

StorageClass 接口管理控制面声明。Replication 和 Delivery 控制器会将生成的 rclone CSI 资源异步分发到已配置的目标集群；列表返回的是已管理声明，而非实时查询 Agent 的结果。文件路由会直接访问声明的存储桶。下面各小节分别给出各自的方法与路径。可直接复制的请求示例见 [API 示例](examples.md)，控制台操作流程见[挂载存储](../user-guide/storage.md)。

`GET /api/v1/storage/storageclass/{name}` 返回当前租户的单个存储类。详情、更新、删除和文件操作支持稳定的 `sc-…` ID 或可见范围内唯一的展示名。展示名重名时请使用 ID。访问其他租户的对象返回 404。运营在跨租户视图中只可读取，写入须显式选择租户。存储声明不支持使用绑定。

### 获取 StorageClass 列表

`GET /api/v1/storage/storageclass` 从控制面列出由 RLark 管理的 StorageClass 声明。该接口不会查询 Agent，也不会校验数据面资源的实时状态。

查询参数：

- `clusters`（可选）：逗号分隔的集群 ID 列表，例如 `?clusters=agent-beijing,agent-shanghai`。提供该参数时，响应仅包含其已配置目标集群与指定 ID 有交集的声明；不传则返回全部可见声明。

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

`GET /api/v1/storage/storageclass/provider` 列出支持的存储提供商。所有已认证用户均可读取该目录。存储变更要求当前租户具备 `resource.write` 能力。该目录是创建、更新 StorageClass 时 `provider` 合法取值的唯一来源：提交 `value`，`name` 仅用于展示。rclone 遇到无法识别的 provider 不会报错，只会打印告警并回退到通用配置，因此 Gateway 会直接拒绝不在该目录中的 `provider`。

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

`GET /api/v1/storage/storageclass/{name}/object/{key}` 返回 `{"url":"…"}`，客户端通过该短期 GET 地址下载一个对象。可选的 `expire` 是正整数秒，最终有效期取请求值与 Gateway 上限的较小值，最长 300 秒。网关将租户、操作者、存储类 ID、键和有效期记录为 `StorageDownloadIssued` 租户审计事件。对象键必须是相对路径，不接受空路径段、点路径段或反斜杠。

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

`rlinf.io/v1alpha1` UniversalPod（`universalpods`，简称 `upod`）是命名空间级的期望执行资源；现有 Pod 仍然只表示观测实例。本预览包含经 Server 限域访问的显式启用本机 Docker 节点执行。Driver 的本机测试不表示 Task/Job 用户管理端到端验收完成，不增加 Gateway 直接调用 Engine 的接口。

本机 Driver 支持预加载镜像、命令、参数、字面量环境变量和工作目录；重启策略为空或 `Never`。卷、端口、探针、安全上下文、资源请求及 `Always` 镜像拉取明确拒绝。容器组不表示共享网络或文件系统沙箱。

Server 提供 `/api/agent/node/universalpods`、`/api/agent/node/universalpods/{name}` 和 `/api/agent/node/universalpods/{name}/observation`，方法分别为 GET、GET、PUT。它们要求节点证书和当前会话头、匹配租户及 Cluster/Node UID、有效 Docker 目标和当前已启用执行的服务报告。观测接收时间由 Server 写入。Agent 的 `--docker-execution-enabled=true` 默认关闭，要求 Docker node 模式和本地 unix `--docker-endpoint`。节点直接消费 UniversalPod，不重新编译 Task Spec；runtime 错误表示不可用，不表示清理成功。

跨租户调度授权不扩大 Docker 节点会话的范围。Docker Job 和 Task 仅可放置到本租户的节点上。

Docker Job 提交校验和调度均要求目标命名空间内恰好有一个符合条件的节点。匹配多个节点时，请收窄选择条件或指定 `template.spec.nodeName`。Agent 主动结束会话时撤销该会话的执行能力报告；新会话必须重新上报执行能力才能接受新任务。

每个节点身份只监督一个执行器并持久保存私有节点状态目录。丢失 ownership token 会阻止接管，存在所属容器时不要删除该目录。Docker 管理员属于可信边界，不提供租户隔离保证。Agent 退出不会删除业务容器。

对于 `Task.spec.runtime.kind: Docker`，控制面 Task Host 接受 workload kind 和 carrier type `rlinf.io/universal-pod`，两者版本均为 `v1`。Carrier parameters 只包含显式整数 `replicas`，范围 0 到 1000。Workload parameters 为空；Environment 和 drain 操作未实现。Pod 模板至少包含一个具有唯一名称和镜像的容器。每个副本保留完整多容器组。亲和性仅支持必需的节点亲和性，拒绝偏好节点亲和性、Pod 亲和性和反亲和性。Task 和 Job 新放置使用观测标签，要求当前会话在最近 60 秒内报告已启用执行。签发凭据或使用控制台 Compose 示例不会启用执行。

Agent 通过 `?view=references` 列出名称和 UID，再逐项读取目标。`UnsupportedDockerTemplate` 和 `LocalImageMissing` 使 Task 保持 Pending 并提示处理方式。`DockerConfigurationConflict` 表示同一次运行内无法替换或移除已有容器。Agent 在创建或启动容器前检查整个容器组。只要存在配置冲突，就会保留已有容器，且不会创建或启动组内任何容器，与模板中的排列顺序无关。容器退出与配置变更重叠时，`TerminalConfigurationConflict` 保留退出码。旧配置失败仍报告失败，旧配置成功不能算作新配置成功。请停止后启动新运行以应用变更。

只要已记录的容器 ID 和退出码保持一致，Agent 就会持续刷新终态结果。因配置冲突未创建的成员可以继续缺席。已记录的容器消失或被替换时，Agent 无法刷新终态；超过 60 秒没有新观测时，Task 可能回到 Pending。

仅调整 `replicas` 时，保留副本的执行版本和运行结果不变。即使保留副本已结束，缩容仍会请求清理多余副本。

放置要求 `template.spec.nodeName`，或者仅有一个 required node-affinity term 且包含 `metadata.name In [单个节点]`。全部原生放置约束必须匹配该节点。绑定要求租户身份一致、Docker Node 具有稳定业务身份及 UID，并证明其归属于唯一的、同租户 NodeOnly Cluster。新放置拒绝 cordoned/draining Cluster、unschedulable Node 和存在待处理操作的 Node。在线或连接状态本身不授予执行权限。ClusterAgent 管理及 Kubernetes 运行时执行保留现有 Agent 路径。

Task 控制器拥有 UniversalPod Spec 与 Task controller owner reference。单元名由 Task UID 和副本序号稳定派生，重建 Task 不继承旧单元。节点绑定不可变；模板修改保留单元和运行身份并递增期望版本。缩容、暂停或删除 Task 会为所属单元请求停止和删除。没有匹配的后端消失证据时，`rlinf.io/universal-pod-cleanup` 保留这些单元。启用节点 Driver 后会提供实际 Engine 观测及停止运行的 absence；节点未启用或断联时暂停和删除持续等待。恢复停止单元或扩容至正在删除的单元不会隐式创建新运行。不要仅因 Agent 断连而移除 finalizer。

观测通过 status 子资源写入，包含资源 UID、generation、运行 ID 和期望版本。观测缺失或不匹配时 Task 保持 Pending，不代表 Running 或清理完成。成员容器是单个聚合实例的细节。生命周期校验由可信类型化存储执行，不是保护任意直接 Spec 写入的 admission webhook；直接写权限应限于可信控制面身份。节点不获得该资源命名空间级 CRUD 权限。

实现契约见 [UniversalPod 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/universalpod/README.md)及[共享执行框架](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/README.md)。

Task 新鲜度扫描也会重新入队 Pending 以外状态的 UniversalPod Task，以重新评估丢失的子资源事件及过期观测。禁用该扫描会移除此修复路径；正常触发仍由 watch 事件承担。
