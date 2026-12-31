# 跨集群 Pod 网络（概要）

本文档概述 `pkg/network` 的范围：数据面跨集群 Pod 网络，包括 Pod 内流量拦截（`sidecar`、`tun`）、节点级路由（`nodeserver`）以及面向 Domain 的 SSH transport 连接池（`sshdialer`）。SSH 与 TUN + gVisor 的技术取舍记录在英文版的 Design choices 小节。

权威版本为英文版 [README.md](./README.md)，中文版仅为范围概要，不单独定义契约。

Pod alias 如何写进 `/etc/hosts`、NodeServer 的 `get_hosts` 与 `watch_hosts` 契约、sidecar 的受管区段与降级行为，见英文版 [Key mechanisms](./README.md#key-mechanisms)。

NodeServer 的 socket 发布、连接建立与关闭边界见 [NodeServer 文档](nodeserver/README.zh-CN.md)。
