# Gateway HTTP 适配层

英文 [README.md](README.md) 是权威实现文档，覆盖路由、错误、请求级角色与租户检查、资源处理、流式入口和 OpenAPI 验证。启动及监听归 `gateway`，全应用边界见[父包文档](../README.md)。依赖绑定必须在处理请求前完成，不得与请求并发执行。

身份通过 `access.UserProvider` 注入，通用资源操作通过类型化回调交给 `resources`。隔离限制和不确定写入的恢复契约见[API 参考](../../../rlark/docs/zh/api/reference.md)；未文档化路由豁免基线只减不增，本包不依赖 Gateway 启动装配或管理应用。

读取处理器使用核心归档接口或活动管理 API，没有直接持久化后端。测试注入与生产相同的归档服务边界；放置检查复用核心 `nodeplacement` 实现。
