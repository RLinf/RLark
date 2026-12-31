# 核心 SSH 公钥存储

本包管理租户堡垒机公钥、Secret 校验及 PostgreSQL 持久化，详细约定见[英文 README](README.md)。
管理员双向 TLS 接口按租户管理凭据。登录名和管理方配置由管理方定义。Core 按登记 ID、租户及匹配公钥应用独立策略。配置变更使用版本条件，认证摘要仅按指纹及更晚的时间成对写入时间和 IP。更换公钥材料会清空摘要。Secret 目录受 Kubernetes 注解大小限制。

无租户的旧数据库行归属 `default`，稳定 ID 和原始元数据保留。缺表时才导入历史默认 Secret。带 `rlark.io/ssh-key-store=true` 的业务 Secret 按名称和租户标签核验，导入结果在同一事务中登记。失败回滚后可重试，成功后删除的公钥不会因重启重新导入。切换步骤见[升级指南](../../docs/zh/admin-guide/upgrade.md)。

本包也定义同步证书签发 profile 与显式 exact/any 撤销匹配。受管 `agent` 和 `node-service` 签发时，
Server 在交付前保存可查询的公开元数据。无范围的引导签发不登记。节点服务私钥仅随签发响应交付，
Agent 部署包由 Gateway 单独保存。撤销复用既有核心表。重试签发可能生成另一张证书。
HTTP、Server 初始化和 CLI 共用类型化签发/结果/撤销结构；用途固定的 v1 身份与 grants 合同见
[证书包](../auth/cert/README.md)，不使用任意签发 metadata 或混用 ClientID。
