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

## Key mechanisms

### Pod aliases in `/etc/hosts`

A Pod can carry extra hostnames through the `rlark.io/aliases` Pod annotation. The Agent reports them to the management plane as `spec.aliases` on the Pod, the Domain controller publishes each alias with its domain IP in `DomainPeer.spec.pods`, and the Agent expands every published alias into a `<alias>.<domain-suffix>` hosts entry alongside `<pod-name>.<domain-suffix>`.

Publication and consumption are split across two endpoints served by NodeServer on the local Unix socket. `GET /get_hosts` returns the full host map and its version; `GET /watch_hosts?version=` blocks until the version differs. A matching version answers `204 No Content`, a changed map answers `200` with an `ETag` holding the new version, and a watch timeout also answers `204` so the caller re-arms. The version is a digest of the JSON host map, so it changes only when the map content changes.

The sidecar owns only a delimited region of `/etc/hosts`, between `# BEGIN rlark sidecar` and `# END rlark sidecar`. It replaces that region on each update, leaves the rest of the file untouched, and repairs the region on a one-second ticker if something else overwrites it. A hosts file that is empty or lacks `localhost` is treated as invalid and left unmodified, which keeps a broken base file from being replaced with only managed entries. When the NodeServer does not serve `watch_hosts` (404 or 405), the sidecar falls back to polling `get_hosts`.

Alias values are not validated for syntax or collisions, and a later entry for the same host name wins in the host map. Only trusted Pod-template authors should set the annotation, and the management Pod and DomainPeer fields are controller-reported data rather than a routing override.

## Design choices

**SSH transports instead of a VPN.** VPN solutions require opening and configuring the underlying network, which is complex across heterogeneous clusters. SSH transports are plain TCP and need no network infrastructure changes; SSH certificates give fine-grained, per-Domain authorization; connection multiplexing amortizes handshake cost; and the same mechanism natively supports user authentication through SSH public keys.

**TUN + gVisor netstack instead of iptables/CNI.** iptables- and CNI-based interception modifies node network configuration and requires node-level privileges and coordination with the cluster's CNI. The TUN + gVisor approach runs in userspace (creating the TUN device still requires a privileged container), handles the required protocol processing inside the sidecar, and is injected per Pod, decoupled from business containers and from the cluster's network plugin.

## Failure and recovery

Transport-level failure handling (reconnection, keepalive, draining, credential rotation) is owned by `sshdialer`; see its [Failure and recovery](./sshdialer/README.md#failure-and-recovery) section. NodeServer and the sidecar treat a failed dial as a per-connection error surfaced to the application.

## Dependency direction

`sidecar` depends on `tun` and on `nodeserver` types; `nodeserver` consumes dialers from `sshdialer` and routing information provided by the Agent. Nothing in this tree imports control-plane packages; the control-plane Server implements the relay endpoint independently.
