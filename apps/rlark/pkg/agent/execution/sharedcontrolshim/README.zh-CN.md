# 共享控制 Runtime 适配（概要）

本 shim 声明独立目标意图能力。观察缺失或过期仍报错，但完整对象 inventory/diff 后可推进目标写入；
Apply 不执行 backend 效果。完整契约见[执行包文档](../README.md)。

Provider 绑定可信 Tenant/Cluster 作用域，放置返回包含 Node UID 的完整节点身份，跨作用域放置拒绝。
key 包含作用域与 Runtime；Get/Delete/实例查询即使有精确引用也校验作用域。重建 Cluster 使用不同 key 空间，
重建 Node 与旧放置冲突而不继承执行，不从 Task namespace 推断租户，见[身份契约](../distributed/README.md)。

英文 [README.md](README.md) 为权威契约。本包适配持久节点分配，不注册生产 Runtime。
Apply 不证明执行成功，Delete 不证明清理完成。有效清理确认前保留对象，过期观察不能返回成功的部分 snapshot。
仅支持明确节点和规范 Task 实例 ownership；不支持迁移、adoption、共享字段、profiles 或 units。

当前支持 `DeleteOnTaskCleanup`、精确 inventory 和原地更新；节点分配不可变，不实现调度。
停止后的分配不能通过 Apply 重启，即使清理已确认、幂等键不同或 Task generation 增加。
清理证据不是新执行授权，也不自动接管另一个 Task UID 的对象；删除记录会移除防重放屏障，不是受支持的恢复方式。

`StartNewRun` 是可信控制侧显式操作，独立于 Apply/节点访问，调用者须授权当前 Task 意图；没有公开入口或 Host 自动重启接入。
它要求操作 ID、前驱 UID/CAS、确认清理、新 Task generation 和不变节点放置，单次 CAS 原子写入新 UID、目标与 receipt。
重试当前 receipt 的相同请求返回引用，即使该执行已停止也只代表操作接受，不代表运行成功；不同请求复用 ID 冲突。
迟到前驱操作不能作用于另一个后继；只保留当前 receipt，不存无限操作历史。终态证据阻止目标修改，需清理后显式新执行，
不变 Apply 保持幂等；发布前崩溃的完成证据须由 backend 持久保证。

`NewControlRunner` 使用实际 Host 和共享 Runner，扫描明确 Task namespaces、按新读状态调用 eligibility/claim/status 合同，
namespace 选择不等于 Tenant。与节点 Runner 合作持续派发、观察和 finalizer 清理，不依赖手工调谐/watch。
不接生产启动、不实现调度或自动新执行。
`CompactCleaned` 在确认清理后以 CAS 压缩 manifest，保留身份、tombstone 与操作证据，可幂等重复；显式后继恢复完整目标。
`RecoverControlState` 重建后校验完整作用域 snapshot，不接管 backend、不修复歧义、不将缺失记录当作清理。
不支持完整删除或按数量有界的 tombstone 回收。

创建、更新与持久记录读取均校验支持边界：规范 ownership、ApplyInPlace、非空逻辑对象名，
以及 version/kind 非空且匹配的 typed manifest。不接受 adoption policy、units、owned fields 或 profile。
实例查询不支持 Options，即使空 envelope 也拒绝；相同 workload 引用重复出现时不重复返回该分配的实例。
候选与实例查询要求有效的 Task UID、generation 和逻辑身份。读取存储前先校验整个候选查询：
必须提供 namespace、精确 name、version/kind、规范 Task ownership 和 DeleteOnTaskCleanup。
无效候选即使不存在对应记录也导致查询失败，不被当作成功的 absence。
实现依赖 distributed 与中立 runtime/fault 合同，Host/Coordinator 不导入本 shim。
可信放置、生产授权与装配由外部承担。

从 `apps/rlark` 运行 `go test -race ./pkg/agent/execution/...`；
`kubernetesstoreshim` 中的跨层测试覆盖 Host finalizer 与响应丢失恢复。
