# Docker / Raw 节点服务接入（开发中）

## 支持范围

Linux Docker/Raw 主机进程支持认证节点管理和持久标签／注解，**不支持任务执行**。
不支持 cluster、embedded、managed 组合、镜像预拉取、业务终端、SSH 管理或
远程 Agent 发布。不需要本地 Kubernetes、containerd 或 NodeServer；控制面
仍需要 Kubernetes 兼容管理 API。

使用外部进程监督器。通过主机／网络策略保护本地健康端点：它们不是认证管理
API。多主机、完整 HA、已部署 Kubernetes 角色回归仍未完成验收；隔离单机的
协议／部署证据不能证明这些能力。

## 1. 选择集群范围

独立服务使用显式 `NodeOnly` 管理形态，Docker 与 Raw 可共享范围。旧 Cluster
缺省字段时属于 `ClusterAgent`，拒绝节点服务接入；Kubernetes Agent 要求
ClusterAgent。形态与运行时独立，不自动转换。字段与状态定义见
[CRD 参考](../reference/crd.md)，控制台解释见[集群与节点](../user-guide/clusters-nodes.md)。

**创建集群**页面仅生成标有**尚未创建**的 NodeOnly 清单，不安装 Agent 或签发
广泛 Kubernetes 凭据。在管理 API 应用，或由首次认证接入创建新范围。
示例为 `client_id=lab`、逻辑租户 `default`：

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Cluster
metadata:
  name: rlark-lab
  labels:
    rlark.io/tenant-id: default
spec:
  agentNamespace: rlark-lab
  managementMode: NodeOnly
```

其他租户需修改标签并签发匹配 `tenant_id` 的凭据。`client_id` 使用小写 DNS
标签，拼接 `rlark-` 后 namespace 不超过 63 字符。不要预创建匿名或无归属 Node。

## 2. 为每个节点签发凭据

授权管理员使用经过认证的 Server `POST /api/core/v1/certificates/issue`，不使用 Gateway 的
Kubernetes Agent 签发流程：

```json
{"profile":"node-service","node":{"clusterID":"lab","nodeID":"machine-a","runtime":"Docker"}}
```

裸机使用 `Raw`。可选 `node.tenantID` 默认 `default`，独立于 namespace 放置。
妥善保存私钥；换证书保留集群 ID、节点 ID、运行时和租户，hostname／地址不是
身份。该角色不授予 Task、Secret 或 namespace 级 Kubernetes Agent 权限。

## 3. 启动 Agent

```bash
agent --mode=node --agent-type=docker \
  --server-address=https://server.example:8443 \
  --ca-cert=/etc/rlark/ca.crt \
  --client-cert=/etc/rlark/node.crt --client-key=/etc/rlark/node.key \
  --node-state-dir=/var/lib/rlark/agent
```

相同字段可通过启动 v1 YAML 的 `options`、`check-config` 与脱敏 `print-config`
使用，参见[配置参考](../reference/configuration.md)。状态目录归 Agent 的 OS
用户所有，权限 0700。Docker 探测默认关闭；显式配置
`--docker-endpoint=unix:///path` 才进行只读版本探测，成功不启用执行。

## 4. 观察与管理

首次受控认证接入登记 Node，无须预创建。竞争实例被拒绝；崩溃实例可能让替换
等待最多 60 秒加重试。分别检查连接、服务健康、后端探测和标签／注解落实。超过
30 秒的报告不能证明服务健康。NodeOnly 的 Cluster Agent 连接为**不适用**；
健康集群仍不具备执行就绪，未知库存／业务不是零容量／负载。
Docker/Raw Node 没有容量或可分配资源观察时，设备摘要显示“设备信息未上报”。

