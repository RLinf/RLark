# 运维与故障排查

## Domain 调谐与地址变更

Pod 上报没有同时具备节点和本地 IP 时，不分配路由，也不新建 peer。
结束或删除中的上报仍保留 namespace，但不与就绪的替代 Pod 争用分配。
管理 namespace、本地 namespace、Pod 名称相同的替代 Pod 复用保留地址，并更新 UID、节点、本地 IP 和别名。
不同集群 namespace 的本地同名 Pod 是不同身份。

同一身份有两份非结束、非删除且节点/IP 完整的上报时，Domain 的 `CredentialPolicyReady` 条件显示 `False`，原因是 `PodIdentityConflict`（见[条件契约](../api/reference.md)），保留分配与路由不变，
但继续维护已有 peer 的策略和凭据；不按缓存顺序选一份，须移除或修正旧上报。
Task 元数据缺失本身不移除已有 Pod 路由。namespace 最后一份上报消失（包括切换 Domain）时，清理归属明确的 peer，
保留分配可供后续重建复用。namespace 仍有就绪 Pod 时，已结束或删除的副本不进入其当前发布的路由。
就绪替代 Pod 上报不同 Task 时，保留地址的 Task/Job 元数据跟随替代 Pod，结束的旧上报不能覆盖它。
Pod 删除后保留分配仍占用地址，缩容不立即释放全部地址给不同名称的新副本。
小地址池因此耗尽时，按下述地址变更注意事项扩容 CIDR；控制器不会在耗尽时悄悄清除保留分配。

namespace 只有已结束或未就绪 Pod 时，已有 peer 保留原路由，但继续接收 CA 和封禁更新；不会仅为这些 Pod 创建 peer。
保留路由不暂停凭据策略检查。

修改 Domain CIDR 时保留新范围内可用的地址，为旧地址不在范围内或不再可用的活跃 Pod 重新分配地址，
删除无效及范围外的保留分配。这只更新管理面分配和 peer 路由，不重启 Pod，也不修改运行中 sidecar 的本地地址。
地址变更须规划工作负载重启或重建；CIDR 修改不提供无缝网络迁移。

`CredentialPolicyReady` 为 false 时查看原因及控制器错误，修正配置冲突或恢复策略/签发 API 后重试。
条件语义及过期判断以[API 参考](../api/reference.md)为准。
仅配置错误一分钟复查（生产带抖动），API/写入或混合故障按错误退避。
单个 namespace 失败时仍清理过期 peer。签发失败保留旧凭据，但不延迟向已有 peer 发布刚读取的 CA 公钥和封禁列表。
CA 轮换后旧凭据可能不再可信，须恢复签发完成换证。修复输入后调谐恢复，不丢弃已提交的地址分配。

## Domain SSH 凭证与紧急封禁

Server 新签发采用版本化身份格式，admin、peer、agent、node-service、domain、ssh-guest 各有固定字段。
读取端仍兼容已有旧凭证，但新凭证要求支持 v1 的读取端。签发/替换新格式凭证前须升级消费证书的 Agent 和 Server；
不能假设混合版本可用，旧程序不能解析新身份。回滚读取端可能需要从受保护备份恢复兼容凭证，本功能不提供旧格式签发开关。
公开签发/吊销 JSON 和 CLI 参数不变。完整用途合同见[证书包文档](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/auth/cert/README.md)。

Domain 的 `spec.sshCACert` 与 `spec.sshCAKey` 可直接保存专用 PEM X.509 CA 证书和匹配的 RSA 私钥，
用于签发 SSH 用户证书。两者都未配置时使用 Server 公共 `rlark-client-ca`。
必须配对配置；无效、过期或不匹配的材料阻止签发与 Domain SSH 认证，不回退公共 CA。
更新 CA 后，控制器在调谐时替换 peer 凭证。
CA 配对及材料检查由程序执行，不使用 CRD CEL 校验；API 可以保存不完整配置，但签发和认证会拒绝它。

