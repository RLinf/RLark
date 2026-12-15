# Gateway 包结构

英文 [README.md](README.md) 是权威实现文档，覆盖包职责、依赖方向、启动顺序和失败恢复边界。
Gateway 通过核心接口查询快照并同步恢复 Job，不持有核心数据库连接或执行恢复，不提供恢复操作记录及轮询。
`gateway` 装配启动与监听，`httpapi` 保留 HTTP 路由、租户和角色检查及资源编排；`access`、`resources`、`storage`、`restore`、`proxy` 不依赖装配包或 HTTP 适配层。

`resources` 负责类型化 CRUD、Node labels／annotations 期望校验和已登记 node-only 身份不可变校验。Node PATCH 在转发前校验完整合并结果，非法写入不进入管理 API；该校验不提供原子的读取与写入事务。

启动依次建立客户端、加载 JWT 密钥、同步 Pod 缓存、初始化资源与镜像历史、建立可选持久化和 TLS 传输，再监听请求。绑定仅限启动阶段。镜像历史和证书读取及监听关闭保留后台上下文，不提供新的重试、部分启动清理或数据库关闭保证。运行时插件与通用授权扩展未实现；HTTP 契约及隔离限制见[API 参考](../../rlark/docs/zh/api/reference.md)。
