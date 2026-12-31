# Gateway 实现

英文 [README.md](README.md) 是权威实现文档，覆盖无外部作用的构造、启动依赖装配、路由委托和 HTTP 监听生命周期。全应用包结构与启动契约见[父包文档](../README.md)，路由、身份与租户检查及 OpenAPI 校验见 [httpapi](../httpapi/README.md)。底层服务不依赖本装配包。

Gateway 不执行资源协调或安装升级，不支持运行时插件加载和通用授权扩展接口。HTTP 契约以 [OpenAPI](../../../rlark/docs/api/swagger.yaml) 与 [API 参考](../../../rlark/docs/zh/api/reference.md) 为准，现有隔离限制不能视为任意用户级授权保证。

租户表结构与存储在应用数据初始化器中装配：位置在应用设置表结构与历史导入之后、写入保留账号之前。租户复用 `appdata` 打开的连接池（`Store.DB()`），配置 `--application-db-migration-config` 时 DDL 走该迁移连接。表结构与存储契约见 [tenantstore](../tenantstore/README.md)，领域类型见 [tenant](../tenant/README.md)；`cmd/gateway` 不再自带数据库装配。
