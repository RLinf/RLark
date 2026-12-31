# Gateway 包结构

`httpapi` 调用 [clusteraccess](clusteraccess/README.md) 选路和执行 Kubernetes Pod 直连操作。`appdata` 实现其存储接口；`clusteraccess` 不依赖其他 Gateway 包。

英文 [README.md](README.md) 是权威实现文档，覆盖包职责、依赖方向、启动顺序和失败恢复边界。
Gateway 通过核心接口查询快照并同步恢复 Job，不持有核心数据库连接或执行恢复，不提供恢复操作记录及轮询。
`gateway` 装配启动与监听，`httpapi` 保留 HTTP 路由、租户和角色检查及资源编排；`access`、`resources`、`storage`、`restore`、`proxy` 不依赖装配包或 HTTP 适配层。

`resources` 负责类型化 CRUD、Node labels／annotations 期望校验和已登记 node-only 身份不可变校验。Node PATCH 在转发前校验完整合并结果，非法写入不进入管理 API；该校验不提供原子的读取与写入事务。

数据库用户插件负责认证和目录查询。`access` 内的账号服务校验输入、生成稳定 ID、计算密码哈希，SQL 存储在同一事务中写入账号及凭据。删除账号时先锁定账号行，存在有效成员关系时拒绝删除。改密按原哈希执行条件更新。[tenantstore](tenantstore/README.zh-CN.md) 负责成员、角色、所有权和租户内开户事务，为已有本地账号添加成员关系时锁定同一账号行。用户 ID 冲突时重新生成 ID 并开启新事务，最多尝试三次。用户名重复时立即返回冲突。密码重置也锁定活跃账号行，与删除操作串行执行。Gateway 在租户初始化后明确启用租户模式，成员表缺失时查询失败。仅兼容构造函数探测独立目录表。

启动依次建立客户端、加载 JWT 密钥、同步 Pod 缓存、初始化资源与镜像历史、建立可选持久化和 TLS 传输，再监听请求。绑定仅限启动阶段。镜像历史和证书读取及监听关闭保留后台上下文，不提供新的重试、部分启动清理或数据库关闭保证。运行时插件与通用授权扩展未实现；HTTP 契约及隔离限制见[API 参考](../../rlark/docs/zh/api/reference.md)。
