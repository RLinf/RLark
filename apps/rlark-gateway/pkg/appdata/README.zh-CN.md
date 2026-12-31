# Gateway 应用数据

设置导入仅处理当前类型定义的已知字段；日志后端映射仅导入 endpoint、project、logstore、accessKeyId、accessKeySecret。
未知字段忽略并保留在不修改的原 Secret 中，不承诺分类更新保留未知字段。启动不清理已有数据库行。

本包管理 Gateway 的系统设置、集群访问配置、凭证、变更审计和孤立配置清理。用户目录与凭据表的创建及固定账号初始化由 `directoryschema` 负责。核心资源快照、证书吊销记录和 SSH 公钥由其他模块管理。
实现机制、初始化事务、旧 Secret 导入、冲突保护及失败恢复以 [English README](README.md) 为准。
连接参数和迁移操作分别见[配置参考](../../../rlark/docs/zh/reference/configuration.md)和
[升级指南](../../../rlark/docs/zh/admin-guide/upgrade.md)。

初始化成功后数据库是这些应用数据的唯一写入位置；旧 Secret 保留但不双写、不用于故障回退。
正式控制面部署强制使用独立应用数据库及初始化/运行账号；Gateway 启动时自动初始化并尝试导入旧数据，完成后关闭所有者连接。
设置以 `rlark_gateway_settings` KV 表按具体配置项的点分路径存储 JSONB 值，每项有独立 revision。
两个固定账号的密码哈希存入 `auth.admin.passwordHash` 和 `auth.user.passwordHash`，普通设置接口不读取或写入 auth 命名空间。
已有 settings 表直接使用，即使为空也不读取旧 Secret；缺表时建表和导入在同一事务完成，失败回滚。

身份表独立于 settings 表创建，因此在引入数据库用户系统之前创建的部署会在下次启动时补建身份表，并从已存的
`auth.*.passwordHash` 播种固定账号，不重复读取旧 Secret。缺少密码哈希的账号跳过播种而不阻塞启动，此时该账号登录会失败。两种账号提供方共用同一套目录表结构，重复启动不会覆盖已轮换的凭据。

缺少或损坏密码配置会阻止启动或登录，不导入旧数据修复。独立进程可使用同一账号初始化。数据库健康检查用于 readiness，不提供 Secret 故障回退。
`Store.DB()` 暴露连接池供同库其他 schema 的包复用，`Store.Close()` 释放它；所有权不转移，各包负责自己的表，借用方不关闭连接池。
