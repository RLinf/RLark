# Technical Architecture

## 1. Design Goals

RLark is an embodied intelligence cloud-native management platform for cross-cluster, multi-runtime scenarios. Core design goals:

1. **Cloud-to-Edge workload orchestration**: From cloud GPU training (RL/LLM) to edge deployment (robot arm, sensor, camera), unified declarative abstraction across the full embodied AI pipeline
2. **Multi-runtime data plane**: Kubernetes provides unified management for cloud GPU clusters and edge devices, completing the path from cloud training and cross-cluster collaboration to embodied device deployment; Docker and Raw runtimes will extend coverage to additional lightweight edge scenarios
3. **Cross-cluster resource pooling**: Unify GPU clusters and edge devices distributed across different regions into a single logical resource pool
4. **Direct Pod-to-Pod network communication**: Embodied AI workloads require real-time communication between training actors and edge robots, requiring cross-cluster Pods to establish direct TCP connections
5. **Security isolation**: Multi-tenant embodied AI tasks require network isolation — different teams/projects must not access each other's devices or data

## 2. Overall Architecture

RLark uses a **control plane—data plane** separation architecture. The control plane uses kcp as its Kubernetes-compatible API server, while Agents connect cloud GPU clusters and edge Kubernetes nodes through one management plane. The optional **embodied-runtime** Device Plugin runs on Kubernetes nodes equipped with robot (ROS 1/2) or camera hardware and exposes those devices as Kubernetes resources; future Docker and Raw data plane runtimes will extend coverage to additional lightweight edge environments.

![System Architecture](images/architecture.svg)

## 3. Control Plane Components

### 3.1 Server

Server is the core of the control plane, responsible for managing all Agent and external client connections.

**Key Responsibilities**:

| Function                | Role                                                                                       |
| ----------------------- | ------------------------------------------------------------------------------------------ |
| Agent Tunnel Management | Maintains the reverse tunnels that Agents originate; control-plane traffic to data plane clusters flows through them |
| Certificate Signing     | X.509 and SSH certificate issuance and revocation for agent, domain, and user SSH roles    |
| SSH Service             | Authenticates user SSH sessions and forwards them to target Pods through Agent tunnels    |
| Peer Interconnection    | Server-to-Server connection management                                                     |
| K8s Proxy               | Forwards K8s API requests to data plane clusters via Agent tunnels                         |
| Pod Lookup              | Caches Pod location so SSH forwarding can resolve the Agent that owns a target Pod        |

**Agent connections**: an Agent originates the tunnel to the Server and authenticates with its client certificate; the Server authorizes the connection and broadcasts the Agent's presence so that control-plane components can reach the Agent's local services. For connection handling details see the [Agent package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md).

Server also admits development-stage independent node services and publishes
their authenticated observations into the management API, without granting
workload or tunnel capabilities. See [Server package boundaries](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md).

### 3.2 Gateway

Gateway is the user-facing HTTP API application. It authenticates callers and exposes CRD operations, certificate and SSH-key management, storage, cluster, and job log endpoints, proxying data plane requests through the Server; it also exposes Prometheus metrics. Gateway does not implement resource lifecycle logic itself — that belongs to the Controller-Manager and Agents — or administration execution. See the [API Reference](api/reference.md) for HTTP contracts and the [Gateway package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark-gateway/pkg/gateway/README.md) for implementation boundaries.

### 3.3 Controller-Manager

Controller-Manager runs in the control plane, coordinating the lifecycle of high-level resources.

**Controller List**:

| Controller          | Responsibility                                                               |
| ------------------- | ---------------------------------------------------------------------------- |
| Job Controller      | Split Job into Tasks, converge Job status from observed Task status           |
| Domain Controller   | Manage Domain CRD, allocate IP subnets, sign DomainPeer certificates         |
| Task Controller     | Aggregate Node reports for Kubernetes Tasks; compile and persist explicitly bound UniversalPod intent for the Docker control-plane preview |
| Node Controller     | Watch Node registration/offline events                                       |
| Cluster Controller  | Reconcile cluster membership and management/Worker health according to explicit topology |
| Upgrade Controller  | Manage cluster upgrades, create ClusterUpgradeJob per target cluster         |

