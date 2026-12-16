# 管理应用部署执行

Kubernetes 部署启动普通服务，由服务初始化自己的数据库；不使用独立初始化 Job。Gateway 使用 Recreate 避免新旧 Pod 重叠。
拒绝自动数据库搬迁及未知 Namespace 实例的 Secret，服务初始化由数据库锁与表存在检查保护。Docker/Raw 自动化控制面存储初始化未实现，因此在产生副作用前拒绝。

英文 [README.md](README.md) 是权威实现文档，覆盖各环境安装卸载、部署升级、回调上下文、结果摘要和失败恢复边界。共享 DeployConfig 仍由核心拥有，工作进程验证与回滚归 `upgradeexecutor`。执行包不依赖操作装配包；组件和健康检查可依赖叶子 `context` 帮助包。Docker/Raw 部署脚手架不等于工作负载运行时支持；已有不支持错误、健康等待、所有权检查和输出语义保持原契约。