专用 CA 密钥只绑定其所属 Domain。与其他 Domain 或公共客户端 CA 共用该密钥时，拒绝 Domain 签发/认证。
专用 Domain CA 签发的证书不能以 SSH guest 或其他角色认证。
Server 根据管理面 CA 绑定校验，不将证书自报的角色或 Domain 作为签发权限证明。

**Domain 包含敏感的 CA 私钥。** 具备 Domain 读取权限的账号可以通过 Kubernetes/Gateway 通用读取取得签发密钥。
Domain 读写权限、备份及持久化访问须限制给可信管理员，不将私钥写入日志或公开示例。
DomainPeer 只携带叶子凭证及 `sshCAPublicKeys`，不携带 CA 私钥；其读取者仍可取得叶子私钥。
专用 CA 不构成完整网络隔离，也不认证目标 sidecar。

在 `spec.disabledClusterIDs` 配置 Cluster 业务 ID（当前资源名称），可禁用该集群访问此 Domain。
归属通过 `Cluster.spec.agentNamespace` 解析，缺失或歧义映射阻止策略解析；禁用集群不能领取新凭证。
`spec.deniedPeerPublicKeyFingerprints` 为管理员手动封禁列表，采用 OpenSSH `SHA256:...` 格式，
取叶子公钥指纹，而非 CA 公钥。

控制器将手动封禁与禁用集群当前 peer 密钥指纹合并，下发到各 DomainPeer 的
`spec.deniedPeerPublicKeyFingerprints`，不下发集群列表。
移除 `disabledClusterIDs` 条目只取消派生封禁，不取消手动封禁；手动封禁不触发自动换钥。
不追踪历史密钥。不要通过删除禁用 peer 恢复：它的当前证书提供密钥封禁证据。

Server 在新 SSH 认证时检查当前 Domain 策略，不强制关闭既有 SSH 连接/通道，既有连接仍可新建通道，
因此不等于立即驱逐会话。DomainPeer 策略同步由事件及每分钟周期调谐请求驱动。
策略/API 失败拒绝新认证与签发，保留既有 peer 数据；修复输入/API 后调谐重试。

策略配置错误明确提示需要修配置，并提供 CA 冲突、集群无法解析等固定原因；后端/API 故障提示暂时不可用。
接口返回合同见[API 参考](../api/reference.md)。两种错误均保留原 peer 数据，定期调谐继续，
使 Domain、Cluster 或 peer 依赖修复后无需重启控制器即可恢复；单靠重试不会修复错误配置。
每轮 peer 维护只检查一次 Domain 内联 CA 材料，并按集群 namespace 分别读取策略。
一个 namespace 失败不阻止其他 namespace 更新，但本轮仍报告失败等待重试。
Domain 公共配置错误（CA 无效或冲突、手动封禁指纹无效、Domain 不可用）停止本轮剩余 peer 更新。
策略不跨轮缓存，仍保留定期重试。

控制器对已有和新签发凭证使用相同检查：私钥匹配、证书有效期与签名、可信签发者、Domain 身份及叶子密钥封禁。
签发器不支持读取策略，或策略没有可信 CA 公钥时，停止创建/更新 peer，保留原数据等待重试，不跳过检查。
已有密钥被封禁时保留凭据并下发封禁，不自动换钥。

集群被禁用时，控制器不创建缺失的 DomainPeer；已有 peer 保留凭据并继续接收策略更新。
解除禁用后，调谐可创建 peer 或换发凭据。Agent 的 Domain SSH 中转入口发现证书或私钥缺失时，
明确报凭据缺失，不尝试仅用私钥认证。凭据缺失本身不代表集群被禁用；须查看 Domain 禁用列表及控制器错误，区分禁用与配置问题。
验证功能可供后续本地认证复用，这些字段不启用跨集群直连。
签发者通过 SSH `SignatureKey` 定位，信任来自管理面配置，不接受未可信对端自行提供的 CA。

