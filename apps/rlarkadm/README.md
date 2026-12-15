# RLark Administration

This independent Go application owns installation, uninstallation, upgrade,
component assembly, the operator-only `rlarkctl` Server CLI, and the `rlark-upgrade` worker. Deployment configuration
types and validation have one shared definition in
`apps/rlark/pkg/deployment`; administration's component callbacks and result
summaries are not core contracts.

```bash
make -C apps/rlarkadm build
go test ./apps/rlarkadm/...
```

Direct builds write `rlarkadm`, `rlarkctl`, and `rlark-upgrade` under this app's `bin/`.
Compatibility targets `make -C apps/rlark rlarkadm` and
`make -C apps/rlark rlark-upgrade` / `rlarkctl` write to `apps/rlark/bin/`.
The default release archive includes rlarkadm; rlarkctl and rlark-upgrade have explicit build targets.
CLI flags and DeployConfig are documented in the reference; image binaries use `/usr/local/bin/`. Tools are
distributed separately in the administration image, not a multi-app bundle. Docker and
Raw workload runtimes are not implemented.

`Dockerfile` packages `rlarkadm`, `rlarkctl`, `rlark-upgrade`, and kubectl in the `rlarkadm` image.
The default entrypoint is `/usr/local/bin/rlarkadm`; upgrade Jobs explicitly select `/usr/local/bin/rlark-upgrade`.
Older Agents without an explicit Job command require the [upgrade migration procedure](../rlark/docs/admin-guide/upgrade.md#migrating-an-agent-that-relies-on-the-image-entrypoint) before using this image.
The `docker-upgrade-*` targets are compatibility aliases that build/publish `rlarkadm`, not a separate worker image.
Run `make -C apps/rlarkadm docker-build` or `docker-upgrade-build` from the
repository root (use the corresponding `*-push` target to publish).
For `rlarkctl` in the tools image, override the entrypoint with
`--entrypoint /usr/local/bin/rlarkctl`. Both tools retain their existing
privileged access requirements; `rlarkctl revoke` remains unimplemented
server-side. See the [CLI Reference](../rlark/docs/reference/cli.md).

See the [administration package](pkg/administration/README.md) and
[Local Development](../rlark/docs/developer-guide/local-development.md).

[中文](README.zh-CN.md)
