# 镜像拉取监控（`pkg/agent/imagepull`）

本页是概要。权威文档为同目录英文页 [README.md](README.md)；两者描述的契约一致，以英文页为准。

## 范围

Kubernetes 镜像监控资格检查编译后 Task 的原生 nodeName、labels 与 required node affinity，
不解释管理描述，不判断污点、容量或 Pod 间 affinity。缺少身份／API 或读取失败时
跳过，周期重评估后恢复，不要求新的 Task 写入。机制以 [英文说明](README.md) 为准。

本包为节点 Agent 实现节点级镜像拉取进度监控。`Puller` 监听管理面 Task，筛选与本节点相关的镜像，并观测由其他组件（kubelet、`ctr`、CRI 插件）发起的拉取。它自身不发起拉取、不写 Task status，仅通过 `ProgressPatcher` 将进度以 merge patch 写入管理面 `Node.status.pullProgress`。监控是尽力而为的可观测性优化，不影响工作负载正确性。

## 关键结论

- **有界监控窗口**：每个被监控镜像使用独立子 context 和固定观测窗口（默认 30 分钟，`defaultPullMonitorWindow`）。窗口自监控开始计时，不会被观测到的下载活动延长——containerd 不记录进行中的 ingest 属于哪个镜像，因此无关镜像的下载不能用来续期。窗口内未确认镜像存在时，监控返回包装 `ErrPullMonitorIdle` 的错误，并通过取消子 context 释放 containerd 事件订阅及其 goroutine。这是预期结果而非拉取失败（Pod 可能被调度到其他节点、不可调度、已删除，或拉取本身慢于窗口）；对应的进度条目被清除。
- **有界重新 arm**：窗口过期后，任何针对该镜像的 Task 事件（含 ResourceVersion 未变化的 informer resync）以及对 informer store 的周期扫描（`taskReevaluateInterval`，默认 5 分钟，覆盖 resync 被禁用的部署）都会重新启动监控。重新 arm 按「镜像 + Task spec generation」计预算（`maxMonitorRearms`，3 次），新的 `metadata.generation` 才会重置预算。这里刻意不使用 ResourceVersion：Task status 在工作负载的整个生命周期中被持续改写，若按它重置预算，本节点上无人拉取的镜像会被无限重新 arm。预算避免被放弃的拉取无限改写 `Node.status.pullProgress`。
- **in-flight 去重**：每个监控占用一个 worker 直到拉取完成或窗口过期；同一镜像同时只允许一个监控任务，重复事件在入队前被丢弃。
- **有界并发**：4 个 worker 消费容量 64 的任务队列；队列满时丢弃新任务并释放 in-flight 占用，由 kubelet 在调度时兜底拉取。
- **观测范围限制**：containerd 的 content store 上报进行中的 ingest 时不带所属镜像引用，CRI 插件也不会为 kubelet 的拉取附加 distribution-source 标签。监控会丢弃窗口开始前已存在的 ingest，但字节数本质上描述的是节点级下载活动：窗口内并发开始的其他镜像下载仍会被计入被监控镜像。docker 后端只上报存在性，没有字节进度。
- **只上报观测到的活动**：arm 监控本身不产生任何进度条目。镜像与本节点相关就会开始监控，但这并不能证明本节点在拉取它，因此只有确认镜像已存在（`completed`）或观测到窗口内开始的 content store ingest（`pulling`）时才产生条目；已存在但未被存在性检查确认的镜像不会再在每次任务启动时显示拉取提示。进行中的进度每秒最多上报一次且仅在字段变化时上报，终态（完成、失败）立即上报。
- **失败与恢复**：Node status patch 失败最多重试 3 次；Agent 重启后先清空 `Node.status.pullProgress` 再提供服务，避免上一进程遗留的陈旧条目。

机制细节、设计权衡与扩展方式参见英文页；与 Task 控制器的 trigger／状态发布契约参见 [`pkg/agent/controllers/task/README.zh-CN.md`](../controllers/task/README.zh-CN.md)。
