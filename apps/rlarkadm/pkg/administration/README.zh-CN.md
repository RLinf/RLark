# 管理应用实现

英文 [README.md](README.md) 是权威实现文档，覆盖安装卸载升级的操作装配、兄弟包职责、配置别名、依赖方向和验证流程。组件定义属于 `component`，环境执行与结果属于 `deployment`，升级工作进程的验证与回滚属于 `upgradeexecutor`；底层包不依赖本操作装配包。

共享 DeployConfig 由核心 deployment 包拥有；组件回调、执行与结果摘要属于管理应用。此应用不得导入 Gateway，核心也不得导入此应用。Docker/Raw 部署脚手架不代表工作负载运行时支持，`rlarkctl` 仅供运维使用且撤销的服务端未实现。
