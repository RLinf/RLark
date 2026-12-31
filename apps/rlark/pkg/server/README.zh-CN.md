# Server 接入与节点服务会话

节点服务的常规请求用已同步的 Cluster informer Namespace 索引定位候选，再直连
读取核对 UID、位置、租户、形态和生命周期；缓存不单独决定授权。缓存未就绪／缺失
时报告不可用，不回退到全量 List；已观察到歧义时拒绝。尚未观察到的并发重复范围
可能在 watch 更新前无法识别，这不是原子唯一性保证。登记仍使用分页权威 List 并在
创建后复查，启动等待缓存同步。三请求循环和逐请求 fail-closed 吊销存储查询保留。

Kubernetes 节点清单、纳管操作、元数据转发和 Worker 读取使用独立连接池，只走集群 Agent 隧道。
Worker 读取包括单个 Pod、Pod 日志及命名空间事件的 GET 请求。
节点 Agent 的权限不覆盖 Pod 日志、节点清单查询和标签变更。集群隧道不可用时代理返回错误，
连接恢复后的请求可重新使用集群 Agent。

本包负责 Agent 认证接入、管理范围解析及 Docker/Raw 节点服务会话和观察发布。
节点服务仍为开发能力；显式启用 Docker preview 时提供 UniversalPod 限域读及观察
发布，但不调用 Engine 或授予广泛 Kubernetes 权限。每次请求核对证书、当前会话、
执行启用报告、租户和 Cluster/Node UID，接收时间由 Server 写入。

堡垒机按 `<loginName>@<tenantID>` 验证登记公钥，完成签名验证后单独记录认证摘要。新通道重新核对登记和策略，并校验管理面 Pod、所属 Task 及数据面 Pod 的租户与实例。内置 Kubernetes Ray v1 以已观察到的 Task SSH 配置识别登录端口，其他端口使用转发策略。交互菜单还需验证认证公钥已在 Task 声明中。受保护的授权标签由此声明计算，忽略传入值。转发经 Cluster Agent 打开 Kubernetes `pods/portforward`。已签发的 guest 证书使用默认租户，Domain 证书独立授权系统中继。

WebTerminal 和堡垒机连接 Worker 前，Server 在调用方的时限内最多等待所属 Cluster Agent 会话 10 秒。
等待超时后，WebTerminal 以 WebSocket 关闭码 `1013` 断开。堡垒机的两次数据面 Pod 核验和实际连接共用该会话。
Server 不回退到 Node Agent，断开后不重放终端或端口转发请求。

完整实现合同以 [英文 README](README.md) 为准，包含形态与租户校验、UID 归属、
CAS／会话栅栏、标签／注解观察与应用反馈校验、撤销、失败恢复及测试入口。操作步骤见
[节点服务接入](../../docs/zh/admin-guide/node-service-access.md)。
