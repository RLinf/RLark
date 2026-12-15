# SSH Dialer（概要）

本文档概述 `pkg/network/sshdialer` 的范围：维护跨集群中继背后按 Domain 划分的多路复用 SSH transport 连接池，并返回绑定单个 Domain 的拨号器。关键结论：

- 每个 Domain 共享有界的 transport 池，并发调用者等待同一个由管理器持有的恢复过程，调用者取消不影响共享恢复；
- 故障先分类再处置：明确的传输层故障立即中止 transport，键连超时等模糊情况先排空（drain）再回收；
- 重连按带抖动的指数退避重试；凭据或端点变化会轮换该 Domain 的 transport 并排空旧连接；
- 空闲与超龄 transport 由后台清理回收，Domain 条目闲置后连同凭据一并清除。

权威版本为英文版 [README.md](./README.md)，中文版仅为范围与结论概要。长时运行的一致性测试见 [tests/README.zh-CN.md](./tests/README.zh-CN.md)。
