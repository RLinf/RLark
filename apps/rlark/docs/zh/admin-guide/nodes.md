# 节点与资源管理

## 元数据与清理边界

描述优先级、空值／删除语义与放置规则以 [API 参考](../api/reference.md) 为准。
标签和注解转发是一次性原生 API 编辑，不是 Spec 编辑器。

Agent 注册协调范围检查所需的只读 Cluster 发现 RBAC。已有凭证需完成该权限协调，
Agent 才能发布 Node 或执行原生元数据修改；权限失败会阻止操作并等待重试，
不会回退到未核验的 namespace／名字推断。

纳管／取消纳管报告 ownership 或实例冲突时，先调查记录，不要通过编辑器删除。
要求以 [API 参考](../api/reference.md)为准，恢复步骤见下文。响应不确定时，先检查
当前管理与原生状态再重试。

`hack/cleanup-orphan-nodes.sh` 默认 dry run。apply 模式逐次删除前刷新 Cluster、后端与
Task 证据，并附带管理 UID／resourceVersion 删除前提。可检查可达的空集群；范围歧义、
外来租户／运行时／owner、缺少原生 UID、后端列表失败、同名重建及 Task 观察均阻止删除。
脚本不释放私有后端 ownership 记录，不删除原生 Node。冲突需重新运行；最后一次检查后
跨 API 仍可能变化，运维清理时应停止并发纳管／工作负载变更。

## 管理节点调度

下文业务生命周期步骤适用于 Kubernetes Node。开发中的 Docker/Raw 服务节点
只提供调度意图，不支持执行或 drain／recover／unmanage；参见
[节点服务接入](node-service-access.md)。

管理员可通过切换节点的调度状态来控制节点是否接受新工作负载。

### 暂停调度（Pause Schedule）

- PATCH Node 资源：设置 `spec.unschedulable: true`
- 节点上已有的运行中 Worker 不受影响，也不会被自动标记为失败
- 新任务不会被调度到此节点
- 暂停调度只作用于 RLark：Agent 仅在本地 Kubernetes Node 上设置 `rlark.io/unschedulable=true` 标签，所有 RLark 工作负载模板都带有排除该标签的强制 nodeAffinity。RLark 不会写入 Kubernetes Node 的 `spec.unschedulable`，因此非 RLark 纳管工作负载的 Pod 仍会被调度到该节点
- 此操作不会改变 `AgentConnected` 或 `Ready`：处于暂停调度状态的 Node 仍可保持连接和就绪
- 节点列表会将该 Node 显示为**不可用**，调度原因为**已暂停调度**，生命周期 Phase 仍为 `Cordoned`；因为处于暂停调度状态的节点无法接收新任务，已有工作负载继续运行
- 在维护、升级或节点异常时使用
- 在 RLark 之外被 cordon 的节点会在 Node 状态的 `KubernetesCordoned=True` 中体现，并在节点列表中标记。RLark 不管理该字段，但被 cordon 的节点无法接收任何 Pod，因此 Node Controller 会同时写入 `Schedulable=False`（原因为 `KubernetesCordoned`），Job 调度器不再向该节点放置新 Task
- 原生 Kubernetes Node 的 `spec.unschedulable=true`（包括历史 RLark 写入的值）会使节点保持原生 cordon；RLark 不管理该字段。确认节点健康后，请用 `kubectl uncordon <node>` 显式恢复

## 排空（Drain）节点

排空是一次性的节点运维操作。当节点需要停机维修、重启、升级或退出服务，而节点上仍有 Task 在运行时，使用排空有序停止这些 Task。排空同时会阻止新任务放置；如果只想阻止新放置、保留已有工作负载，请使用上一节的**暂停调度（Pause Schedule）**。

### 何时使用

- 节点需要硬件维修、操作系统升级、重启或下线，继续运行工作负载不可接受
- 需要在维护前停止节点上的 RLark 工作负载，而不是直接删除节点或逐个手动停止任务
- 不要用排空做临时调度控制：仅需阻止新任务放置时应使用暂停调度（Pause Schedule），排空还会停止节点上已有的 Task

### 与暂停调度（Pause Schedule）的区别