持久意图和现有单次编辑流程见[节点标签与元数据](nodes.md)。调度开关只保存意图。
控制台禁用 Docker/Raw 后端标签编辑，控制面管理员元数据仍可编辑。
后端持久 labels／annotations 通过 API 管理，不在控制台开放编辑。
不提供 drain／recover／unmanage 和业务动作；直接 API 保存的不支持操作报告
验证无效而不执行，移除后检查当前 generation 的验证结果。混合运行时批量动作
报告各节点部分成功，不是事务成功。

## 恢复与安全

Kubernetes 的 `sidecar-containers` 选项仅用于 cluster 角色。Docker/Raw 节点服务
拒绝 CLI 或 v1 YAML 中显式设置的值，包括 `auto`；启动不探测 Kubernetes Runtime
能力，也不启用工作负载 sidecar。

### 删除 Node 后的状态残留

这些文件是 Agent 私有的元数据状态，不是 Docker 容器标签或工作负载数据。
删除管理 Node 不表示应擦除文件。UID 冲突表示 Agent 无法证明新记录拥有旧状态，
因此停止应用以避免误接管。恢复是本地人工操作，不会自动接管，也不是 Gateway 操作。
无法核实旧身份时，保留文件并先排查，不要直接用替换状态重启。

Docker/Raw 的私有 `node-labels.json` 和 `node-annotations.json` 绑定管理 Node UID。
删除／重建管理 Node 不删除文件；新 UID 的反馈为
`Conflict / LocalStateIdentityConflict`，需要显式处理不兼容文件。停止 Agent，核实
旧身份和 UID，安全备份私有状态，仅移走已确认不兼容的文件，再重启。不要改写 UID
来接管旧状态，不要无故重置另一个文件，不要暴露备份中的 metadata；新 Node 的 Spec
提供期望状态。Kubernetes 使用原生 ownership annotations，条件清理流程见
[后端元数据残留](nodes.md)。

### 接入与升级边界

- Server 启动等待 Cluster watch 缓存同步。常规请求缺少范围观察时报告不可用，
  应重试而非删除 Node。租户、形态、生命周期和实例变化通过直连 API 读取核对。
  重复 Namespace 范围在 watch 观察后被拒绝，并非创建时的原子校验；运维必须避免
  Cluster 范围重叠。查询与吊销存储的负载边界见
  [Server 实现合同](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md)。

- 在部署发送 annotation 报告的 Agent 前，先部署支持这些字段的管理 CRD 和
  Server。不识别这些协议字段的 Server 会按未知输入拒绝请求。支持注解的
  Server 接受缺少注解字段的旧报告，但旧报告不能证明注解落实或观察新鲜度。
- 范围／形态／租户／身份不匹配时，修正权威配置后重启。Server 不接管外部
  Node，也不在同名 Cluster 重建后授权旧 Node；摘牌集群先由授权管理员恢复。
- 迁移旧 Docker/Raw 范围前，确认归属且没有 Kubernetes Agent／业务，停止
  Agent，显式 patch `spec.managementMode: NodeOnly` 后重启。不能为绕过拒绝
  转换运行中的统一管理集群；这不是事务性在线转换，也不立即拆除既有隧道／
  直连 Kubernetes token。
- 权限拒绝及撤销／过期凭据会停止 Agent；配置有效替换凭据并使用外部监督器。
  持久多 Server 撤销需要共享配置的存储；没有存储时只是 Server 本地撤销，
  不保证重启后持久有效。
- 损坏或外部身份的标签／注解状态阻止落实。调查后才能显式移走不兼容状态，不要
  强制覆盖。意图无效或超过本地状态限制时保留原元数据。标签文件和注解文件
  相互独立；修复其中一个不重置另一个的 ownership。缺少观察不代表底层为空。
- `--metrics-bind-address=0` 关闭本地健康／指标监听。监听失败退出进程；正常
  关闭只结束自己的会话。

实现细节见 [Server 接入与会话](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md)、
[Agent 持久化与监督](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md) 和
[Cluster 健康调谐](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/controllermanager/cluster/README.md)。
