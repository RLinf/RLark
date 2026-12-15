# SSH Dialer

## Scope

This package maintains the pools of multiplexed SSH transports behind the cross-cluster relay and returns dialers bound to one Domain. Its responsibility ends at providing healthy, authorized SSH transports to callers such as NodeServer; routing decisions belong to the `ContainerNetworkAdapter`, and relay forwarding belongs to the control-plane Server.

## Package map

- `config.go` -- pool configuration with defaults, Domain endpoint/credential descriptor, and sentinel errors.
- `dialer.go` -- `DialerManager` (per-Domain pools), `Dialer` (Domain-bound dial entry point), per-channel activity tracking, and pool statistics.
- `pool.go` -- Domain entry lifecycle: transport borrowing, least-loaded selection, shared reconnection, drain and abort paths.
- `maintenance.go` -- keepalive probing per transport and the background cleanup loop.
- `ssh.go` -- SSH handshake with certificate or plain public-key authentication, address parsing, and transport-error classification.
- `tests/` -- long-running conformance scenarios against a real SSH server; see the [conformance test documentation](./tests/README.md).

## Interactions and contracts

- `GetDialer` binds Domain identity and credentials; the returned `Dialer` only dials targets. The latest Domain information is used whenever a new physical transport is established.
- Each Domain shares a small pool of multiplexed transports; new channels are placed on the least-loaded healthy transport, and the pool grows under load up to the configured per-Domain limit.
- Per-Domain and per-transport channel limits bound resource use; when the Domain-wide channel limit is reached, dialing fails fast with an overload error instead of queueing.
- Removing a Domain closes its transports and clears the stored credentials; subsequent dials fail with a domain-removed error.

## Key mechanisms

- **Shared bounded recovery.** When no healthy transport is available, concurrent callers wait on the same single reconnection attempt instead of each dialing independently, which prevents reconnect storms. A caller's cancellation stops that caller's wait but does not cancel the shared recovery; only manager shutdown does.
- **Credential and endpoint rotation.** When a Domain's certificate, private key, or SSH address changes, the Domain's generation advances: existing transports are drained, transports still being established under the old generation are discarded on completion, and new transports are built from the new credentials.
- **Activity tracking.** Channel reads and writes refresh transport activity so that only genuinely idle transports are reclaimed.

## Design choices

- **SSH relay instead of VPN connectivity.** The relay rides on plain TCP and per-Domain SSH certificates, so data-plane clusters need no inbound reachability and no underlay network changes; see the [network package documentation](../README.md#design-choices) for the full trade-off.
- **Failure classification over blanket teardown.** Errors are classified before a transport is condemned: definite transport-level failures abort the transport immediately, while ambiguous conditions such as a keepalive timeout drain it, letting active channels finish within a grace period. This avoids cutting healthy traffic on a transient stall.
- **Manager-owned recovery.** Reconnection runs under the manager's lifetime rather than a caller's request context, so a short-lived caller cannot abort recovery that other callers are waiting on.

## Failure and recovery

- Failed reconnection attempts back off exponentially with jitter up to a configured ceiling; the backoff resets after a successful connection or a credential change.
- Each transport is probed with periodic SSH keepalives: a failed probe aborts the transport; a timed-out probe drains it with a grace period.
- A background cleanup loop closes idle transports past the idle timeout, retires transports past the maximum age (draining them first if channels are active), and removes Domain entries that have no transports, no in-flight recovery, and no recent use, clearing their credentials.
- Closing the manager cancels in-flight recovery, closes all transports, and causes subsequent dials to fail with a closed error.

## Dependency direction

The package depends on `golang.org/x/crypto/ssh`, certificate decoding from `pkg/auth/cert`, and logging. It is consumed by NodeServer (through the Agent's container network adapter); it does not import other `pkg/network` packages or control-plane packages.

## Adding or changing an implementation

Unit tests live beside the code (`go test ./pkg/network/sshdialer/...` from `apps/rlark`). Behavioral changes to pooling, reconnection, or draining must also pass the long-running conformance suite described in the [conformance test documentation](./tests/README.md).