| 操作 | 阻止新任务放置 | 停止节点上的已有 Task | 写入的期望状态 | 恢复方式 |
|------|----------------|----------------------|----------------|----------|
| 暂停调度（Pause Schedule） | 是 | 否 | `spec.unschedulable=true` | 恢复调度（Resume Schedule） |
| 排空（Drain） | 是 | 是 | `spec.unschedulable=true`，并追加一条 Drain 操作；Node Agent 随后在 Task 上写入 `spec.drainRequests` | undrain 结束排空，再用恢复调度（Resume Schedule）或 recover 恢复节点调度；被排空停止的 Task 需显式启动其 Job 才会恢复运行 |

排空不调用 Kubernetes 驱逐接口直接删除 Pod。Node Agent 识别实际调度到该节点、且归属可证明的 Task，写入一次性 `spec.drainRequests`；Task Agent 停止该 Task 的根工作负载并上报观测状态。

### 请求排空

- REST 端点：`POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/drain?namespace=<ns>`（管理员权限）
- 请求一个 `Drain` 操作，并将 `spec.unschedulable` 置为 true。若已存在未完成的 Drain，端点会复用其 operation ID，通过 `operationId` 返回，且不再追加操作；因此 UI 重试和并发重复请求会收敛到同一个操作。只有现有 Drain 全部完成后，才会创建新操作
- Gateway 将 `spec.operations` 限制为最多 32 条。达到上限后，需要创建新操作的请求返回 `409 Conflict`；复用未完成 Drain 的幂等重试仍然成功。请求新的 Drain 前，请通过 **undrain** 或 **recover** 清理已完成操作
- `spec.operations` 中的每一条都必须带非空的 `id`，且 `type` 只能是 `Drain` 或 `EnterMaintenance`。其他取值由 API Server 直接拒绝，因此格式不合法的操作根本不会进入控制器、被静默忽略
- 对于节点上仍有 Pod 的每个 Task，Agent 会在其 `spec.drainRequests` 中记录一条请求；Task Agent 停止该 Task 的根工作负载并上报 `WaitingForReschedule`。Agent 为每个 Task 最多写入 32 条 DrainRequest；达到上限后，重复记录已存在的请求仍是成功的空操作
- `spec.drainRequests` 是 Node 当前 Drain 操作的投影，而非永久的用户期望状态。当 Drain 操作通过 **undrain** 或 **recover** 从 `spec.operations` 移除后，Agent 会删除对应请求；但被排空停止的 Task 不会自动恢复运行：Node Controller 写入的停止标记会让 Task 保持 suspended，直到运维显式启动其 Job（或取消该 Task 的 suspend）。删除 Node 时会同时释放请求并清除停止标记，因此 Agent 离线或 Node 对象已删除都不会让 Task 永久停摆
- 删除 Node（`DELETE /api/v1/rlinf.io/v1alpha1/nodes/{name}`）时，会先从受影响的 Task 中释放指向该节点的 `spec.drainRequests`，再删除 Node 对象；因此即使 Node Agent 离线，直接删除 Node 也不会让 Task 永久停摆
- `spec.drainRequests` 仅由 Node Agent 写入。Job/Workflow 的 Task 模板中携带的该字段在 Job controller 创建 Task 时会被忽略，因此复制或恢复 Job 不会把历史 Drain 请求带入新的 Task
- Node Controller 在持久暂停受影响的 Task 并记录排空停止标记后，会将已完成的 Drain 从 `spec.operations` 移除。Node 保持 cordon，Task 保持停止，直到显式启动其 Job（或取消 Task 的 suspend）；移除操作不会重新触发排空或启动工作负载

### 观察排空进度

Node Controller 将每个 Drain 操作的有界进度写入 `status.drainOperations`：

| 字段 | 含义 |
|------|------|
| `operationID` | Drain 操作的 ID，与 `spec.operations[].id` 对应 |
| `waiting` | 已针对当前 generation 上报 `WaitingForReschedule` 的 Task 数量 |
| `blocked` | 尚未上报当前 generation 观测，或上报 `Blocked` 的 Task 数量 |
| `completed` | 该操作是否可视为完成 |