## 健康检查流程

按以下顺序从控制面检查到数据面：

1. **服务健康**：确认所有组件正常运行
2. **数据库与 kcp**：检查数据库连接和 kcp 可用性
3. **Gateway 鉴权**：验证 Gateway API 可访问且正常接受请求
4. **Agent 心跳**：确认 Agent 已连接并上报
5. **资源同步**：验证节点、资源和标签已同步
6. **Kubernetes 事件**：检查错误和警告
7. **工作负载日志**：查看 Task 和 Worker 日志
8. **SSH 隧道连通性**：验证跨集群网络

## 常见问题

### 控制面

| 症状 | 排查方向 | 解决方案 |
|------|---------|---------|
| Gateway 返回 503 | `kubectl get pods -n rlark-system` | 重启不健康的 Pod |
| 数据库连接错误 | `kubectl logs -n rlark-system deploy/rlark-server` | 验证 db-config.yaml 凭据 |
| kcp 无响应 | `kubectl get pods -n rlark-system -l app=kcp` | 检查 kcp Pod 日志，必要时重启 |

### Agent

| 症状 | 排查方向 | 解决方案 |
|------|---------|---------|
| Agent 无法连接 | `kubectl logs -n rlark-system deploy/rlark-agent` | 验证 TLS 证书和 Server 地址 |
| Agent 心跳缺失 | 检查到控制面的网络连通性 | 验证防火墙规则、DNS 解析 |
| 节点未出现 | `kubectl get nodes -l rlark.io/cluster-id` | 确认节点标签已应用 |

### 任务

| 症状 | 排查方向 | 解决方案 |
|------|---------|---------|
| RLark Job 卡在 Pending | `kubectl describe jobs.rlinf.io <name>` | 检查 nodeSelector 匹配可用节点 |
| Task 未创建 | 检查 Controller Manager 日志 | 验证 Job namespace 与节点 namespace 匹配 |
| Worker 无法启动 | `kubectl describe pod <worker-name>` | 检查镜像拉取、资源可用性 |
| 跨集群网络失败 | 检查 Domain CRD 和 SSH 隧道 | 验证 DomainPeer 资源，重启 network-sidecar |

#### main 已结束，但 Job 辅助容器仍运行

先确认[一次性任务的 Sidecar 要求](../user-guide/jobs.md)。Agent 发送 TERM 仅在非 native sidecar 模式下作用于 RLark 受管 Job 的普通辅助容器，不处理 init sidecar 或常驻工作负载。所有非 main 普通容器都按跟随 main 收尾处理，不协调需要独立完成工作的容器。

1. 检查 cluster Agent 的 sidecar 配置及启动日志中的 `nativeSidecarContainers` 值；仅 false 时启用 TERM 路径。不支持原生 sidecar 且自动推断不合适的集群，应选择 `--sidecar-containers=disabled` 并重启 Agent；强制 `enabled` 不能补足支持。native 模式也不会处理已有的普通容器 Pod。
2. 使用 `kubectl --kubeconfig <data-plane-kubeconfig> describe pod <pod-name> -n <workload-namespace>` 查看本地 Pod，确认 `main` 的当前状态已终止，并找出仍运行的普通辅助容器。每个目标镜像必须提供 `sh`、`kill`，PID 1 必须处理或转发 SIGTERM。network-sidecar 应使用带信号处理的镜像；仅升级 Agent 不会更新已有容器中的 binary。
3. 检查 Agent 日志中的 exec 错误，并验证其本地凭据：

   ```bash
   # 使用与 cluster Agent 相同的本地 API 凭据。
   kubectl --kubeconfig <agent-local-kubeconfig> auth can-i create pods/exec -n <workload-namespace>
   ```

   自定义最小 RBAC 安装需要在 Agent 的本地 Role / ClusterRole 中加入以下规则，并通过 binding 覆盖工作负载 namespace；不要授予业务 Pod ServiceAccount：

   ```yaml
   - apiGroups: [""]
     resources: ["pods/exec"]
     verbs: ["create"]
   ```

