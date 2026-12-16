# 共享部署配置

英文 [README.md](README.md) 是权威实现文档，覆盖 DeployConfig 归属、严格加载、安装与升级校验、默认值和测试入口。

此包不注册部署组件、不执行安装或升级。管理应用通过类型别名复用配置；Gateway 消费相同配置但不依赖管理执行。对外字段见[配置参考](../../docs/zh/reference/configuration.md)。
