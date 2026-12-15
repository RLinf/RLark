# NodeServer

## Scope

NodeServer is the node Agent's routing service. It accepts local sidecar traffic through a Unix
socket, obtains peer credentials, resolves routes through the injected container network adapter,
and forwards traffic to a direct target or an SSH relay. It does not own Domain policy, transport
pool recovery, workload reconciliation, or deployment rollout ordering. Cross-package networking
mechanisms belong to the [network package](../README.md).

## Package map

- `config.go` -- listener configuration and the existing connection drain budget.
- `publication.go` -- prepared listener, stable-entry observation, publication and identity-fenced cleanup.
- `publication_lock_unix.go` -- context-aware cooperative filesystem locking on Linux and macOS.
- `publication_lock_other.go` -- explicit rejection on unsupported platforms.
- `server.go` -- listener lifecycle, connection setup, tracked forwarding and shutdown.
- `types.go` -- sidecar forwarding protocol types.

## Interactions and contracts

The configured stable socket entry is a relative symlink to a private `.nodeserver-*.sock` in
the same directory. Existing canonical relative links, including older numeric private names,
are readable; an unchanged canonical dangling link may be replaced. Regular files, direct
sockets, absolute/external links and links to non-sockets are rejected, not adopted or deleted.

The directory must be controlled by trusted operators. Linux and macOS cooperating instances
use `<stable-socket>.lock`, a retained regular file created with mode `0600`. Instances require
compatible filesystem permissions and `flock` support. The lock does not fence older Agents
that ignore it or arbitrary filesystem writers. Unsupported platforms fail rather than publish
without locking. This is local conflict detection, not installation identity, distributed
authorization or a rule selecting the newest Agent revision.

Peer credential and route providers must honor their contexts. Target query parameters still
travel in the forwarding protocol but are not logged by NodeServer.

## Key mechanisms

### Prepared publication and cleanup

Preparation acquires the cooperative lock before creating a private socket. It opens a unique
private listener before exposing it and records both the stable link
and its target socket identity under the cooperative lock. Publication rechecks the private
socket and the frozen stable observation, then atomically renames a temporary relative symlink
over the stable entry. A stale candidate fails with `ErrSocketPublicationConflict` rather than
refreshing its observation or overwriting an intervening publication. Repeating publication is
idempotent only while that exact link and socket remain current. A disappeared or replaced
predecessor socket also invalidates the observation even when the link text is unchanged.

The listener disables automatic pathname removal. Close marks the prepared listener closed;
cleanup then removes only its exact private socket identity. Replaced sockets, files or links
are preserved and reported as conflicts. Cleanup never changes the stable link, which can
remain dangling after the current instance stops. Lock waits honor cancellation; exit/error
cleanup uses a five-second context budget to acquire the lock.

A lock acquisition failure during preparation creates no private socket. If observing the stable
entry fails after the private socket identity is captured, preparation closes the listener and
cleans up that exact socket while retaining the already-held lock, without reacquiring it or
depending on the startup context. Cleanup errors are joined with the preparation error.

### Setup and draining

Peer credential lookup has a 30-second context budget. After lookup, reading the target header,
resolving the route, dialing and writing the forwarding header share a separate 30-second setup
budget. Cancellation closes setup connections even if they lack socket deadline support.
Successful setup removes these cancellation hooks, so setup timers do not limit established traffic.

Normal shutdown stops admission and closes the private in-memory HTTP service before waiting
for tracked workload connections under the configured drain budget. Unexpected listener errors
also drain tracked connections before returning. Drain timeout cancels pending setup contexts
and closes both tracked ends; a late dial result is closed instead of becoming untracked.
Cancellation cannot forcibly terminate an arbitrary blocked provider. No connection retry or
replay is added.

The drain budget defaults to 30 minutes and applies to unexpected listener errors as well as
normal shutdown. On a listener error, NodeServer marks the Agent NotReady and closes admission
and the private HTTP service, but returns the error only after draining. Existing workload relays
may continue during this interval. The stable symlink remains pointed at the closed listener's
private socket until post-drain cleanup removes that socket; new sidecar connections are refused.
Cleanup leaves the stable link dangling.

The standard node Agent deployment uses a readiness probe, not a liveness probe. NotReady alone
does not trigger a Kubernetes restart; the NodeServer error has not yet reached the Agent's fatal
error path during draining. The budget bounds the wait before forced connection closure, not
total return time: after expiry, NodeServer still waits for connection handlers to finish. A
provider that ignores cancellation can delay return indefinitely.

## Design choices

Observation fencing plus atomic replacement prevents cooperating stale candidates from
overwriting a publication without assigning upgrade priority. Retaining the stable link and
lock file avoids deleting another instance's entry or splitting the cooperative lock domain.
Conservative conflict rejection trades startup availability for preservation of uncertain objects.

## Failure and recovery

Failed lock acquisition or identity verification still closes the private listener, preserves the
uncertain object and reports an error. There is no automatic predecessor restoration, stale-ticket
refresh or crash-time orphan deletion. Investigate publication conflicts and restart the candidate
to prepare a fresh observation; operator precautions are in the
[Agent guide](../../../docs/admin-guide/agent.md#local-nodeserver-socket-publication).

Established connections can continue while the stable entry changes, but a crash can interrupt
them. This does not establish end-to-end rolling-upgrade continuity or enable DaemonSet surge.
Routing credentials, Agent readiness and deployment topology retain their own contracts.

## Dependency direction

The node Agent constructs NodeServer with routing/credential dependencies; NodeServer consumes
the container adapter and SSH dialers without importing Gateway or administration execution.
The sidecar consumes the socket protocol; control-plane relay forwarding belongs to Server.

## Adding or changing an implementation

From `apps/rlark`, run:

```bash
go test ./pkg/network/nodeserver ./pkg/network/sidecar ./pkg/agent/...
go test -race ./pkg/network/nodeserver -count=1
```

Preserve protocol compatibility and cover stale publication, predecessor disappearance, private
path replacement, lock cancellation, close-before-cleanup, shutdown during setup and late dial
results. Keep the operational English and Chinese guidance synchronized with failure behavior.