- 至少有一个 Task 收到该操作的 DrainRequest 时，仅当 `blocked=0` 才将 `completed` 置为 true；`waiting` 不计入阻塞，因为对应根工作负载已经停止运行
- 还没有 Task 收到 DrainRequest 时，Node Controller 参考 Agent 上报的 `status.activeWorkloads`：Agent 尚未上报工作负载快照时不完成；`RLarkManaged=0` 视为节点上确实没有 RLark 工作负载；`RLarkManaged>0` 说明 Agent 尚未发出请求
- `Draining` Condition 的 reason 表达整体状态：`DrainRequested`（True，等待 Task 观测）、`DrainBlocked`（True，仍有阻塞的 Task）、`DrainComplete`（False，全部完成）、`NoDrainRequest`（False，没有 Drain 操作）
- `status.phase` 在存在未完成 Drain 操作时为 `Draining`；完成后回落到 `Cordoned`，因为排空同时把 `spec.unschedulable` 置为 true
- Task 侧：`spec.drainRequests` 是 Node Agent 写入的一次性请求（含 `operationID`、`nodeUID`、`nodeName`）；`status.drainRequests` 是 Task Host 的观测。`WaitingForReschedule` 表示根工作负载已经停止、正在等待重新放置，并不表示任务已经迁移到其他节点

```bash
# Node 侧的排空进度
kubectl -n <agent-namespace> get nodes.rlinf.io <name> \
  -o jsonpath='{.status.drainOperations}'

# Draining Condition
kubectl -n <agent-namespace> get nodes.rlinf.io <name> \
  -o jsonpath='{.status.conditions[?(@.type=="Draining")]}'

# Task 侧的排空请求与观测
kubectl -n <agent-namespace> get tasks.rlinf.io <task> \
  -o jsonpath='{.spec.drainRequests}{"\n"}{.status.drainRequests}'
```

### 结束排空（undrain）

- REST 端点：`POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/undrain?namespace=<ns>`（管理员权限）
- 移除 `spec.operations` 中所有 Drain 操作，保留 `EnterMaintenance`；不会把 `spec.unschedulable` 置为 false
- 幂等：节点没有 Drain 操作时直接返回当前对象，不做修改
- 实际效果：undrain 只移除管理面的 Drain 期望状态并释放 `spec.drainRequests`，不会让被排空的 Task 自动恢复运行，也不会触发自动重调度。Node Controller 写入的 `NodeDrainStoppedAnnotation` / `NodeDrainSuspendedAnnotation` 会保留，Task 保持 suspended，直到运维显式启动其 Job（或取消该 Task 的 suspend）
- 释放请求后，节点仍保持 `spec.unschedulable=true`。需要任务回到该节点时，请继续执行 **uncordon** 或直接 **recover**，然后显式启动对应的 Job；需要任务迁移到其他节点时，先确认集群容量、nodeSelector 和污点约束，再启动 Job

### 排空后的节点恢复

#### 恢复调度（Resume Schedule）

- REST 端点：`POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/uncordon?namespace=<ns>`（管理员权限）
- 直接将 Spec 的 `unschedulable` 改为 false 只改变调度意图，不等价于此接口取消 Drain 操作的效果。
- 将 `spec.unschedulable` 置为 false，节点恢复接受新工作负载
- 会移除 `spec.operations` 中所有 Drain 操作（保留 `EnterMaintenance`），并释放对应的 `spec.drainRequests`；但被排空停止的 Task 不会自动恢复运行，其 `NodeDrainStoppedAnnotation` / `NodeDrainSuspendedAnnotation` 会保留，需显式启动其 Job 才会恢复
- 需要同时清除 cordon 标记和 EnterMaintenance 等运维操作时，请使用下方的 **一键恢复** 端点
- 恢复调度前请确认节点健康

#### 暂停调度后的一键恢复（Recover）

- REST 端点：`POST /api/v1/rlinf.io/v1alpha1/nodes/{name}/recover?namespace=<ns>`（管理员权限）
- 组合恢复操作：移除 `spec.operations` 中所有 Drain 和 EnterMaintenance 操作，同时将 `spec.unschedulable` 置为 false
- 被排空停止的 Task 不会随 recover 自动恢复运行：停止标记会保留，需显式启动其 Job 才会恢复
- 幂等：如果节点已处于调度状态且没有待处理的排空操作，端点会直接返回成功而不修改对象
- 典型运维流程：暂停调度（Pause Schedule）→ 排空任务（Drain）→ 硬件/软件修复 → **一键恢复**

## 取消纳管节点

只要任一 Task 的 `status.observedNodes` 仍包含该节点，取消纳管会被拒绝并返回 `409 Conflict`，两个入口行为一致：

