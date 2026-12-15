# NodeServer（概要）

本包负责节点 Agent 的 Unix socket 接入、对端凭据查询、路由和连接生命周期；跨包网络机制见
[network 文档](../README.md)。英文版 [README.md](README.md) 为权威契约。

- 准备时冻结稳定链接与目标 socket 身份；发布仅原子替换未变化的观察，迟到实例或前任变化时报冲突，不刷新旧观察。
- 关闭禁用自动 unlink；清理只删除该实例的确切私有 socket，不改动稳定链接或替换对象。
- 准备先获取协作锁再创建私有 socket，获取锁失败不留下私有 socket。取得 socket 身份后若稳定入口观察失败，会关闭 listener 并在已持有的锁下清理确切 socket，不重新获取锁或依赖启动 context；清理错误与准备错误一起返回。
- Linux/macOS 使用保留的 `0600` 协作锁文件，等待支持取消，退出清理获取锁预算为五秒。不支持的平台拒绝发布；旧 Agent 和任意文件写入者不受协作锁保护。
- 凭据查询和其后连接建立各有独立 30 秒预算。关闭先停止接入与私有 HTTP，再按 drain 预算排空；超时取消建立并关闭两端，迟到 dial 结果也关闭。不增加连接重试或重放。
- 排空默认预算为 30 分钟，正常关闭和监听意外错误均使用该预算。监听异常先置 Agent NotReady 并关闭接入和私有 HTTP，排空后才返回错误；期间既有 workload 转发可能继续，新 sidecar 连接被拒绝。稳定链接仍指向已关闭监听的私有 socket，排空后清理才删除该 socket，并留下悬空链接。
- 标准 node Agent 部署只有 readiness 探针，没有 liveness 探针；NotReady 本身不触发 Kubernetes 重启，排空期间错误尚未传到 Agent 的致命错误路径。预算只限制强制关闭连接前的等待，超时后仍等待处理 goroutine 结束；不响应取消的 provider 可无限延迟返回。
- 不自动恢复前任或删除崩溃孤儿，不保证端到端滚动升级连续性或 DaemonSet surge。风险与恢复操作见
  [Agent 指南](../../../docs/zh/admin-guide/agent.md)。
