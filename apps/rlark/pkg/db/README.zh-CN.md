# 核心 PostgreSQL

英文 [README.md](README.md) 是权威实现文档，说明核心连接池、迁移串行锁、只校验运行契约、失败恢复及测试入口。
本包管理资源快照、公钥及证书吊销数据，不管理 Gateway 应用表。正式部署由 Server 启动时使用自己的所有者连接执行初始化，
Server/Controller Manager 使用仅有业务读写权限的核心运行账号；不自动搬迁数据库或转移已有对象归属。

SSH 公钥表和索引统一由 `SSHUserKeyModel` 与 `CreateSSHUserKeysSchema` 定义，初始迁移和安全初始化共用。
安全初始化只在缺表时传入事务调用，确保建表和旧数据导入一起回滚；该函数不导入数据、不改写已有列或行。