- `DELETE /api/v1/rlinf.io/v1alpha1/nodes/{name}?namespace=<ns>`（管理员权限）——删除管理面 Node CR
- `POST /api/v1/data-plane-nodes/{agent_id}/nodes/{node_name}/unmanage`（管理员权限）——移除数据面 Kubernetes Node 的 `rlark.io/enabled` 标签，Agent 停止上报该节点

请先排空节点，等待任务全部迁移或停止（`Draining` Condition 的 reason 达到 `DrainComplete`）。拒绝响应列出仍在节点上的 Task 名。取消纳管前需将管理 Node 暂停调度（`spec.unschedulable=true`），包括 Agent 未连接的节点。范围与实例前提以 [API 参考](../api/reference.md) 为准。

在**集群列表**打开集群，进入**节点管理**。未纳管节点区域会区分集群没有 Kubernetes
节点和所有节点均已纳管。获取清单失败时，检查集群 Agent 连接和列出、读取、修改节点的权限。
如果无法确认标签是否变更，先刷新清单核对，再决定是否重试。

离线节点也要先选择**暂停调度**。暂停调度且 `status.activeWorkloads.rlarkManaged` 为零时，
控制台允许选择**取消纳管**。该计数不含系统 Pod。API 还会独立检查 Task 观察结果，
仍有任务时返回 `409 Conflict`。

删除入口会在删除 CR 前释放受影响的 Task 中指向该节点的 `spec.drainRequests`，因此即使 Node Agent 离线、无法再 reconcile 该节点，这些 Task 也能恢复运行。作为最后兜底，控制面会为每个 Node 添加 `rlark.io/node-drain-request-cleanup` finalizer：若通过其他路径（例如 `kubectl delete`）删除节点，该 finalizer 会在删除完成前执行同样的释放逻辑，不依赖 Gateway 或 Node Agent 在线。

通过移除标签入口取消纳管时，Agent 会停止上报该节点，并在一个确认周期（约 30–36 秒；扫描间隔带最多 20% 抖动，避免同时重启的 Agent 同步发起管理面 List 请求）后删除管理面 Node CR。如果本地 Kubernetes Node 完全消失，Agent 会等待约两分钟再删除 CR，避免把同名重建的 Node 误判为已移除。只有 Agent 至少成功上报过一次的 CR 才会被删除，且 Agent 不会清除其他控制器添加的 finalizer；如果对应控制器未运行，CR 会停留在 `Terminating`，直到该控制器完成清理。

## 节点标签与管理元数据

管理员描述使用管理属性编辑器；持续后端维护及受支持的单次原生编辑使用数据面元数据分区。
元数据表格提供搜索、标签／注解切换，以及支持每页数量选择的共享分页。Docker/Raw 不支持的
单次编辑／删除，以及已持续维护键上的单次操作保持可见、置灰并说明原因；受管键使用编辑维护值
或取消维护，系统键只读。节点列表操作及忙碌提示区分 namespace/name，本地结果不会套用到替换
UID 的节点。排空响应未返回更新对象时重新读取，不在前端编造操作记录。
维护反馈翻译已知状态，悬停保留机器值，未知状态原样显示。缺失反馈明确标记为尚未上报，
不视为成功。控制台同时显示标签和注解两类反馈摘要及 `observedAt`；当前状态要求
`observedGeneration`、`desiredRevision` 匹配，`Applied` 还要求 `appliedRevision` 匹配且
观察时间有效。旧 generation 或错误 revision 的反馈标记为过期，不显示为当前成功。
单次编辑、删除或持续维护写入结果不确定时不会自动重试：编辑器保留草稿与错误上下文，
要求先重新读取并核对 Node，再由用户显式提交；丢弃不确定警告前需要确认。重新读取会以最新
Node 作为下一次比较基线：若确认持续维护或取消维护意图已经生效，编辑器会关闭并刷新，不再
提供重复提交；否则允许用户显式再次提交。本地校验或预检失败不会把写入结果标记为不确定。
浮动面板操作区位于可滚动表单／预览区域之外。
直接 API 客户端通过 Spec 或对应转发路由提交，单次原生编辑
使用 relay。各 map 及其[写入边界](../api/reference.md)以 API 参考为准，不要把后端
观察值当作管理员配置。手工清理前先调查归属不明确的历史管理元数据；自动发现
不会自动规范化它们。不要删除底层 ownership 记录来绕过
HTTP 409；从 Spec 释放期望键并等待调谐，或检查实例冲突。

