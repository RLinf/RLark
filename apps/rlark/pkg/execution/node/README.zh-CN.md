# 节点执行

本包负责消费 Server 授权的 UniversalPod，直接调谐本机 runtime，不读取 Task
Spec 重新编译。Runner 管理扫描和观察发布，Docker Driver 管理本机 Engine，Agent
管理装配、会话、取消等待与私有状态目录锁。

当前节点执行接线是 preview，须显式启用 `--docker-execution-enabled=true` 并配置
本地 unix Engine。首版只支持预加载镜像、命令、参数、字面量环境变量和工作目录，
不提供共享网络沙箱、存储、资源请求、Logs/Exec、Environment/Ray。
停止清理必须证明 ownership 并通过完整 inventory 确认实际 absence；断联、缺失资源
或丢失 owner token 不表示清理成功。真实 Engine 测试只验证 Driver，不等于 Task/Job
完整用户管理验收。

英文 [README](README.md) 是实现合同、安全边界、恢复行为和测试命令的权威文档。
