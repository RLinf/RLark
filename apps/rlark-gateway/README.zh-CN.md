# RLark Gateway

Gateway 是独立 Go 应用，负责 HTTP 路由、处理函数、REST 错误、存储访问和恢复编排。
它依赖 RLark 的共享资源与服务契约，不依赖 rlarkadm 的部署执行实现。

```bash
make -C apps/rlark-gateway build
go test ./apps/rlark-gateway/...
```

直接构建输出到 `apps/rlark-gateway/bin/gateway`；兼容入口
`make -C apps/rlark gateway` 输出到 `apps/rlark/bin/gateway`。
支持的路由、参数与配置见参考文档，镜像二进制路径为 `/usr/local/bin/gateway`。Gateway 通过独立镜像分发，不提供多应用组合镜像。
不支持运行时插件加载，认证行为见 API 参考。

`Dockerfile` 只打包 Gateway。`make -C apps/rlark-gateway docker-build`
构建 `rlinf/rlark-gateway:latest`，`docker-push` 用于发布。
部署时通过组件专用的 `gateway-image` 使用此镜像，不要填入共享部署 `image` 字段。
部署镜像选择见[部署指南](../rlark/docs/zh/deployment.md)，镜像构建见本地开发文档。

参见 [Gateway 包文档](pkg/gateway/README.md)、
[本地开发](../rlark/docs/zh/developer-guide/local-development.md)和
[API 参考](../rlark/docs/zh/api/reference.md)。

[English](README.md)
