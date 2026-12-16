# RLark Gateway

The Gateway is an independent Go application. It owns HTTP routing, handlers,
REST errors, storage access, and restore orchestration. It depends on shared
RLark resource and service contracts, not on rlarkadm's deployment execution.

```bash
make -C apps/rlark-gateway build
go test ./apps/rlark-gateway/...
```

Direct builds write `apps/rlark-gateway/bin/gateway`. The compatibility target
`make -C apps/rlark gateway` writes `apps/rlark/bin/gateway`. Existing routes,
flags, configuration, and `/usr/local/bin/gateway` are supported. Gateway is
distributed in its own image, not a multi-app bundle.
Runtime plugin loading is not supported. Authentication is described in the API reference.

`Dockerfile` packages only Gateway. `make -C apps/rlark-gateway docker-build`
builds `rlinf/rlark-gateway:latest`; `docker-push` publishes it. Use a
component-specific `gateway-image` when deploying it rather than the shared
deployment `image` field. See [Deployment](../rlark/docs/deployment.md)
for image selection and [Local Development](../rlark/docs/developer-guide/local-development.md) for image builds.

See the [Gateway package](pkg/gateway/README.md),
[Local Development](../rlark/docs/developer-guide/local-development.md), and
the [API Reference](../rlark/docs/api/reference.md).

[中文](README.zh-CN.md)