缺少工具或 exec 权限会报错；exec 成功只确认命令执行。应检查每个辅助容器的真实终止状态和退出码：非零退出可能使 Job 失败，忽略 TERM 则可能保持 Running。Agent 不升级为 SIGKILL，也不强制成功。完成 TTL 不能解除非终态 Job 的阻塞。实现细节见 [Agent README](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.zh-CN.md)。

#### Worker 连不上 Head 别名

别名从声明到生效经过三跳，可以逐跳检查。别名只为已调度、非终态且已上报 Node 与本地 IP 的 Pod 发布；终态或删除中的上报保留其 namespace，但不再竞争地址分配。

1. **已声明并上报。** 确认管理面 Pod 的 `spec.aliases` 包含该别名，且别名与 Pod 模板声明一致：Ray adapter 按任务名派生 Head 别名，任务改名会产生不同别名。
2. **已发布到 peer。** 确认参与命名空间的 `DomainPeer.spec.pods` 中该别名对应预期的域内 IP。缺少条目说明 Domain controller 尚未接受该上报，应检查 Domain 调谐与 `PodIdentityConflict` 原因，而不是直接修改 peer。
3. **已同步进 Pod。** 检查 Worker 的 `/etc/hosts`，确认 `# BEGIN rlark sidecar` 区段内 `<别名>.rlark-domain` 指向同一域内 IP。NodeServer 在本地 Unix socket 上提供 `GET /get_hosts` 与 `GET /watch_hosts`；sidecar 无法 watch 时降级为轮询。hosts 文件为空或缺少 `localhost` 会被视为无效且不做修改，因此损坏的基础文件会阻塞所有更新。

传播是异步的：Head 被替换后，需要新 Pod 上报、DomainPeer 更新和 sidecar 重写受管区段都完成，别名才指向新地址。这段时间内等待就是正确做法。机制见[网络包 README](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/README.zh-CN.md)。

#### 放置报错「找不到匹配节点」

Gateway 拒绝 Job 时会返回放置错误，其中包含任务模板名和选择器。错误按原因分三档，三档的修复方式不同，先确认属于哪一档再动手。

```bash
# 节点是否上报过观测标签
kubectl get nodes.rlinf.io <node> -o jsonpath='{.status.observedNodeLabels}'

# 字段是被写入时裁剪掉，还是从未写入
kubectl get nodes.rlinf.io <node> -o jsonpath='{.status}' | grep -c observedNodeLabels
```

- `unreported` — 选择器使用了原生 Kubernetes 标签，而本租户有节点缺少 `status.observedNodeLabels`。这一档有两个成因，仅凭错误文案无法区分：
  - 已安装的 `nodes.rlinf.io` CRD 落后于 Agent 镜像，会在写入时裁剪该字段，无论等多久节点都不会有值。对比 CRD schema 与 Agent 版本后执行 `rlarkadm upgrade` 重新安装 CRD；只替换组件镜像不会更新 CRD。
  - CRD 是新的，但数据面 Agent 尚未上报。节点会在下一个上报周期填充该字段，稍后重试即可。若长时间为空，查看 `kubectl logs -n rlark-system deploy/rlark-agent` 是否有上报错误。
  - 两种成因下所有节点的 `status.observedNodeLabels` 都为空，无法据此区分。如果 `kubectl get crd nodes.rlinf.io -o jsonpath='{.spec.versions[0].schema.openAPIV3Schema.properties.status.properties.observedNodeLabels}'` 没有输出，说明已安装的 schema 里没有该字段，CRD 确实过旧。
