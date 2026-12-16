# clusterupgradejob（中文说明）

> **范围声明：** 本包是数据面 Agent 的 `ClusterUpgradeJob` 控制器，拥有 `UpgradeDriver` 与 `StateStore` 编排接口、其 Kubernetes 实现，以及启动升级执行器、监控结果并回写状态的协调状态机。英文版 [README.md](./README.md) 为权威版本；本页为概要，精确契约以英文页为准。

## Scope（范围）

本包拥有：

- 抽象平台相关升级编排的 `UpgradeDriver` 与 `StateStore` 接口；
- Kubernetes 实现 `K8sDriver`（以 `batch/v1.Job` 运行升级）与 `ConfigMapStateStore`（状态存于 ConfigMap `rlark-state`，命名空间 `rlark-system`）；
- 作为回滚数据来源的 `ClusterState` 持久化契约（当前镜像 + 当前部署配置）；
- 将 `ClusterUpgradeJob` 从 `Pending` 经 `Upgrading` 推进到终态并解释执行器退出码的 pull 协调器。

本包不拥有 `ClusterUpgradeJob` CRD schema、控制面从 `UpgradeJob` 的扇出，也不拥有升级执行器逻辑；执行器的健康检查、回滚流程与退出码定义见[升级执行器](../../../../../rlarkadm/pkg/upgradeexecutor/README.md)。

## 关键结论

- 升级 Job 使用传入的管理镜像并显式运行 `/usr/local/bin/rlark-upgrade`；镜像引用不重写，提供该路径的旧独立 worker 镜像仍可使用。已存在 Job 的 Pod 模板不改动，重启后继续监控。
- 接口仅有 `K8sDriver` / `ConfigMapStateStore` 两个实现；Agent 类型非 Kubernetes 时协调器直接报错并将任务置为 `Failed`。Docker / Raw 驱动与文件状态存储不存在，不得当作受支持的升级路径。
- Agent 与执行器仅通过终态退出码耦合：0 → 保存新状态并置 `Succeeded`；2 → 状态不变、置 `RolledBack`；其他非零 → 状态不变、置 `Failed`。新增退出码默认退化为失败。
- 回滚在升级 Pod 内部完成（`AUTO_ROLLBACK`），Agent 不创建单独的回滚 Job。
- 升级 Job 使用稳定名称 `upgrade-<ClusterUpgradeJob 名>`，`PrepareConfig` / `StartUpgrade` 容忍 AlreadyExists，Agent 重启后恢复监控而非重复创建；首次升级（无已存状态）自动禁用回滚。
- 仅在退出码 0 时回写状态，失败与回滚不改动已存状态，下次升级的回滚目标始终是最近一次成功的镜像与配置；成功后 `Save` 失败会作为错误返回并重试，不会提前宣告成功。
- 升级 Job 被 TTL 清理或手动删除时，依据 `StateStore` 中镜像是否等于 Spec 目标推断成败。

其余章节（Package map、Interactions and contracts、Key mechanisms、Design choices、Failure and recovery、Dependency direction、Adding or changing an implementation）见英文版 [README.md](./README.md)。
