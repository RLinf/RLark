# Release Notes / Changelog

已发布版本的说明与下载见 [GitHub Releases](https://github.com/RLinf/RLark/releases)。各版本的变更和升级说明见[更新日志](https://github.com/RLinf/RLark/blob/main/CHANGELOG.md)。

## 开发版本兼容性

| 来源 | 控制面 / Agent | Kubernetes 数据面 | kcp | PostgreSQL | 状态 |
|------|----------------|---------------------|-----|------------|------|
| `main` | 所有 RLark 组件使用同一提交构建 | 1.31（kind 开发环境） | 0.30 | 15 | 仅限开发；不保证升级兼容性 |

其他组合尚未验证。控制面和全部 Agent 应使用同一提交，不支持混用不同 RLark 提交。

- [仓库提交记录](https://github.com/RLinf/RLark/commits/main/)
