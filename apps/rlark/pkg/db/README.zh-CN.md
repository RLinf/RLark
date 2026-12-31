# 核心 PostgreSQL

英文 [README.md](README.md) 是权威实现文档，说明核心连接池、迁移串行锁、只校验运行契约、失败恢复及测试入口。
本包管理资源快照、公钥及证书吊销数据，不管理 Gateway 应用表。Gateway 用户目录（`users` 与 `user_credentials`）
由 Gateway 启动时的 [`appdata`](../../rlark-gateway/pkg/appdata/README.md) 创建，核心迁移中不定义该目录。
正式部署由 Server 启动时使用自己的所有者连接执行初始化，
Server/Controller Manager 使用仅有业务读写权限的核心运行账号；不自动搬迁数据库或转移已有对象归属。

SSH 公钥表和索引统一由 `SSHKeyModel` 与 `CreateSSHUserKeysSchema` 定义，初始迁移和安全初始化共用。
Bun 将登录标识 `LoginName` 映射到 `ssh_user_keys."user"`。仅迁移时解析旧版 Gateway 归属字段，Core 运行时不解释登录标识和管理方配置的业务含义。
迁移原位将旧行归属 `default` 并保留 ID，按租户和注册名建立索引。策略迁移把已明确绑定的历史归属转为不透明管理配置，初始不授予访问。策略降级前会锁表确认公钥表为空，一次性 Secret 导入由[安全包](../security/README.md)负责。
