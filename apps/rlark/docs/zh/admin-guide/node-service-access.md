# Docker / Raw 节点服务接入（开发中）

## 支持范围

Linux Docker/Raw 主机进程支持认证节点管理和持久标签／注解。Docker 可显式启用本机 UniversalPod 执行 preview；Raw 不提供任务执行。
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

管理控制台的**集群管理 → 创建集群 → 主机逐台接入（Docker / Raw）**通过 Gateway 创建空的
NodeOnly 范围。控制台创建显式使用逻辑租户 `default`，不从 namespace 推导租户，
也不提供租户输入字段。其他租户使用下方 API 流程。创建不会预建 Node、安装 Agent
或签发广泛 Kubernetes 凭据。打开创建的集群，在**接入管理**中签发节点凭据。
也可在管理 API 应用清单，或由首次认证接入创建新范围。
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

管理员可通过 Gateway 显式创建范围：

```bash
curl --fail-with-body -X POST "$GATEWAY/api/v1/clusters/node-service" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"cluster_id":"lab","tenant_id":"default"}'
```

使用受 HTTPS 保护的 Gateway 地址。此操作只创建 NodeOnly Cluster，不预建 Node、namespace
或部署 Agent。保留返回的 `data.uid`；已有 Cluster 摘要也提供 `uid`、`tenantId` 和逻辑
`clientId`。摘要 `id` 是集群路由使用的 Cluster CR 名称；`clientId` 仅由经过校验的规范
`rlark-<client_id>` `agentNamespace` 在不存在 `agentNamespaceConflict` 时派生。无法获得
或存在歧义的 `clientId` 会禁用控制台签发和材料读取，控制台不会从 `id` 推导；旧 Gateway
缺失该字段时只接受合法的规范 namespace 解析。已有名称或重叠范围会被拒绝，不自动接管。
响应不确定时先检查当前范围，再决定是否重新创建。控制台区分明确冲突／拒绝与不确定结果，
不会自动重试或接管已有范围。

## 2. 为每个节点签发凭据

创建在集群列表上的浮动面板中完成，不使用独立导航页面。关闭未完成表单需要确认；
两种接入方式都通过 `POST /api/v1/clusters` 提交显式 `management_mode`、集群 ID 和租户，
创建不签发凭据。`/clusters/node-service` 保留为仅创建 NodeOnly 的兼容路由。
创建结果、部署材料与连接观察分别展示。

管理员在集群详情中选择**接入管理 → 添加接入凭据**，输入稳定 Node ID 并选择
Docker 或 Raw。请求使用 Gateway 返回的逻辑 `clientId`、当前 Cluster UID 和租户，
不使用可编辑的身份字段或从 namespace 推导的租户。集群身份缺失或范围冲突时禁用签发和
已有材料读取。浮动面板以默认遮罩的文本交付 CA、证书与私钥，支持显式显示／隐藏，并提供
标注为**复制原文（含秘密）**的复制按钮。即使文本隐藏，复制也会复制实际秘密而非隐藏
占位文本，因此按钮标签与悬停提示明确说明复制的是原文秘密；复制失败时，隐藏状态提示先
显示后手动复制，已显示状态提示手动选择原文复制。面板同时提供外部监督运行的启动命令；Docker 运行时还提供可复制的
Docker Compose 部署样例，包括 `compose.yaml`、`agent.yaml` 和目标主机操作步骤。
不下载文件，也不将凭据持久化到浏览器存储。关闭前将文本保存为受保护的文件；丢弃已交付
私钥或存在不确定签发警告前需要确认。签发错误区分 Server 明确 `Rejected`（未签发，修正
输入后重试）与 `Unconfirmed`（可能已签发，不自动重试，必须重新核实并显式再次确认后才
能重新签发）。离开保护覆盖进行中的请求、已交付结果和最近一次不确定结果。签发与连接
观察独立；刷新只读取当前状态，不推断活动会话使用的凭据。

**接入管理**按受管签发逐条展示，包括尚未首次接入的凭据。可按身份、指纹或序列号搜索，
按状态筛选，并在交付结果不确定时刷新。记录不证明交付成功。请在首次交付时保存节点私钥。
搜索和筛选只覆盖已加载的记录。要查找全部历史，请点击**加载更多凭据**直到按钮消失。刷新从首批开始。
吊销确认后，即使列表刷新失败或吊销状态暂时查不到，当前打开的表格仍将该凭据标为已吊销。请稍后刷新核实，无需重复吊销。
仅有匹配的已保存 Agent 部署包时可**查看部署材料**；每个实例保留一份当前部署包。
演示模式拒绝节点服务创建和签发。

