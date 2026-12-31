# netmac

## Scope

`SetupNode` allocates IPv4 addresses for Linux device-plugin requests. Standalone ROS controllers do not participate in this allocator.

## Key mechanisms

The plugin pins the target namespace and locks the shared host file `/var/run/rlark/macvlan.lock` through observation, planning, creation and verification. Each request counts IPv4 addresses in distinct network namespaces visible through host PID entries and the host's `/run/netns` mounts. The count distinguishes a unique existing address from a duplicate. This conservatively excludes addresses on unrelated interfaces. Namespaces held only by an open descriptor or by mounts elsewhere are outside the observation scope.

Fixed addresses and gateways are reserved before automatic selection. The default candidate order covers the first `/24` slice of wider networks. Explicit bounds use numeric order. Active ARP on the parent NIC checks remaining candidates in batches; silence cannot override a local reservation. The lock only coordinates writers sharing that file. See the [operator guide](../../../rlark/docs/admin-guide/embodied-runtime.md) for pool configuration.

## Failure and recovery

Matching existing macvlans are checked read-only. A failed request rolls back newly created interfaces; an unexpected existing interface requires operator investigation. After restart or namespace deletion, the next request observes current addresses without replaying leases. The plugin needs host PID visibility, namespace access and raw Ethernet sockets. Probe errors fail automatic selection; a completed window without a response cannot rule out a silent external device.

## Adding or changing an implementation

Run `go test -race ./pkg/netmac ./pkg/deviceplugin ./cmd/devinit` from `apps/embodied-runtime`. Verify concurrent Pod creation, retry, deletion and plugin restart on an isolated privileged Linux node.