- `nomatch` — 标签已上报，但选择器没有匹配到任何节点。节点标签与选择器不一致，用 `kubectl get nodes.rlinf.io -o custom-columns=NAME:.metadata.name,CITY:.status.observedNodeLabels` 核对后修正选择器或节点标签。
- `excluded` — 选择器匹配到了节点，但被 Pod 原生约束全部排除。检查任务模板中的 `nodeName`、host 标签、资源申请、GPU 申请和亲和性。

不要对所有放置失败都执行 `rlarkadm upgrade`。只有 CRD 过旧才需要；选择器写错或节点不可调度都不需要。

### 存储

| 症状 | 排查方向 | 解决方案 |
|------|---------|---------|
| PVC 卡在 Pending | `kubectl describe pvc <name>` | 检查 StorageClass 是否存在且 provisioner 运行中 |
| 挂载失败 | 检查 hostPath 在节点上是否存在 | 验证路径权限和节点可用性 |
| 对象存储不可达 | 检查存储 Provider 配置 | 验证端点、凭据和网络 |

### 诊断信息收集

收集问题报告所需的诊断信息：

```bash
# 组件版本
rlark-server --version
rlark-agent --version

# Pod 状态
kubectl get pods -n rlark-system -o wide

# 近期事件
kubectl get events -n rlark-system --sort-by='.lastTimestamp' | tail -50

# 组件日志
kubectl logs -n rlark-system deploy/rlark-server --tail=100
kubectl logs -n rlark-system deploy/rlark-agent --tail=100
kubectl logs -n rlark-system deploy/rlark-controller-manager --tail=100

# 资源状态
kubectl get nodes -o wide
kubectl get jobs.rlinf.io -A
kubectl get domains -A
```

!!! warning "诊断数据安全"
    收集诊断信息时记录组件版本与时间。禁止在问题报告中包含令牌、私钥或生成的集群凭据。分享前对配置文件中的密码进行脱敏处理。

## 租户与本地账号

使用内置 `admin` 登录管理后台，可以创建租户、分配节点和管理跨租户的基础设施。需要提交工作负载或打开 Worker 终端时，应换用自己在目标租户的成员账号登录业务平台。见[任务](../user-guide/jobs.md)。新建默认租户中，`user` 是普通成员，所有者待分配。需要委托租户管理时，可通过租户所有权转让接口指定租户用户为所有者。后台管理员不能成为租户成员或所有者。

运营创建租户时可同时填写 `ownerUsername` 和 `initialPassword`。本地账号、临时凭据、租户和 Owner 成员关系在同一事务中创建。省略密码时使用已有 Owner 账号。租户 Owner 添加新成员时也可提交初始密码。

创建或修改租户时可填写备注，最多 200 个 Unicode 码点。创建本地账号或修改密码时，密码长度为 8–20 位，只能使用 A–Z、a–z、0–9 和 `.~!@#$%^&*-_+=`，并至少包含其中三类字符。已有账号可继续使用已保存的密码登录。

新租户名称不区分大小写，已有重名租户可按 ID 改名。用户改名保留原用户 ID，每七天最多改一次。

变更成员关系时，如收到 HTTP 409，请刷新成员列表，核对当前角色后再操作。重复添加同一成员会保留其已有角色。所有权转移会同时提升新的所有者并降级其他所有者。

暂停的适用范围及账号、资源分配例外见[租户生命周期运维](tenant-operations.md)。租户状态、暂停策略、原因和审计事件在同一事务中保存。重复暂停返回 409 且保留首次设置的策略。记录 `StopRunning` 后，已运行的工作负载仍须单独检查其实际状态；该操作本身不会停止它们。

回收节点分配前，先停止新的任务提交，等待已有 Task 和 Worker 离开节点。Gateway 观测到占用时保留分配并返回 409。检查结束后发起的派发仍可能与回收并发。

租户概览统计管理 API 中尚未开始删除的 Job 和 Workflow，包括已结束的对象。成功结果最多缓存 30 秒；统计不可用时，概览返回 503。