默认租户的 ClusterAgent 集群可显示通过校验的**旧凭据 · 未绑定集群实例**。这类材料匹配
逻辑 ID，但没有 Cluster UID，签发时间未知。使用或吊销前请与部署端核对指纹。
新签发保留该部署包。已覆盖的历史部署包和未登记的节点证书无法从连接状态重建。

轮换时，先添加凭据并部署，在主机上核对新凭据指纹，再对旧记录选择**吊销**并刷新。
重新签发、删除 Node 或 Cluster 都不会吊销证书。请在删除集群前吊销凭据，控制台只能管理
当前实例。吊销不保证立即终止已建立的连接。**未知**表示无法查询吊销状态，请检查 Server
共享存储后重试。

授权管理员可携带当前 Cluster UID 调用 Gateway 的节点服务接口，不能使用 Kubernetes Agent 签发流程：

```bash
umask 077
curl --fail-with-body -X POST "$GATEWAY/api/v1/certificates/node-service" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"cluster_id":"lab","cluster_uid":"<current-cluster-uid>","tenant_id":"default","node_id":"machine-a","runtime":"Docker"}' \
  -o node-credential.json
```

成功响应包含 `ca_cert`、`node_cert`、`node_key` 和配置的 `server_addr`。
提取前先确认 HTTP 成功；输出文件含私钥，不可进入日志或版本控制。将 CA、证书和私钥
分别放入受保护的文件供 Agent 使用。Gateway 沿用现有 Server 生成私钥模式，只随本次
响应交付，不保存 Secret，也不提供私钥重取 API。响应丢失时没有签发回执可恢复。
不要自动重试：Server 可能已经签发，显式重签不会吊销早先凭据。request ID 只关联本次请求。
字段和失败合同见 [API 参考](../api/reference.md)。

也可以直接使用经过认证的 Server `POST /api/core/v1/certificates/issue`：

```json
{"profile":"node-service","node":{"clusterID":"lab","nodeID":"machine-a","runtime":"Docker"}}
```

裸机使用 `Raw`。直连 Server 接口的可选 `node.tenantID` 默认 `default`，独立于 namespace 放置。
妥善保存私钥；换证书保留集群 ID、节点 ID、运行时和租户，hostname／地址不是
身份。该角色不授予 Task、Secret 或 namespace 级 Kubernetes Agent 权限。

## 3. 启动 Agent

### Docker 容器部署（第一个样例）

Docker 运行时在目标 Linux Docker 主机上通过 Docker Compose 以容器方式运行节点管理
Agent。此样例不使用 systemd，也不进行宿主机二进制安装。控制台在凭据签发后生成可复制的
`compose.yaml` 和 `agent.yaml`；凭据仍是通过 `SensitiveText` 一次性交付并只读挂载的文件。

目标目录布局：

```text
/opt/rlark/agent-node/
├── compose.yaml
├── agent.yaml
├── certs/
│   ├── ca.crt          # 0644
│   ├── node.crt        # 0644
│   └── node.key        # 0600
└── state/              # 0700，持久保存 Agent 私有元数据
```

`agent.yaml` 使用启动 v1 合同：

```yaml
version: v1
options:
  mode: node
  agent-type: docker
  server-address: https://server.example:8443
  ca-cert: /etc/rlark/certs/ca.crt
  client-cert: /etc/rlark/certs/node.crt
  client-key: /etc/rlark/certs/node.key
  node-state-dir: /var/lib/rlark/agent
  metrics-bind-address: :8081
```

`compose.yaml` 只读挂载 `agent.yaml` 与三个证书文件，将 `state/` 持久化到
`/var/lib/rlark/agent`，只在 `127.0.0.1:8081` 发布健康／指标端口，并使用
`/usr/local/bin/agent healthcheck --url http://127.0.0.1:8081/readyz` 作为容器健康
检查。服务使用 `restart: unless-stopped`，由 Docker 而非 systemd 管理重启。准备并启动：

```bash
umask 077
install -d -m 0700 /opt/rlark/agent-node
install -d -m 0755 /opt/rlark/agent-node/certs
install -d -m 0700 /opt/rlark/agent-node/state
# 写入 compose.yaml、agent.yaml 与 certs/{ca.crt,node.crt,node.key} 后执行：
chmod 0600 /opt/rlark/agent-node/certs/node.key
chmod 0644 /opt/rlark/agent-node/certs/ca.crt /opt/rlark/agent-node/certs/node.crt
cd /opt/rlark/agent-node
docker compose up -d
docker compose ps
docker compose logs -f rlark-agent-node
```