Job phase semantics are described in the [Concepts page](concepts.md#6-job).

The control-plane Task Host uses the shared execution framework and a typed
UniversalPod Provider. Its responsibility ends at desired resources and their
observed status; node delivery and Docker execution are outside this assembly.
Server supplies scoped node access; an explicitly enabled Docker node Agent
assembles the shared node Runner and local Driver. The Driver owns Engine effects
and observation, not Task compilation or global placement. See the
[node execution package](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/node/README.md).
See the [shared execution package](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/execution/README.md)
and [preview capability boundary](api/reference.md#universalpod-control-plane-preview).

Independent-node health aggregation is a control-plane responsibility, not a
Cluster Agent substitute for workload execution. See [Cluster controller boundaries](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/controllermanager/cluster/README.md).

### 3.4 Cluster Upgrade

RLark upgrades data-plane clusters in batches. `UpgradeJob` expresses operator intent for a set of clusters (upgrade image, target clusters, strategy); one `ClusterUpgradeJob` per target cluster is the durable per-cluster desired state that the local Agent reconciles. Fan-out, concurrency throttling, and aggregate reporting stay in the control plane while each cluster converges independently, so one cluster's failure does not block another's.

**Component boundaries**:

| Component | Responsibility |
|-----------|----------------|
| Upgrade controller (control plane) | Fan out `UpgradeJob` into per-cluster `ClusterUpgradeJob`s, throttle creation, aggregate status |
| Cluster Agent (data plane) | Reconcile `ClusterUpgradeJob`: launch the upgrade executor, observe its outcome, record new cluster state |
| Upgrade executor (`rlark-upgrade`) | Pre-check, replace components, health-check, and roll back in place |

Each cluster's Agent watches its own `ClusterUpgradeJob`, launches the self-contained upgrade executor, and reports the observed outcome; the controller aggregates per-cluster results back into the `UpgradeJob` status.

For the resource schemas see the [CRD Schema Reference](reference/crd.md). For per-cluster and batch phase semantics, aggregation rules, concurrency behavior, and the operator workflow see [Cluster Upgrade](admin-guide/upgrade.md). For the rollback design, health checks, and the executor exit-code contract see the [rlark-upgrade package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlarkadm/pkg/upgradeexecutor/README.md); for the driver and state-store contracts and the Agent-side coordination see the [clusterupgradejob package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/clusterupgradejob/README.md).

### 3.5 Administration tools

The administration application assembles install, uninstall, and upgrade operations. `rlarkadm` manages deployment components, `rlarkctl` provides operator-only Server access, and `rlark-upgrade` executes cluster upgrades. These tools consume shared deployment configuration and core APIs; they do not own resource reconciliation or platform-user identity. See the [administration package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlarkadm/pkg/administration/README.md), [CLI reference](reference/cli.md), and [deployment guide](deployment.md).

## 4. Data Plane Components

### 4.1 Agent

The same binary also provides development-stage Docker/Raw independent node
management and opt-in local Docker execution, without Kubernetes workload or NodeServer components. Its boundary
and dependencies are documented in the [Agent package](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md).

Agent is deployed in each data plane cluster with two operating modes:

| Mode      | Component    | Responsibility                                                                                                                   |
| --------- | ------------ | -------------------------------------------------------------------------------------------------------------------------------- |
| `cluster` | clusterAgent | Resource sync: Pull controllers (control plane CR → local k8s resources) + Push controllers (local k8s state → control plane CR) |
| `node`    | nodeAgent    | Network routing: Runs NodeServer and handles cross-cluster Pod traffic forwarding; monitors local image pull progress for relevant Tasks without initiating pulls |

Task-side pre-pull and node-side image monitoring have separate responsibilities;
see the [image monitoring package](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/imagepull/README.md).

Connections are originated by the Agent toward the Server; the control plane does not dial into a data plane cluster. This keeps data plane clusters free of inbound reachability requirements and makes the Agent the only component holding data plane credentials.

**clusterAgent Controllers**:

Kubernetes Task execution is assembled as one complete, single-Runtime unit that owns Task reconciliation, Workload Adapter selection, scoped observation, and management Task resync. It deliberately does not own Node and Pod reporting, node-scoped services, or networking, and it does not add Docker or Raw execution or node assignment. See [Runtime assembly boundaries](developer-guide/runtime-provider.md#capability-to-package-documentation-index).

```mermaid
graph LR
    subgraph mgmt["Control Plane (kcp)"]
        task[Task CR]
        node[Node CR]
        pod[Pod CR]
    end

    subgraph local["Local Cluster (kind/k8s)"]
        deploy[Deployment]
        k8snode[K8s Node]
        k8spod[K8s Pod]
    end

    task -->|Pull Controller| deploy
    node -->|Push Controller| k8snode
    pod -->|Push Controller| k8spod
```

**Pull direction** (control plane → local cluster): the Agent derives the desired local workload from the Task, converges the cluster toward it, and cleans up the owned workload when the Task is deleted.

**Push direction** (local cluster → control plane): the Agent observes local Pods and Nodes and publishes observed state as Task Status, Pod CRs, and periodic Node reports (addresses, capacity, GPU count).

The Agent's responsibility ends at reconciling Tasks into local workloads and reporting observed state within the scopes it is trusted to watch; semantic interpretation of control-plane resources such as Jobs and Domains stays in the control plane. The in-process Kubernetes implementation is the only production workload path; versioned Runtime Provider and Workload Adapter gRPC contracts exist for future external implementations, but the default Task controller does not select remote implementations. See [Runtime, Workload, and Environment Boundary](developer-guide/runtime-provider.md).

For claim and ownership handling, observation scoping, failure recovery, and the legacy compatibility paths, see the [Agent package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/README.md) and the [Kubernetes Task controller documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/README.md).

### 4.2 Network Sidecar

When a Task has a domain, a trusted Kubernetes Environment Handler injects the network sidecar into the workload's Pod template so the Pod joins RLark's virtual network. The injection and validation mechanics are described in the [Kubernetes Environment Handler documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/environment/kubernetes/README.md); the related configuration switch is documented in [Agent sidecar containers mode](reference/configuration.md#agent-sidecar-containers-mode).

**Dual Role**:

```mermaid
graph LR
    subgraph outbound["Outbound"]
        o1[Pod Process] --> o2[TUN Device] --> o3[gVisor Netstack] --> o4[Unix Socket] --> o5[NodeServer] --> o6[SSH Tunnel] --> o7[Target Pod]
    end

    subgraph inbound["Inbound"]
        i1[Remote NodeServer] -->|TCP| i2[Sidecar Proxy] --> i3[Target Pod Process]
    end
```

**Sidecar responsibilities**:

- Obtains the Pod's virtual IP and subnet prefix from NodeServer.
- Runs a proxy listener that accepts connections forwarded from other Pods.
- Intercepts Pod outbound traffic through a TUN device and gVisor netstack.
- Hands outbound traffic to NodeServer over a Unix socket for routing.
### 4.3 NodeServer

NodeServer runs on each node (managed by nodeAgent), handling node-level network routing.

**Core Functions**:

- Accept Unix socket connections from Sidecar, parse target addresses
- Call `ContainerNetworkAdapter` to locate target Pod across all DomainPeers
- Same cluster: direct TCP connection to target Pod's Proxy
- Cross-cluster: SSH tunnel through Server, then forward to target Agent's NodeServer

### 4.4 ContainerNetworkAdapter

`ContainerNetworkAdapter` resolves a target virtual IP into a concrete dial path. Routing is decided from DomainPeer information rather than from node-local configuration, so the same decision holds wherever the sidecar runs:

- **Same cluster**: dial the target Pod's sidecar proxy directly over TCP.
- **Cross-cluster**: dial through the Domain's shared SSH transport to the Server, which relays to the target cluster's NodeServer. The relay exists so that data plane clusters do not need direct inbound reachability to each other; it is not a general-purpose NAT traversal mechanism.

### 4.5 SSH Dialer Manager

The SSH dialer manager owns the connection pools behind the cross-cluster relay and returns a dialer bound to one Domain. Its responsibility ends at providing healthy, authorized SSH transports; routing decisions belong to `ContainerNetworkAdapter` and relaying belongs to the Server. Connection sharing, failure recovery, and credential rotation are described in the [SSH dialer package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/sshdialer/README.md).

### 4.6 Embodied Runtime

The **embodied-runtime** is centered on a node-level Device Plugin, typically deployed as a DaemonSet on each data plane node, for managing robot (ROS 1/2) and camera hardware. Camera, ROS 1, and ROS 2 controllers can independently run as local subprocesses, dedicated Pods, or remain disabled. It integrates with the Agent to expose physical devices as Kubernetes device resources (`rlinf.io/device`), allowing training Tasks to request robot arms and cameras just like GPU resources.

**Component Overview**:

| Component | Responsibility |
|-----------|---------------|
| Device Plugin | Registers `rlinf.io/device` with kubelet; detects node-local hardware; injects sockets and CLI binaries into Task Pods |
| Mutating Webhook | Auto-injects `devinit` init container into Pods requesting `rlinf.io/device`; manages CA certificate and serving certificate |
| ros-controller | Manages ROS 1 (`roscore` + `roslaunch`) robot lifecycle; exposes gRPC API via Unix socket |
| ros2-controller | Manages ROS 2 robot lifecycle; exposes gRPC API via Unix socket |
| camera-controller | Manages camera (V4L2 / RTSP / RealSense) lifecycle; ffmpeg transcoding; exposes gRPC API via Unix socket |
| CLI (rosctr / camctr) | Command-line tools mounted into Task Pods for direct robot/camera control |

**Device lifecycle ownership**:

- The Device Plugin owns hardware detection (V4L2 cameras, robot controllers), registration with kubelet, injection of Unix sockets and CLI binaries into allocated Pods, and reclamation of devices when a Pod terminates.
- The Mutating Webhook owns injection of the `devinit` init container into Pods that request `rlinf.io/device`; the init container prepares macvlan interfaces inside the Pod's network namespace before the task container starts.
- A task container requests devices through the `rlinf.io/device` resource in its Pod spec and communicates with ros-controller / camera-controller through gRPC over the injected Unix sockets.

## 5. Cross-Cluster Pod Network Data Flow

Pod A (Cluster Beijing) accessing Pod B (Cluster Shanghai):

```mermaid
graph LR
    PA[Pod A process] --> SA[Sidecar A<br/>TUN + gVisor intercept]
    SA --> NSA[NodeServer A<br/>routing decision from DomainPeer]
    NSA -->|same cluster: direct TCP| SB[Sidecar Proxy B]
    NSA -->|cross-cluster: SSH relay| SRV[Server]
    SRV --> NSB[NodeServer B]
    NSB --> SB
    SB --> PB[Pod B process]
```

The sidecar intercepts Pod A's outbound traffic and hands it to the local NodeServer, which resolves the target virtual IP from DomainPeer information. A same-cluster target is dialed directly; a cross-cluster target is relayed through the Server over the Domain's SSH transport, where the Server authorizes the connection by the Domain certificate before forwarding it to the target cluster's NodeServer and on to the target Pod's sidecar proxy.

## 6. Security System

### 6.1 Certificate Hierarchy

```mermaid
graph TD
    ca[CA Root Certificate]
    ca --> agent[Agent Certificate<br/>X.509<br/>Data Plane Access]
    ca --> domain[Domain Certificate<br/>X.509<br/>Cross-Cluster Communication]
    ca --> ssh[SSH-Guest Certificate<br/>SSH<br/>User SSH Login]
```

### 6.2 Permission Model

| Certificate Role | Permissions                                                                 |
| ---------------- | --------------------------------------------------------------------------- |
| `agent`          | Connect to Server tunnel, proxy K8s API requests                            |
| `domain`         | Access Pods in the same Domain, establish cross-cluster network connections |
| `ssh-guest`      | SSH bastion authentication with a tenant registration and forwarding to that tenant's Workers |
| `admin`          | Certificate issuance/revocation and Kubernetes impersonation |

### 6.3 Tenancy Boundary

**Tenant system.** Gateway uses its application database to resolve tenant memberships, roles and infrastructure allocations. It applies tenant scope to business requests and records the owning tenant and creator on new resources. Controller Manager and Agents carry those identities from Workflow to Job, Task and Pod. The tenant ID identifies the owner across clusters. A Kubernetes namespace identifies where a workload runs. See [Users, tenants, and workload namespaces](developer-guide/tenancy.md).

**User identities.** Gateway obtains the stable subject ID and platform role from the identity provider. The tenant store supplies membership roles. Gateway combines these roles with resource rules such as creator-only Job control. See [Integrating a user system](developer-guide/user-system.md).

### 6.4 User SSH Access

Gateway manages personal SSH keys and publishes access policies to Core. Server authenticates the credential and authorizes Pod channels through the owning Agent. See the [API Reference](api/reference.md) and [Server contracts](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/server/README.md).

## 7. CRD Resource Model

```mermaid
flowchart LR
    job["Job<br/><i>Cluster</i>"]
    task["Task<br/><i>Namespaced</i>"]
    node["Node<br/><i>Namespaced</i>"]
    domain["Domain<br/><i>Cluster</i>"]
    dp["DomainPeer<br/><i>Namespaced</i>"]

    wf -->|"1:N"| job
    job -->|"1:N"| task
    task -->|"NodeSelector"| node
    task -->|"belongs to"| domain
    domain -->|"1:N"| dp
```

## 8. Key Design Decisions

Platform-level technology choices are documented with their trade-offs next to the code and rules they constrain. The choice of kcp as the Kubernetes-compatible control-plane API server is explained in [Project Design Principles](developer-guide/design-principles.md#7-prefer-native-and-typed-contracts). The choices of SSH relays over VPNs and of TUN + gVisor interception over iptables/CNI approaches are explained in the [network package documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/network/README.md).