发现或清理报告实例冲突时，等待新观察并检查同名重建，不要使用旧证据强制删除。
清理机制与重试边界见
[Node 包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/node/README.md)。

Docker/Raw 的观察是 Agent 私有状态，不是 Docker 或容器元数据，也不是容器或进程的
labels/annotations；控制台在元数据编辑器中标注该来源。不要在管理属性或 Node annotations
中存放凭据、私钥或其他秘密：注解不会按 Secret 保护，有权读取管理 Node 的主体也能读取
数据面观察。

### 持续维护数据面 annotations

通过管理 API 设置 `spec.nodeAnnotations`，然后检查
`status.nodeAnnotationsStatus` 和 `status.observedNodeAnnotations`。
`Applied` 结果必须匹配当前 generation 和期望 revision。字段校验和保留域
定义见 [API 参考](../api/reference.md)。管理员元数据编辑器不设置该字段；
分类、城市和硬件型号仍写入 `metadata.annotations`，不会自动下发。
数据面 annotations 不是 Kubernetes 调度 labels。

反馈表示期望注解非法时，应修正 Spec 中的键或缩减期望载荷，不要删除 ownership
记录绕过校验。Ownership 冲突则需要调查后端归属。后端写入失败（包括原生
注解总容量限制）仍会重试，不意味着可以删除外部 annotations。
原因分类见 [API 参考](../api/reference.md)。

例如，使用管理 kubeconfig 操作已有 Node：

```bash
kubectl patch nodes.rlinf.io node-a -n rlark-cluster-a --type=merge \
  -p '{"spec":{"nodeAnnotations":{"example.com/note":"maintenance window"}}}'
kubectl get nodes.rlinf.io node-a -n rlark-cluster-a -o json \
  | jq '{desired: .spec.nodeAnnotations, observed: .status.observedNodeAnnotations, application: .status.nodeAnnotationsStatus}'
# 释放一个已拥有的键，不删除其他 writer 的原生 annotations。
kubectl patch nodes.rlinf.io node-a -n rlark-cluster-a --type=merge \
  -p '{"spec":{"nodeAnnotations":{"example.com/note":null}}}'
```

Kubernetes 保留外部 annotations，即使值相同也不接管。已拥有值被外部改动
会阻止落实和删除；调查归属并显式恢复最后一次拥有的值后再重试。
底层写入或发布失败会在重启后从当前状态重试。删除管理 Node 不会清理原生
Node annotations；不同 UID 的重建对象不会继承 ownership。机制见
[Node reconciler](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/node/README.md)
和 [Docker/Raw 恢复](node-service-access.md)。两种路径都不启用执行能力。

Kubernetes 上标签／注解落实或反馈失败不会跳过 Task 排空／释放及暂停／恢复
调度标签同步。每个步骤使用当前 Node 状态，失败会重试，已成功的效果不回滚。
共享 API 不可用、Node 消失／实例替换或 Agent 关闭仍可能阻止推进。
失败隔离机制见上面链接的 Node reconciler。

### 删除后的后端元数据残留（Kubernetes）

管理 Node 是 RLark 中的节点记录，原生 Kubernetes Node 是另一个对象。
删除前者不会清掉后者的标签和注解。ownership 记录相当于“RLark 写过哪些键”的凭据，
不是新管理 Node 可以接管这些键的许可。核实记录中的实例和键值前，应保留这份凭据。
没有自动清理孤立 ownership 的流程或 Gateway 恢复接口；以下步骤需要运维人员直接
访问数据面 API。后端失联时应推迟清理，不能把管理记录删除成功当作后端已清理。

删除管理 Node（包括删除 Cluster 导致的删除）不会清除原生 Node 的 labels、
annotations 和 ownership 记录。同名重建的管理 Node 使用新 UID，不继承旧记录；
应用反馈为 `Conflict / LabelOwnershipConflict` 或
`Conflict / AnnotationOwnershipConflict`，重试不能自行解除旧 ownership。
记录存放于原生 annotations `rlark.io/node-labels-owner` 和
`rlark.io/node-annotations-owner`，其 `labels`／`annotations` map 列出拥有的键和
最后写入值。不要按前缀删除，也不要只删除记录而保留新期望需要拥有的键。

