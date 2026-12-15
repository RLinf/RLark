# SSH Dialer Conformance Tests

## Scope

Long-running integration scenarios that exercise the SSH dialer with a real SSH server and TCP echo backend. They are intentionally excluded from regular `go test` runs.

## Package map

- `conformance/` -- standalone `main` program that runs the full scenario suite.

## Key mechanisms

The suite covers:

- concurrent multiplexed channels with sustained traffic;
- forced SSH transport interruption and automatic reconnection;
- SSH service shutdown, same-address restart, and recovery without restarting the dialer manager.

## Dependency direction

The conformance program imports `pkg/network/sshdialer` and its test helpers; production code never imports this directory.

## Adding or changing an implementation

Validate dialer changes by running the suite from `apps/rlark`:

```bash
go run ./pkg/network/sshdialer/tests/conformance
```

Use flags to increase or reduce the workload:

```bash
go run ./pkg/network/sshdialer/tests/conformance \
  -connections 64 \
  -payload-size 8388608 \
  -rounds 5 \
  -duration 1m \
  -timeout 60s
```