容器重启或重建时应保留 `/opt/rlark/agent-node/state` 挂载。该目录中的
`node-labels.json` 和 `node-annotations.json` 绑定 Cluster／Tenant／Node 身份和管理 Node
UID；删除或替换管理 Node 但保留旧状态会报告 UID 冲突，不会静默接管。只能按下方手动恢复
流程移除或归档不兼容状态。

Docker 探测默认关闭。启用可选的 Docker 版本探针会加入
`docker-endpoint: unix:///var/run/docker.sock`，并挂载
`/var/run/docker.sock:/var/run/docker.sock:ro`。即使 Agent 当前只执行只读
`GET /version`，挂载 Docker socket 也等同于宿主机 Docker 控制能力；仅应在可信环境或
隔离实验中启用。探测成功不会启用工作负载执行。

### DinD 模拟节点（仅开发实验）

实验时可用 `docker:dind` 容器模拟隔离节点。每个 DinD 实例使用独立的稳定 Node ID 和
Docker 凭据、独立的 Compose 项目目录与状态目录，并且能够通过路由／DNS 访问控制面
Server 地址。测试 Docker 后端探针时，应把 DinD 容器自身的内部
`/var/run/docker.sock` 挂载给其 Agent 容器，不要挂载外层宿主机的 socket。DinD 本身是
特权开发测试工具，不是推荐的生产 Agent 运行方式。多个模拟节点不得共享凭据或状态目录。
Agent 容器自身不需要 `--privileged` 或 host 网络，只需能够出站访问 HTTPS Server。

### 手动启动

相同字段可通过启动 v1 YAML 的 `options`、`check-config` 与脱敏 `print-config`
使用，参见[配置参考](../reference/configuration.md)。
`rlark-agent healthcheck --url http://127.0.0.1:8081/readyz` 可在不加载凭据、不连接
控制面的情况下检查本地就绪端点。

```bash
agent --mode=node --agent-type=docker \
  --server-address=https://server.example:8443 \
  --ca-cert=/etc/rlark/ca.crt \
  --client-cert=/etc/rlark/node.crt --client-key=/etc/rlark/node.key \
  --node-state-dir=/var/lib/rlark/agent
```

状态目录归 Agent 的 OS 用户所有，权限 0700。Docker 探测默认关闭；显式配置
`--docker-endpoint=unix:///path` 才进行只读版本探测，成功不启用执行。

Docker 执行 preview 要求先在 Engine 预加载镜像，并在监督启动命令中增加
`--docker-endpoint=unix:///var/run/docker.sock` 和 `--docker-execution-enabled=true`。
每个节点身份只监督一个执行器，持久保存私有状态目录及 ownership token。
Docker socket 提供管理员权限，须限制进程与主机访问。
Server 将认证租户写入 Node identity；旧对象的空租户字段只在证书、租户元数据和
Cluster ownership 一致后补齐，非空冲突值拒绝接入。
字段及清理边界见 [UniversalPod 合同](../api/reference.md)；[示例 Task](../../examples/universalpod-task.yaml)
须使用已接入节点名称、匹配租户／Cluster 命名空间、预加载镜像及 `Never` 重启策略。
Task/Job 用户管理端到端验收与本机 Engine 和 Host 集成测试分别记录。

## 4. 观察与管理

首次受控认证接入登记 Node，无须预创建。竞争实例被拒绝；崩溃实例可能让替换
等待最多 60 秒加重试。分别检查连接、服务健康、后端探测和标签／注解落实。超过
30 秒的报告不能证明服务健康。NodeOnly 的 Cluster Agent 连接为**不适用**；
健康集群仍不具备执行就绪，未知库存／业务不是零容量／负载。
Docker/Raw Node 没有容量或可分配资源观察时，设备摘要显示“设备信息未上报”。

持久意图和元数据表格流程见[节点标签与元数据](nodes.md)。调度开关只保存意图。
Docker/Raw 在控制台支持持续 labels／annotations 维护；单次原生编辑和删除操作保持可见、
置灰并说明运行时不支持。控制面管理员描述仍独立、可编辑。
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
  持久多 Server 撤销需要共享配置的存储；未配置时吊销接口不可用。
- 损坏或外部身份的标签／注解状态阻止落实。调查后才能显式移走不兼容状态，不要
  强制覆盖。意图无效或超过本地状态限制时保留原元数据。标签文件和注解文件
  相互独立；修复其中一个不重置另一个的 ownership。缺少观察不代表底层为空。
- `--metrics-bind-address=0` 关闭本地健康／指标监听。监听失败退出进程；正常
  关闭只结束自己的会话。

实现细节见 [Server 接入与会话](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md)、
[Agent 持久化与监督](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md) 和
[Cluster 健康调谐](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/controllermanager/cluster/README.md)。
