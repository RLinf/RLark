# Embodied Device Onboarding

## GPU Clusters vs. Embodied Devices

RLark can manage two types of compute resources. See [GPU Cluster Onboarding](data-plane.md) for standard GPU cluster onboarding.

| | GPU Cluster Onboarding | Embodied Device Onboarding |
|---|---|---|
| **Target** | Cloud / on-prem GPU clusters | Edge clusters with robots, cameras, or other physical devices |
| **Agent** | `rlark-agent` connects the cluster to the control plane | Same Agent, plus a **Device Plugin** to register devices |
| **Resources** | `nvidia.com/gpu`, CPU, memory | `rlinf.io/device-*` (robots, cameras, etc.) |
| **Workload** | Standard RL training with Ray | RL training that interacts with real hardware (robots, cameras) |
| **Networking** | Cluster-internal or cross-cluster via Domain | May require host device passthrough or macvlan for fixed-IP robots |

Both follow the same [cluster certificate flow](data-plane.md). The key difference is **what runs on the cluster after onboarding**: a GPU cluster only needs the Agent, while an embodied edge cluster also needs the **Embodied Runtime** to discover and manage physical devices.

## What is Embodied Runtime?

The Embodied Runtime (`apps/embodied-runtime`) enables robots and cameras to participate in RLark training jobs as schedulable devices. It consists of a Kubernetes Device Plugin, gRPC-based controllers for ROS 1, ROS 2, and cameras, and CLI tools for device interaction. For a deep dive into internals, see [Embodied Runtime Reference](../developer-guide/embodied-runtime-reference.md).

## Architecture

The Embodied Runtime has three layers:

| Layer | Component | Description |
|-------|-----------|-------------|
| Device Plugin | `device-plugin` | Registers device resources (`rlinf.io/device-*`) with Kubernetes |
| Controllers | `ros-controller`, `ros2-controller`, `camera-controller` | gRPC services that manage device lifecycle |
| Webhook | Mutating Webhook | Optionally injects a `devinit` init container for macvlan networking |

### How It Works

1. **Device Plugin** registers with kubelet and advertises `rlinf.io/device[-<model>]` resources.
2. On `Allocate`, it mounts the host socket directory (`/var/run/rlark`) read-only at `/var/run/rlark-device` and injects the CLI binary directory (`/opt/rlinf/bin`) into the requesting pod, along with `RLINF_EMBODIED_*` environment variables.
3. User pods use the mounted CLIs (or gRPC directly) to control hardware.

Workload containers should use the injected `RLINF_EMBODIED_*_SOCKET_PATH` variables rather than hard-code host paths. The separate read-only mount protects the host directory and avoids conflicts with workload mounts at `/var/run/rlark/ssh` and `/var/run/rlark/processes`. When the webhook is enabled, temporary initialization or listener failures are retried at a limited rate until success or shutdown, without blocking device allocation. With `failurePolicy: Ignore`, pods may still be admitted without initialization during recovery; existing pods are not retroactively injected.

Addon Ready waits for workloads to observe the latest generation and for all desired replicas to use the current configuration and be Ready. It does not check minReadySeconds or guarantee webhook capability readiness. Strategies that retain old pods, such as partitioned or OnDelete updates, remain pending until the old pods are replaced.

## Prerequisites

- Kubernetes cluster with compatible edge nodes
- Go 1.26+ (for building from source)
- Docker (for container images)
- Host devices accessible on the target nodes
- `hostPID: true` and `privileged: true` for robot controllers (ROS 1 requires PID namespace access)

## Deployment

### Helm (Recommended)

Direct deployment with the Embodied Runtime Helm chart supports ROS 2 through `config.ros2`. The RLark Addon provides an optional `ros2Enabled` switch; use its Advanced configuration (YAML) (`chartValues`) to configure native `config.ros2` settings.

ROS, Camera, ROS2, and Webhook are optional and disabled by default. Their Addon switches offer true and false and default to false; these switches override the corresponding enabled fields in advanced YAML. Images and controller configuration take effect only when the corresponding controller is enabled. Advanced configuration (YAML) accepts a single native YAML mapping for model, hostDevices, controller types, and other settings. Precedence: component defaults < advanced YAML < individual parameters (including switch defaults) < managed namespace; maps merge recursively and lists replace in full.

```bash
helm install embodied-runtime ./apps/embodied-runtime/charts/embodied-runtime \
  --namespace rlark-system \
  --create-namespace \
  --set config.ros.enabled=true \
  --set config.camera.enabled=true
```

### Device Plugin Configuration

Configure the device plugin with the devices available on your nodes:

```yaml
# device-plugin-config.yaml
device_count: 1

host_devices:
  - host_path: /dev/video0
  - host_path: /dev/ttyUSB0
    permissions: rw

host_macvlans:
  - host_nic: eno1
    name: macvlan0
    ip: 172.16.0.0/24
    # gateway: 172.16.0.1

camera:
  manager_mode: local
  socket: /var/run/rlark/camera-ctrl.sock

ros:
  manager_mode: local
  socket: /var/run/rlark/ros-ctrl.sock

ros2:
  manager_mode: disabled
  socket: /var/run/rlark/ros2-ctrl.sock
```

