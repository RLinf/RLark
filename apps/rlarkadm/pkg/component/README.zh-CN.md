# 部署组件

托管控制面使用独立核心/Gateway 运行 Secret，服务启动时使用自己的初始化 Secret；内置 PostgreSQL 单副本并默认使用 PVC。
数据库凭据不放在 ConfigMap，Server 在数据库后部署，Gateway 和 Controller Manager 在 Server 后部署。配置调度读账号后，Controller Manager 还依赖 Gateway，单独挂载只读 Secret。内置数据库由 Gateway 初始化时授予视图读取权限。

英文 [README.md](README.md) 是权威实现文档，覆盖组件定义、镜像与命令、叶子类型和常量、健康检查交互及依赖方向。共享配置与校验归核心 deployment；组件回调保留通过 `deployment/context` 获取依赖的契约，不依赖管理操作装配或升级工作进程。验证包括组件镜像、示例与配置别名测试。
