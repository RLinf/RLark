# Task 执行框架

本包提供控制面与 Agent 共享的 Task 编译、绑定、协调及资源管理接口，
不依赖 Agent 启动或控制器实现。完整说明以 [英文文档](README.md) 为准。

UniversalPod Provider 只管理期望执行资源，不调用 Docker；资源创建成功
不代表容器已运行，缺失或过期的节点观测不代表执行成功或清理完成。
节点运行时直接解释 UniversalPod，不再次进入 Task 编译流程。
显式启用的 Docker [节点执行包](node/README.md) 通过 Server 限域访问调谐本机
Engine 并发布真实观察；控制面只在匹配停止运行 absence 后推进 cleanup finalizer。

UniversalPod 比较器接收 Coordinator 的执行版本参数，但只比较 Task 身份、
执行单元身份和应用默认值后的容器组模板；Provider 的运行及版本校验独立处理。
Kubernetes 工作负载删除重建使用的执行版本比较仍由对应 Runtime 负责。
