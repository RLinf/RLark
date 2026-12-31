# Core Capabilities

RLark provides a unified control plane for heterogeneous embodied-intelligence infrastructure, spanning cloud GPU training, cross-cluster collaboration, and edge device deployment.

## Capability and maturity matrix

Workload execution runs through a workload runtime, so orchestration inherits that runtime's maturity and supported subset. Kubernetes execution and restricted local Docker UniversalPod execution are preview capabilities.

| Capability | Maturity | Scope |
|------------|----------|-------|
| Kubernetes workload runtime | Preview | Implemented and suitable for evaluation; production stability is not yet guaranteed |
| Raw workload runtime | Planned | Workloads cannot run on Raw |
| Task → UniversalPod / local Docker node execution | Preview | Explicit node binding and opt-in local execution; limited fields, full user-management acceptance pending. See the [API boundary](../api/reference.md#universalpod-control-plane-preview) |
| Docker / Raw independent node management | Development | Linux authenticated node services and durable labels; execution is the separate opt-in Docker preview above, not Raw support or managed rollout; see [node service access](../admin-guide/node-service-access.md) |
| Cross-cluster resource model (Domain, Node) | Available | Multi-site GPU clusters and edge devices are managed through Domain and Node resources |
| Declarative Job/Task orchestration | Preview | Distributed training and Ray cluster definitions; executed by the preview Kubernetes runtime |
| Cross-cluster Pod networking | Preview | TUN device, gVisor netstack, and SSH relay through the control-plane Server, on the Kubernetes runtime |
| X.509 and SSH certificate authentication | Available | Agent access, Domain-scoped cross-cluster forwarding, and user SSH authentication |
| Interactive development (SSH, WebTerminal) | Available | Worker inspection and shell access from the console |
| Embodied Runtime device integration | Preview | Camera, ROS and ROS 2 device plugins and runtime controllers with [per-role device requests](../user-guide/jobs.md#request-devices-for-workers) |
| Per-cluster Gateway access | Preview | [Direct Pod logs and WebTerminal](../deployment.md#optional-direct-cluster-access-preview) for centrally managed Kubernetes clusters |
| Observability (Prometheus metrics, Pod logs, web UI) | Available | Metrics endpoints, real-time Pod log streaming, and the management console |
| Account, role, and permission management | Partial | Basic authentication and tenancy exist; finer-grained role and permission management is planned |

## What each capability covers

- **Multi-cluster resource management** — onboard data planes and view usable compute and embodied devices consistently. The management API is Kubernetes-compatible and can use the deployed kcp API server or a configured Kubernetes API.
- **Embodied AI workload orchestration** — one declarative Job/Task abstraction covers the path from cloud GPU training (RL/LLM) to edge deployment on robot arms, sensors, and cameras.
- **Job orchestration** — describe distributed jobs as coordinated Tasks across available compute resources, including Ray cluster definitions.
- **Cross-cluster networking** — connect workloads through TUN, gVisor netstack, and SSH relay without requiring direct inbound connectivity between data-plane clusters. This is a relay path, not a general-purpose NAT traversal mechanism.
- **Certificate system** — dual-layer X.509 and SSH certificates cover Agent enrollment, Domain-scoped forwarding authentication, and user SSH login.
- **Interactive development** — inspect Workers, copy SSH commands, and open WebTerminal sessions from the console.
- **Embodied Runtime** — expose robots and cameras as schedulable resources through device plugins and runtime controllers.
- **Control and governance** — manage scheduling, metadata, access, storage, and operational status from the administrator console.
- **Observability** — Prometheus metrics, real-time Pod log streaming, and the web management UI.

## Planned

- Broader workload support for the Docker preview
- Raw runtime support for hosts and edge devices without a container orchestrator
- More complete account, role, and permission management
- Continued web UI usability and workflow improvements
- Cross-cluster network throughput, latency, and resource-efficiency optimizations

Continue with [Core Concepts](../concepts.md), then follow the [Quick Start](../quickstart.md) for an end-to-end deployment.