计划删除前先清空两个期望 map，等待匹配当前 generation 和 revision 的应用反馈，
并在原生 Node 确认拥有键及记录已释放，再删除管理 Node。Spec patch 成功不等于
后端清理完成。

管理 Node 已删除／重建时：

1. 暂停相关 Agent 和其他 metadata writer。保留旧管理 UID，核对记录的 Namespace
   和原生 UID。记录损坏、归属不明确或值已被外部修改时停止并调查，不强制清理。
2. 使用数据面 kubeconfig 获取原生 Node，每次只为一个记录构造条件补丁。参数是
   已核实的旧 Namespace 和管理 UID，不是重建对象的新 UID：

```bash
umask 077
kubectl --context <data-plane-context> get node <native-node-name> -o json > node-before.json
python3 - node-before.json rlark.io/node-labels-owner <old-agent-namespace> <old-management-uid> > cleanup.json <<'PY'
import json, sys
node = json.load(open(sys.argv[1]))
key, namespace, uid = sys.argv[2:]
field = {"rlark.io/node-labels-owner": "labels",
         "rlark.io/node-annotations-owner": "annotations"}[key]
raw = node["metadata"]["annotations"][key]
record = json.loads(raw)
if not (record["version"] == 1 and record["namespace"] == namespace
        and record["nodeUID"] == uid and record["backendUID"] == node["metadata"]["uid"]):
    raise ValueError("ownership identity mismatch")
owned = record[field]
if not isinstance(owned, dict):
    raise ValueError("invalid ownership map")
def escape(value):
    return value.replace("~", "~0").replace("/", "~1")
patch = [{"op": "test", "path": "/metadata/uid", "value": node["metadata"]["uid"]},
         {"op": "test", "path": "/metadata/resourceVersion", "value": node["metadata"]["resourceVersion"]},
         {"op": "test", "path": "/metadata/annotations/" + escape(key), "value": raw}]
current = node["metadata"].get(field, {})
for name, value in owned.items():
    if not isinstance(name, str) or not isinstance(value, str) or not name:
        raise ValueError("invalid owned key or value")
    domain = name.split("/", 1)[0] if "/" in name else ""
    if name == "skip-sync" or any(domain == reserved or domain.endswith("." + reserved)
                                  for reserved in ("rlark.io", "kubernetes.io", "k8s.io")):
        raise ValueError("reserved owned key: " + name)
    if name in current:
        if current[name] != value:
            raise ValueError("externally changed key: " + name)
        path = "/metadata/" + field + "/" + escape(name)
        patch.extend([{"op": "test", "path": path, "value": value},
                      {"op": "remove", "path": path}])
patch.append({"op": "remove", "path": "/metadata/annotations/" + escape(key)})
print(json.dumps(patch))
PY
cat cleanup.json
kubectl --context <data-plane-context> patch node <native-node-name> --type=json --patch-file cleanup.json
```

3. 应用前检查补丁：它只删除已确认归属且当前值仍匹配的键及该 ownership 记录。
   UID、版本或值检查失败时重新读取并调查，不得移除检查来强行执行。
4. 如需处理 annotations，重新获取快照，用 `rlark.io/node-annotations-owner` 重复。
   重启 Agent，检查当前 generation 的反馈，保留其他 metadata。需要原生 Node
   写权限；这不是 Gateway relay 操作或自动接管。

Docker/Raw 使用私有文件而非原生 Node metadata，恢复边界见[节点服务接入](node-service-access.md)。

### 持续维护数据面 labels

- 自定义后端 labels 可用于原生 node selector；描述键的独立匹配规则以 API 参考为准。
- 持续自定义标签通过管理 API 写入 `spec.nodeLabels`，检查 `status.nodeLabelsStatus`
  和实际观察标签后才能认为落实成功。字段语义见 [CRD 参考](../reference/crd.md)。
  无效意图保留原标签；所有权冲突需调查，不能覆盖外部键。
- Kubernetes 标签归属和重试机制见
  [Node 调谐包](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/node/README.md)。
  Docker/Raw 私有持久化与恢复见[节点服务接入](node-service-access.md)，都不授予执行。
