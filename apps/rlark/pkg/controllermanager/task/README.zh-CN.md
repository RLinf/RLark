# Control-Plane Task Controller

> 本页是控制面 Task 控制器包（`pkg/controllermanager/task`）的实现文档（中文镜像）；英文版 [README.md](./README.md) 为权威版本，若有歧义以英文版为准。

## Scope

本包拥有拆分式 Task status 中属于控制面的那一半：它聚合 Pending Task 所观察的各 Node 上报的 `status.pullProgress` 和 `status.events`。代码是内部实现，不是稳定 API。

## Package map

| File | Responsibility |
| --- | --- |
| `task_controller.go` | Reconcile 单个 Task：根据当前 Node 状态重新计算聚合字段，并通过 merge status patch 发布 |
| `freshness.go` | Node -> Task 唤醒路径：observed-node 字段索引、report-changed 谓词，以及 Node 到 Task 的 mapper |
| `resync.go` | 仅 leader 执行的周期性扫描，重新入队 Pending Task，使丢失的 watch 事件不会让聚合值永远陈旧 |

## Interactions and contracts

- 权威契约——字段所有权、确定性以及 `ObservedGeneration` 语义——记录在 [`apps/rlark/docs/developer-guide/api-conventions.md`](../../../docs/developer-guide/api-conventions.md)。本文记录本包如何满足该契约。
- **输入。** Node 的状态上报（pull progress 与 node events），以及 Task 自身的 `status.observedNodes` 列表（标明该 Task 观察哪些 Node）。
- **输出。** 聚合后的 `status.pullProgress` 和 `status.events`，通过 merge status patch 发布。这些字段仅在 Task 处于 Pending 时被本包拥有。
- **字段所有权。** 数据面的那一半（`status.phase`、`status.message`、`status.observedNodes`、`status.observedGeneration`）属于 cluster agent，本包从不写入。

## Key mechanisms

- **Targeted wake-up（定向唤醒）。** Task 按 `status.observedNodes` 中每个不同的名称建立索引，因此一次 Node 上报可以精确映射回聚合状态依赖该 Node 的那些 Task，而不是列出所有 Task。索引键会去重，因为多副本 workload 可能多次上报同一个 node，重复的键会产生重复的请求。
- **Report-changed predicate（上报变更谓词）。** Node 对象在每次 node-agent 心跳时还会携带 heartbeat、容量和 condition 更新。只有当 pull progress 或 node events 确实发生变化时，Node 更新才会将观察它的 Task 入队；create、delete 和 generic 事件总是放行。遇到非预期的对象类型时回退为入队，由 reconciler 根据当前状态决策。
- **Pending-only mapping（仅 Pending 映射）。** 聚合字段仅在 Task 处于 Pending 时被拥有。退出 Pending 时清除这些字段由 Task 自身的 watch 事件驱动，因此 Node mapper 跳过非 Pending 的 Task。
- **Deterministic output（确定性输出）。** 聚合按排序后的顺序遍历 observed node，对 pull progress 按 `(image, node)` 稳定排序、对 node event 按最新在前排序，并对每个列表施加固定上限，因此相同输入产生逐字节一致的 status，reconciler 可以跳过未变化的写入。

## Design choices

- **Bounded staleness instead of fixed requeue（有界陈旧而非固定重入队）。** Reconciler 从不按固定间隔自我重入队。一个仅 leader 执行的扫描遍历全部 Task，采用分页以避免单轮扫描变成过大的管理 API 请求，并在两轮之间等待带抖动的 0.8x-1.2x 周期，使副本和重启不会对齐。分页 list 使用非缓存 reader，因为 controller-runtime 缓存会拒绝携带 continue token 的 List。

## Failure and recovery

- **Watch 事件丢失。** 周期性扫描会重新入队 Pending Task，因此丢失的 watch 事件不会让聚合值永远陈旧。扫描不保留前几轮的记忆：每轮都从头重新开始分页，唤醒只传递 key，因此陈旧上界为一个 resync 周期加上 controller 消化该轮所需的时间，控制器重启也不会丢失恢复所需的状态。
- **Backpressure, not loss（背压而非丢失）。** 扫描在有界唤醒 channel 上阻塞而不是丢弃 key；controller 将其排入去重的工作队列，因此慢速 reconciler 会放缓扫描节奏，但不会丢失 Task。映射失败或扫描失败会被记录并重试；两者都不会终止 manager runnable。

## Dependency direction

Controller 仅依赖管理 API client 和 `rlinf.io` API 类型。它不导入 agent、Gateway 或 runtime 包，也不得写入任何由 cluster agent 拥有的字段。

## Adding or changing an implementation

修改聚合、唤醒或 resync 路径后，在 `apps/rlark` 目录下运行聚焦测试：

```bash
GOTOOLCHAIN=go1.26.5 go test ./pkg/controllermanager/task/...
```
