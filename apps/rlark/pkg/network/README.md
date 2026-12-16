# Cross-Cluster Pod Networking

## Scope

This package tree implements the data-plane side of RLark's cross-cluster Pod network: intercepting Pod traffic inside the Pod, routing it on the node, and carrying cross-cluster traffic over authorized SSH transports to the control-plane Server. Routing policy comes from Domain and DomainPeer information; relay forwarding on the control plane belongs to the Server, not to this tree.

## Package map

- `sidecar/` -- in-Pod component: obtains the Pod's virtual IP and subnet prefix, intercepts outbound traffic through the TUN device and gVisor netstack, hands it to the local NodeServer over a Unix socket, and runs the proxy listener that accepts inbound connections for the Pod.
- `nodeserver/` -- node-scoped routing service managed by the node Agent: accepts sidecar connections over the Unix socket, resolves target virtual IPs, dials same-cluster targets directly, and relays cross-cluster targets through the Domain's SSH transport. See the [NodeServer documentation](./nodeserver/README.md) for socket publication and connection lifecycle contracts.
- `sshdialer/` -- SSH transport pooling: maintains multiplexed SSH connections per Domain and returns Domain-bound dialers. See the [SSH dialer documentation](./sshdialer/README.md).
- `tun/` -- TUN device handling and the gVisor-netstack-based interception of TCP, UDP, and ICMP traffic, plus the userspace proxy between the netstack and the sidecar.

## Interactions and contracts

- The sidecar talks only to its local NodeServer; it never makes routing decisions itself, so the decision is consistent regardless of where the sidecar runs.
- NodeServer resolves targets through the `ContainerNetworkAdapter` (in `pkg/agent/container`), which maps a virtual IP to either a direct in-cluster dial or a cross-cluster relay through the Server.
- The SSH dialer provides healthy, authorized transports bound to one Domain; authorization is carried by the Domain's SSH certificate, and the Server forwards relayed traffic to the target cluster's NodeServer.
- The relay removes the need for direct inbound reachability between data-plane clusters; it is not a general-purpose NAT traversal mechanism.

## Design choices

**SSH transports instead of a VPN.** VPN solutions require opening and configuring the underlying network, which is complex across heterogeneous clusters. SSH transports are plain TCP and need no network infrastructure changes; SSH certificates give fine-grained, per-Domain authorization; connection multiplexing amortizes handshake cost; and the same mechanism natively supports user authentication through SSH public keys.

**TUN + gVisor netstack instead of iptables/CNI.** iptables- and CNI-based interception modifies node network configuration and requires node-level privileges and coordination with the cluster's CNI. The TUN + gVisor approach runs in userspace (creating the TUN device still requires a privileged container), handles the required protocol processing inside the sidecar, and is injected per Pod, decoupled from business containers and from the cluster's network plugin.

## Failure and recovery

Transport-level failure handling (reconnection, keepalive, draining, credential rotation) is owned by `sshdialer`; see its [Failure and recovery](./sshdialer/README.md#failure-and-recovery) section. NodeServer and the sidecar treat a failed dial as a per-connection error surfaced to the application.

## Dependency direction

`sidecar` depends on `tun` and on `nodeserver` types; `nodeserver` consumes dialers from `sshdialer` and routing information provided by the Agent. Nothing in this tree imports control-plane packages; the control-plane Server implements the relay endpoint independently.
