# RLark 管理工具

独立 Go 应用，负责安装、卸载、升级、组件组装、运维专用 Server CLI `rlarkctl` 和 `rlark-upgrade` worker。
部署配置类型及校验只在 `apps/rlark/pkg/deployment` 中维护一份共享定义；
管理工具的组件回调和结果摘要不属于核心契约。

```bash
make -C apps/rlarkadm build
go test ./apps/rlarkadm/...
```

直接构建将 `rlarkadm`、`rlarkctl` 和 `rlark-upgrade` 输出到本 app 的 `bin/`。
兼容入口 `make -C apps/rlark rlarkadm` 和 `make -C apps/rlark rlark-upgrade` / `rlarkctl`
输出到 `apps/rlark/bin/`。默认发布归档包含 rlarkadm，rlarkctl 和 rlark-upgrade 使用显式构建入口。
CLI 参数与 DeployConfig 见参考文档，镜像二进制位于 `/usr/local/bin/`。
工具通过独立管理镜像分发，不提供多应用组合镜像。Docker 与 Raw 工作负载运行时未实现。

`Dockerfile` 将 `rlarkadm`、`rlarkctl`、`rlark-upgrade` 和 kubectl 统一打包为 `rlarkadm` 镜像。
默认入口为 `/usr/local/bin/rlarkadm`，升级 Job 显式指定 `/usr/local/bin/rlark-upgrade`。
不显式指定 Job 命令的旧 Agent 必须先完成[升级迁移流程](../rlark/docs/zh/admin-guide/upgrade.md)，才能使用该镜像。
`docker-upgrade-*` 是构建和发布同一管理镜像的兼容目标，不生成独立 worker 镜像。在仓库根目录执行
`make -C apps/rlarkadm docker-build` 或 `docker-upgrade-build`，对应的 `*-push`
入口用于发布。在管理工具镜像中运行 `rlarkctl` 时使用
`--entrypoint /usr/local/bin/rlarkctl`。工具的特权访问前提不变；
`rlarkctl revoke` 的服务端仍未实现，见[CLI 参考](../rlark/docs/zh/reference/cli.md)。

参见[管理包文档](pkg/administration/README.md)和
[本地开发](../rlark/docs/zh/developer-guide/local-development.md)。

[English](README.md)