Each controller supports `disabled` (do not start), `local` (run as a device plugin subprocess), and `pod` (run as a dedicated Pod managed by the device plugin).

### Host Device Passthrough

For simple devices like USB cameras, use `host_devices` to pass through device files directly:

```yaml
host_devices:
  - host_path: /dev/video0
    # container_path: /dev/video0
    # permissions: rwm
```

### Macvlan for Network Robots

For robots with fixed IP addresses on the network, use `host_macvlans`:

```yaml
host_macvlans:
  - host_nic: eno1
    name: macvlan0
    ip: 172.16.0.0/24
    # ip_start: 172.16.0.100
    # ip_end: 172.16.0.149
    # gateway: 172.16.0.1
```

For automatic selection, omit both `ip_start` and `ip_end` (this `/24` starts at `.100` and wraps after `.254` to `.1`) or specify both as inclusive, usable IPv4 bounds within the subnet. Fixed host addresses cannot specify bounds. On a shared LAN, use `nodeOverrides.<node>.host_macvlans` to give nodes disjoint ranges such as `.100–.149` and `.150–.199`, excluding DHCP, gateways and fixed devices. Coordination is node-local; external devices may ignore ARP.

Exhaustion, conflicts, scan errors or active probe errors during configured Setup fail initialization. Check plugin logs, interface permissions and pool capacity before retrying. Upgrading does not change running Pods. For existing duplicates, retain one holder, recreate the others individually and check `ip -4 addr show dev macvlan0`. See [allocation and visibility limits](https://github.com/RLinf/RLark/blob/main/apps/embodied-runtime/pkg/netmac/README.md).

Standalone Helm installs leave `webhook.enabled` off by default. Enable it and configure `config.hostMacvlans` or a non-empty `nodeOverrides.<node>.host_macvlans` list. The built-in RLark Addon uses chart defaults (empty model, controllers and webhook disabled). Its **Host macvlan configuration** (`hostMacvlans`) parameter does not enable the webhook; set its `webhookEnabled` switch to true when automatic devinit injection is required. The plugin DaemonSet also derives `hostPID` from these lists. Business Pods do not gain `hostPID`, `hostNetwork`, or privileged mode.

Each plugin starts its webhook when `--webhook` is enabled, including nodes without local host macvlans, so same-model endpoints provide consistent admission behavior. The handler matches that plugin’s resource and injects one `rlark-devinit` init container with one unit of that resource in requests/limits. Allocate supplies the socket and binary mounts; setup uses the workload node’s local device service. Devinit skips hostNetwork Pods and skips setup when no local setup socket exists. Heterogeneous models behind a shared webhook Service are not covered by this matching behavior.

When using the chart with webhook enabled, removing all host macvlan configuration omits networking resources. The Agent preserves runtime-owned webhook `caBundle` on apply and cleans up owned resources recorded in the Addon inventory. `failurePolicy` remains `Ignore`: admission can proceed without initialization while the webhook is unavailable.

Upgrade Agent and Gateway for the embedded chart/catalog and UI for the device editor. No CRD change is required. Do not manage the same device-plugin resources simultaneously through an Addon and a separate Helm release.

### Controller Pods

For full controller pod specs, manager modes, and networking details, see [Embodied Runtime Reference](../developer-guide/embodied-runtime-reference.md).

## Verification

After deployment, verify the Embodied Runtime is working:

```bash
# 1. Check device plugin is running
kubectl get pods -n rlark-system -l app.kubernetes.io/name=embodied-runtime,app.kubernetes.io/component=device-plugin

# 2. Verify device resources are registered
kubectl describe node <node-name> | grep rlinf.io/device

# 3. Test robot discovery (inside a Worker)
rosctr list

# 4. Test camera discovery (inside a Worker)
camctr list
```

## Safety

When deploying with real robots:

- Deploy controllers only on compatible edge clusters
- Validate discovery and allocation with a non-production device first
- Confirm host runtime dependencies and device access permissions
- Use the [safety checklist](../developer-guide/device-integration.md#safety-requirements-for-real-devices) before operating real hardware

## Reference

| Resource | Path |
|----------|------|
| Embodied Runtime Reference | [Full technical reference](../developer-guide/embodied-runtime-reference.md) |
| Embodied Runtime README | `apps/embodied-runtime/README.md` |
| Deployment Examples | `apps/embodied-runtime/docs/examples.md` |
| gRPC API Reference | `apps/embodied-runtime/docs/proto-api.md` |
| Helm Chart | `apps/embodied-runtime/charts/embodied-runtime/` |
| Device Integration Guide | [New Device Integration](../developer-guide/device-integration.md) |
