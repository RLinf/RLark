# 分布式执行核心（概要）

英文 [README.md](README.md) 为权威契约。本包提供分配/观察合同和显式驱动的节点调谐，
不注册生产 Runtime 或认证，不支持真实 Docker/Raw。可显式启动节点 Runner；Host 保留 claim、Status 和 finalizer。
断联不等于不存在，停止目标的有效 absence 才确认清理。CAS 不替代本机 ownership 或多实例隔离。
调用者可使用显式 Runner 或自行负责调谐；记录保留为 tombstone，尚无有界回收。核心不反向依赖 shim。

Task UID/generation、分配 UID/version、存储 resourceVersion 与 backend 实例 UID 分别承担不同职责。
节点在进程内按键串行调谐：读取、校验权限、观察、效果前重读版本、再次观察并 CAS 上报。
启动权限与清理权限分开；Ensure 不得隐式重启已经完成的一次执行。锁等待不能被 context 中断，
获取锁后会检查取消；多实例仍需外部隔离。没有自动迁移或离线重建。

从 `apps/rlark` 运行 `go test -race ./pkg/agent/execution/...`。
跨层测试使用实际 Host/Coordinator 与独立 backend，真实 API CAS 需 envtest assets；
这些测试不证明生产认证、真实多机恢复或 Docker/Raw 支持。

效果前后的观察均先校验。矛盾的 absence、缺失或重复实例 UID，以及已提供但冲突的分配、Task、Runtime
或 parent 身份会导致本轮失败且不发布；初次观察无效时不执行效果，也不会凭无效 absence 跳过删除。
backend 可以省略控制面身份 envelope，节点在复制的实例切片上补齐；此投影不是 ownership 证明，
backend 仍须独立证明本地归属。backend 时间戳不证明新鲜度；接收适配层以服务端时钟生成接收时间，Node 不拥有新鲜度时钟。

同一分配 UID 内停止意图不可逆。单独确认清理不授予新执行权限；可信显式新执行操作带前驱 UID/CAS、
操作 receipt 和更新 Task generation，确认清理后才允许新 UID，节点作用域与 Task ownership 不变。
详见[生命周期操作](../sharedcontrolshim/README.md)。
持久目标与 Provider 写入使用相同能力校验；不支持的 ownership policy、更新模式、units、owned fields
或 profile 会导致记录校验失败。
记录校验还核对 manifest 的 namespace/name 与控制引用及候选 key 一致，并拒绝持久观察中的重复实例 UID。

共享控制显式携带 Tenant ID、Cluster 业务 ID 和对象 UID，不从 Task namespace 推断租户。
分配 key 对该作用域、Runtime 注册和 typed candidate 名称的无歧义元组取摘要。
Node 业务 ID 与对象 UID 绑定放置，但不进入 key；换节点导致冲突，不产生第二个执行。
这些身份由可信装配/放置提供，不接受节点 payload 作为身份来源。
Node 只依赖 `NodeAccess` 的 list/get/观察发布，不再持有 Store CRUD；发布带分配 UID、目标版本和读取时的 CAS token。
它不能创建目标或改写期望状态，参见[访问适配](../nodeaccessshim/README.md)。

Runner 启动扫描与周期完整扫描补偿丢事件，List 失败不入队部分结果，worker 数有界且按 key 串行。
每轮使用共享 reconcile.Result/RetryDirective：冲突/临时失败按有界指数退避和最多 20% 正 jitter 重试，
异步清理轮询，拒绝/无权限目标等待下次 resync。周期扫描可以早于待执行退避入队；扫描失败单独退避。
扫描与调谐使用配置的 context deadline。ObservationPublished 仅表示本轮观察已发布，不是 workload 语义成功。

NewRunner 不做 I/O 或启动 goroutine；Run 拥有 worker 并在取消时关闭队列、等待退出，同一 Runner 不允许并发 Run。
调用者拥有 context 并等待 Run；可选诊断回调必须并发安全且及时返回。退出/deadline 依赖外部实现遵守 context，
不能强制撤回卡住的外部效果，进程内锁等待也不能被取消。

backend 观察单独声明 Terminal，不从 Runtime phase 推断。backend 或持久当前执行证据为终态时不调用 Ensure，
重建后保留终态证据；终态目标不能更新成另一次执行，需清理与显式操作。终态发布前崩溃仍要求 backend 自身持久完成证据，
Terminal 不等于 absence。清理记录可压缩为仅身份 manifest，但保留 key、Task/节点身份、UID/version、清理观察和操作 receipt。
压缩 tombstone 除授权新执行外不可变；不删除 key，不提供有界 tombstone 数量回收，缺失记录不构成恢复归属证明。
同一调度 shell 可接受控制侧 WorkSource，共享 Task 扫描和 Host 结果调度；具体适配在 sharedcontrolshim，核心不反向导入。
