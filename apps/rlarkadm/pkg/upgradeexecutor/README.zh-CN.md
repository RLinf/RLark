# rlark-upgrade 包

英文 [README.md](README.md) 是实现文档的权威来源，覆盖执行器配置、健康检查、回滚、退出码、依赖方向与验证流程。

- 执行器属于管理应用，依赖 rlarkadm；不读写 `ClusterUpgradeJob` 状态。
- Agent 负责启动执行器、持久化集群状态并解释退出码，见 [ClusterUpgradeJob 控制器](../../../rlark/pkg/agent/controllers/clusterupgradejob/README.md)。
- 构建入口为 `make -C apps/rlarkadm rlark-upgrade`，统一 `rlarkadm` 镜像由 `apps/rlarkadm/Dockerfile` 打包，升级任务显式运行 `/usr/local/bin/rlark-upgrade`。
- worker 清空 DeployConfig 中的 kubeconfig 路径并使用 in-cluster 凭证；仅挂载 kubeconfig 的普通 Docker 直跑不受支持。手工 Job 需使用已安装的 `rlark-agent` ServiceAccount，核验升级与健康检查 RBAC，并准备完整的升级和已知可用回滚配置。
- 深度验证要求连续三次通过（默认间隔 10 秒，约 30 秒），没有独立的两分钟观察阶段。连续三次失败或超时会导致验证失败；健康检查器无法创建时会记录错误并跳过深度验证。
- Service 检查只读取 Kubernetes Service 对象，不探测端点或网络可达性。缺少组件 Deployment 或 Service 时会容忍，但 Pod 检查要求存在 `app=rlark-agent` 的 Pod；检查通过不证明所有预期组件均已安装。
- 执行器不读取 `TARGET_IMAGE` 或 `ROLLBACK_IMAGE`，组件镜像来自 DeployConfig。回滚配置无法加载时会退回本次请求配置；此时即使退出码为 2，也不证明已恢复到旧版本。
- 运维流程见[集群升级](../../../rlark/docs/zh/admin-guide/upgrade.md)。
