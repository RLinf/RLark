# CRD 参考

> **生成说明：** 完整英文参考由 `api/config/crd/bases` 中的 CRD manifests 自动生成，请勿手工修改；应运行 `make generate-crd-schema-docs` 重新生成。本中文页是人工维护的概要。

本页说明由 kcp/Kubernetes API Server 提供的底层 Kubernetes CRD API，而不是 RLark Gateway HTTP API。Gateway 仅暴露其中一部分资源操作，并增加日志、镜像、存储、证书等路由；其准确边界参见 [Gateway API 参考](../api/reference.md)。

## 资源与作用域

Docker/Raw node-only 服务接入仍为开发中合同：`Node.status.nodeServiceSessionID`
由 Server 拥有，是与 Lease 对齐的观察发布摘要栅栏，不是凭据或执行授权。
`agentService`、`backendObservation`、`nodeLabelsStatus` 与 `nodeAnnotationsStatus`
分别描述服务、后端、标签落实和注解落实；缺省/过期不是成功。
`spec.nodeAnnotations` 是底层注解期望，`status.observedNodeAnnotations` 是独立
观察；控制面 `metadata.annotations` 不从底层导入。Kubernetes 写原生 Node，
Docker/Raw 将这些元数据持久化到 Agent 私有状态，元数据管理不会启用任务执行。完整字段与边界见
[英文 CRD 参考](../../reference/crd.md)。`Cluster.status.connectedNodes` 与执行就绪数
独立。`Cluster.spec.managementMode` 枚举为 `ClusterAgent`、`NodeOnly`，缺省一律
按旧 Kubernetes 统一管理模式 `ClusterAgent` 读取，不从运行时推断。`NodeOnly`
可混合 Docker 与 Raw；接入形态不匹配由 Server 拒绝。其 `AccessReady` 和
`healthyServiceNodes` 汇总新鲜节点服务，Phase 表示管理健康而非执行就绪，
`Ready=False`、`readyNodes=0`，Cluster Agent 为不适用。
详见 [节点服务接入](../admin-guide/node-service-access.md)。

当前 `rlinf.io/v1alpha1` CRD 包括：

| 资源 | 作用域 |
|------|--------|
| `addons` | Namespaced |
| `clusters` | Cluster |
| `domains` | Cluster |
| `domainpeers` | Namespaced |
| `jobs` | Cluster |
| `nodes` | Namespaced |
| `pods` | Namespaced |
| `tasks` | Namespaced |
| `universalpods` | Namespaced |
| `workflows` | Cluster |

底层 CRD API 遵循 Kubernetes 资源语义，可包含列表、创建、读取、替换、Patch、删除、集合删除及 status 子资源等操作。是否支持某个字段或操作，以当前 CRD manifest 和生成结果为准。

状态阶段枚举中，`Pod.status.phase` 支持 `Pending`、`Running`、`Succeeded`、`Failed`、`Unknown`；`Node.status.phase` 支持 `Registering`、`Online`、`Degraded`、`Offline`、`Cordoned`、`Draining`；`Cluster.status.phase` 支持 `Online`、`Offline`、`Downgraded`、`Cordoned`、`Draining`、`Delisted`；`Node.spec.agentType` 支持 `Kubernetes`、`Docker`、`Raw`。

Gateway 不会原样透传这套完整 API：它实际只开放部分资源和方法，且没有 collection delete（集合删除）或 `/status` 路由；因此不能根据本页推断 Gateway 存在同名接口。Gateway 的准确路由边界请查阅 [Gateway API 参考](../api/reference.md)，完整字段和底层操作请查阅 [英文生成参考](../../reference/crd.md)。

## 生成来源与维护方式

CRD 类型定义位于 `api/rlark.io/v1alpha1/`，CRD manifests 和生成脚本位于 `api/` 下，生成的 Go client 位于 `api/kubeclients/`。精确字段、枚举、必填项和完整操作清单以英文生成参考为准：

- [完整英文 CRD Schema Reference](../../reference/crd.md)
- [Gateway API 参考](../api/reference.md)
- [核心概念](../concepts.md)

中文页刻意保持为可维护摘要，不手工复制完整生成内容；CRD 变更后应重新生成英文参考，并同步更新本页的资源清单与边界说明。

## UniversalPod 范围

UniversalPod 描述绑定单节点的期望容器组，Pod 描述观测到的实例。Docker 节点需单独启用执行预览。字段见[英文生成参考](../../reference/crd.md)，放置、清理及权限边界见 [API 参考](../api/reference.md)。