- 管理员节点详情使用**概览／管理属性／数据面元数据**分区。管理属性在浮动面板中
  编辑，只写明确修改的管理面注解。清空保存空字符串；分类写规范布尔值，包括 false，
  不删除历史元数据。数据面元数据分别展示 `spec.nodeLabels`／`spec.nodeAnnotations`
  期望值、观察值和应用反馈，系统保留键只读。**持续维护**写持久意图；**取消维护**
  移除意图并请求按归属清理，不是保留当前底层值。Kubernetes 未维护的键可使用
  **单次编辑**或**删除**，分别调用 `patch-labels`／`patch-annotations`，不修改 Spec。
  Docker/Raw 只提供持续维护。提交后需检查当前 generation 的反馈及观察状态。
  控制台在写 Spec 前重读实例身份并检测变化，不接管归属冲突，也不提供恢复 API。
  请求限制与归属边界见 [API 参考](../api/reference.md)。

列表多选后显示**批量设置**，打开浮动面板。仅修改已启用的管理属性，清空保存显式
空值。**预览变更**展示目标节点和前后值，随后**确认应用**。保存前按 UID 重读并核验每个目标，逐节点显示结果，不提供跨节点事务；重试
只针对失败节点，不重复成功写入。并发变化要求关闭面板后基于刷新状态重新打开。
请求进行中禁用关闭。未提交修改阻止应用内导航，需先关闭或取消编辑；取消前提示
确认丢弃修改。
写入完成后响应失败时，重试先重读目标，已匹配的值视为完成，不重复发送同一补丁。
浏览器前进／后退遵循同一保护。周期刷新失败时保留最近加载的节点和编辑草稿，并显示错误。
管理员节点链接包含命名空间和名称；历史名称链接仅在可见节点唯一匹配时解析，存在歧义时
需从列表选择明确范围的节点。

### 一次性原生元数据编辑

一次性编辑注解需使用管理员 token 和管理面 Node 所在命名空间，替换以下示例变量：

```bash
curl --fail-with-body -X PATCH \
  "$GATEWAY/api/v1/rlinf.io/v1alpha1/nodes/$NODE/patch-annotations?namespace=$NAMESPACE" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"annotations":{"example.com/note":"Maintenance window","example.com/empty":"","example.com/obsolete":null}}'
```

空字符串保留键，`null` 删除键。成功表示原生 patch 已完成，
`status.observedNodeAnnotations` 的同步可能滞后。遇到冲突先重读；转发结果不确定时，
重试前检查原生状态。Gateway 和 Agent 需安装匹配版本；不支持注解转发的 Agent
会拒绝请求。Docker、Raw 和 NodeOnly 不支持此转发。

数据面元数据编辑器将保留键设为只读，只提交选中的自定义键。
不要删除系统键或 ownership
记录来让编辑器成功。请求限制以 [API 参考](../api/reference.md)为准。

### 编辑管理员元数据

管理员在管理后台节点的管理属性分区编辑这些元数据。批量编辑从列表多选进入，只启用需要修改的字段；未启用字段保持原值，清空保存显式空字符串。管理属性包括物理位置、区域（`rlark.io/region`）、GPU 型号、设备型号和分类；节点可同时属于多个分类，并同时具有 GPU 型号和具身设备型号。Agent 刷新 Kubernetes 自动发现状态时会保留这些注解。

有管理面覆盖值的字段提供**移除覆盖值**操作：确认后通过 Node merge patch
（`metadata.annotations[key] = null`）删除该注解，并恢复旧标签／观察值兼容读取；
这与清空为 `""` 不同，后者保留键并阻断回退。移除只修改明确字段并携带
UID／resourceVersion 前置条件。文本清空保存 `""`；分类编辑写全部三个规范布尔值，
未选择项保存 `"false"`，不删除历史值。管理 API 使用同一
[描述契约](../api/reference.md)，控制台描述显示和分组规则见
[集群与节点](../user-guide/clusters-nodes.md)。

### 业务工作区中的节点可见性

控制台可见性见 [Worker 与可见性](../user-guide/clusters-nodes.md)。分类和控制台
可见性不授予工作负载能力，也不绕过后端放置检查。

## 查看节点资源

在**集群列表 → 集群详情 → 节点资源**中，**任务数**按节点上有活跃 Worker 的任务去重统计。悬停在数字上可查看任务名称。回收节点前，请先停止或迁移活跃任务。任务数为空仍可能存在占用，能否回收以服务端校验为准。

