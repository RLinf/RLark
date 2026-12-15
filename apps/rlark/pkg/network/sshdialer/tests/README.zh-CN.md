# SSH Dialer Conformance Tests

> 本页是 SSH dialer 一致性测试目录（`pkg/network/sshdialer/tests`）的说明文档（中文镜像）；英文版 [README.md](./README.md) 为权威版本，若有歧义以英文版为准。

## Scope

使用真实 SSH 服务器和 TCP echo 后端对 SSH dialer 进行测试的长时间运行集成场景。它们被有意排除在常规 `go test` 运行之外。

## Package map

- `conformance/` -- 独立的 `main` 程序，运行完整的场景套件。

## Key mechanisms

该套件覆盖：

- 并发复用通道与持续流量；
- 强制中断 SSH 传输与自动重连；
- SSH 服务关闭、同地址重启，以及在不重启 dialer manager 的情况下恢复。

## Dependency direction

conformance 程序导入 `pkg/network/sshdialer` 及其测试辅助代码；生产代码从不导入本目录。

## Adding or changing an implementation

修改 dialer 后，在 `apps/rlark` 下运行该套件进行验证：

```bash
go run ./pkg/network/sshdialer/tests/conformance
```

使用标志增大或减小负载：

```bash
go run ./pkg/network/sshdialer/tests/conformance \
  -connections 64 \
  -payload-size 8388608 \
  -rounds 5 \
  -duration 1m \
  -timeout 60s
```