打开管理后台 → 节点，查看和管理节点：

> **截图说明：** 截图来自示例环境，资源名称和数据仅供说明，实际环境会有所不同。

![节点详情](../../images/ui/first-login-node-detail.png)

节点详情包括：
- 调度状态（可调度 / 已暂停调度），与连接和就绪状态独立
- 连接与就绪 Condition，以及 Agent 上报的活动工作负载摘要
- 管理 API 或审计集成已记录时的暂停调度操作时间和操作人
- 节点类型、接入形态、操作系统、架构
- Agent 版本
- 资源使用情况：CPU、内存、磁盘、GPU 和具身设备资源
- 控制器写入的 `ResourcePressure` 为 `True`、Agent 上报 `status.diskPressure=true`，或监控的文件系统使用率达到 90% 时显示磁盘提醒。任务 Worker 列表的节点列使用同一条规则，因此同一个节点在两处结论一致。该提醒仅用于展示；仅由 90% 采样触发的提醒不会改变节点的 `Schedulable` 判定。
- 节点上运行中的关联任务

上报数值的推导方式：

- CPU、内存和 GPU 占用量按已绑定到该节点且未终态 Pod 的 Kubernetes `resources.requests` 汇总。它表示调度器已预留的资源，而不是 metrics-server 的实时硬件利用率。
- Node 能力快照只包含节点本地观测：选定的运行时及版本、原生 `hostNetwork` 支持，以及 Kubernetes 扩展资源。每个扩展资源的 `count` 来自 Node capacity，`available` 是 allocatable 减去未终态 Pod 已预留的 requests；它不是物理设备健康信号。集群级 StorageClass、跨集群路由、服务暴露和远端操作路径不会由 Node 快照声明。
- 磁盘数据单独来自 kubelet Stats Summary：Agent 汇总 nodefs 与独立 imagefs，并在二者指向同一文件系统时避免重复计算。管理后台展示真实的已使用、总量和剩余容量。
- 详情页列出该节点上的每个 Worker 及其所属 Job、角色、IP、资源申请和运行状态。

## 通过 UI 操作

管理后台 → 节点 → 选择节点 → 切换调度状态或编辑标签。

## 通过 API 操作

```bash
# 暂停调度：暂停向该 RLark Node CR 调度新任务。必须明确 namespace，避免误操作 Kubernetes 内置 Node。
kubectl -n <agent-namespace> patch nodes.rlinf.io <name> --type merge \
  -p '{"spec":{"unschedulable":true}}'

# 恢复调度：恢复向该 RLark Node CR 调度新任务
kubectl -n <agent-namespace> patch nodes.rlinf.io <name> --type merge \
  -p '{"spec":{"unschedulable":false}}'

# 设置节点类别（写入 RLark Node CR 的 Annotation）
kubectl -n <agent-namespace> annotate nodes.rlinf.io <name> \
  rlark.io/node-category-cloud=true

# 按类别列出 RLark Node CR（Annotation 不能用于 label selector）
kubectl -n <agent-namespace> get nodes.rlinf.io -o json \
  | jq -r '.items[] | select(.metadata.annotations["rlark.io/node-category-cloud"]=="true") | .metadata.name'
```

`status.phase` 仅为运维概览。放置工作负载前，必须要求控制器写入的 `Schedulable=True` Condition 和兼容的 `status.capabilities`；Node Controller 依据 `spec.unschedulable`、`AgentConnected`、`Ready` 和 `ResourcePressure` 计算 `Schedulable`，Job Scheduler 与控制台都消费该 Condition。不得仅根据 Phase 或单个 Condition 调度。处于暂停调度状态的 Node 仍可保持连接和就绪。`Degraded=True` 用于提示资源压力或能力异常，供管理员定位；资源压力不会使 Node 失去 `Ready`，但 `ResourcePressure=True` 会使 `Schedulable=False`，该 Node 不参与新任务放置，已有工作负载继续运行。`KubernetesCordoned` 是观测而非决策：它反映 Agent 观测到的本地 Kubernetes Node `spec.unschedulable`，RLark 从不写入该字段。`KubernetesCordoned=True` 表示节点在 RLark 之外被 cordon，Kubernetes 调度器已排除该节点上的所有 Pod；此时 `Schedulable` 仍为 `True`，因为本平台自身的调度意图未变。
