# Core Concepts

## 1. Resource Hierarchy

RLark uses a multi-layer resource abstraction, from underlying infrastructure to top-level embodied AI workloads:

```
  │
  └── Job  ──── Training Job (a complete embodied AI task)
        │
        └── Task  ──── Task Unit (Actor/Rollout/Env roles)
              │
              └── K8s Workload / Docker Container  ──── Underlying runtime
                    │
                    └── Pod / Container  ──── Actual running workload
```

**Embodied AI Scenario**: A typical pipeline involves GPU clusters training a policy model, edge devices (robot arms, sensors) executing the policy in physical environments, and data flowing back to training — all orchestrated through the same platform.

## 2. Domain

Domain is the fundamental unit of **virtual network grouping and addressing** in RLark.

### Concept

A Domain represents a logical training network. Pods within the same Domain can communicate via virtual IPs, and cross-cluster forwarding checks Domain membership. A Domain does not isolate the underlying clusters, nodes, runtimes, storage, or ordinary Kubernetes networking; use the infrastructure's network policies and security controls when isolation is required.

### Key Properties

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Domain
metadata:
  name: ppo-experiment-1
spec:
  cidr: "10.0.1.0/24"    # IP subnet for this Domain
status:
  ipAllocations:          # List of allocated IPs
    - ip: "10.0.1.1"
      pod: "default/ppo-cartpole-v1-actor-head-0"   # namespace/name of the reporting Pod
      task: "default/ppo-cartpole-v1-actor-head"    # namespace/name of the owning Task
      job: "ppo-cartpole-v1"                        # name of the Job that owns the Task
```

### Design Intent

- **Virtual Network Grouping**: Workloads assigned to a Domain share its virtual address space and cross-cluster forwarding scope; this is not infrastructure-level isolation
- **IP Management**: The Domain Controller in Controller-Manager allocates IP subnets and assigns unique IPs to each workload
- **Certificate Granularity**: Each Domain has an independent X.509 certificate for cross-cluster communication authentication

## 3. DomainPeer

DomainPeer is the **view of a Domain within a specific data plane cluster**, automatically created by the Domain Controller.

### Concept

Each Domain has one corresponding DomainPeer object in each data plane cluster, containing the set of all Pods in that Domain within that cluster.

### Key Properties

```yaml
apiVersion: rlinf.io/v1alpha1
kind: DomainPeer
metadata:
  name: ppo-experiment-1
  namespace: agent-beijing    # This Agent's workspace
spec:
  cert: "-----BEGIN CERTIFICATE-----..."  # Domain certificate
  key: "-----BEGIN PRIVATE KEY-----..."   # Domain private key
  prefixLen: 24
  pods:
    - name: "actor-head-0"
      namespace: "default"
      uid: "abc-123"
      ip: "10.0.1.1"           # Domain virtual IP
      localIP: "172.17.0.5"    # Actual Pod IP (within k8s cluster)
      node: "node-01"
      globalNamespace: "agent-beijing"
```

### Usage

- **Routing Table**: NodeServer uses DomainPeer to locate target Pod's cluster and actual IP
- **Certificate Distribution**: DomainPeer carries the Domain's certificate and private key; Agent uses it to establish cross-cluster SSH tunnels
- **Auto-Update**: Domain Controller automatically updates DomainPeer's pods list on Pod create/delete
- **Ownership**: The Domain Controller stamps every DomainPeer it manages with the `rlinf.io/domain` label, the `rlinf.io/domain-name` annotation, the `rlark.io/parent-uid` annotation, and a controller `OwnerReference` to the Domain. The label holds a digest and the annotation the readable Domain name; see [API Conventions](developer-guide/api-conventions.md) for the rule. Because Domain is cluster-scoped it may own a namespaced DomainPeer, so deleting the Domain lets Kubernetes garbage-collect its DomainPeers. A DomainPeer whose metadata proves it belongs to a different Domain is never modified or deleted; a DomainPeer created before this metadata existed is adopted once and then left untouched.

## Cluster

A Cluster is a cluster-scoped management grouping; `spec.agentNamespace` identifies
its Node membership scope. Management mode is distinct from runtime:
**ClusterAgent** describes unified Kubernetes management, while **NodeOnly** groups
independent node services and may contain both Docker and Raw Nodes. Missing mode
on legacy objects means ClusterAgent. NodeOnly management health does not grant
workload readiness. Field/status contracts are in the [CRD reference](reference/crd.md),
and enrollment is in [node service access](admin-guide/node-service-access.md).

## 4. Node

Node represents a **physical/virtual compute node** in a data plane cluster.

### Concept

Kubernetes Nodes are reported by the Agent's Push controller with discovered
addresses and resources. Development-stage Docker/Raw service Nodes are enrolled
through authenticated node-service access and do not imply discovered workload
capacity or execution support. Desired custom labels (`spec.nodeLabels`) and
backend annotations (`spec.nodeAnnotations`), actual observations and application
feedback are distinct. Control-plane administrator annotations remain independent
of backend annotations; see
[Node and Resource Management](admin-guide/nodes.md).

### Key Properties

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Node
metadata:
  name: gpu-node-01
  namespace: agent-beijing
  labels:
    nvidia.com/gpu: "true"
spec:
  agentType: Kubernetes
  unschedulable: false
status:
  phase: Online
  addresses:
    - type: InternalIP
      address: "10.0.1.23"
    - type: Hostname
      address: "gpu-node-01"
  capacity:
    cpu: "32"
    memory: "128Gi"
    nvidia.com/gpu: "8"
  allocatable:
    cpu: "30"
    memory: "120Gi"
    nvidia.com/gpu: "8"
  used:
    cpu: "6"
    memory: "24Gi"
    nvidia.com/gpu: "2"
  capabilitySnapshot:
    runtime:
      type: Kubernetes
      version: "containerd://1.7.0"
      workloadKinds: ["rlinf.io/ray"]
    network:
      hostNetwork: true
    devices:
      - category: nvidia.com/gpu
        count: 8
        available: 6
  nodeInfo:
    architecture: amd64
    operatingSystem: linux
    kernelVersion: "5.15.0-91-generic"
    agentVersion: "0.1.0"
```

### Usage

- **Resource Awareness**: Control plane makes scheduling decisions based on Node resource state (via NodeSelector)
- **Label Management**: Label changes are relayed by the Gateway directly to the data-plane Kubernetes Node; the Agent reports the resulting label set in `status.observedNodeLabels`
- **Taint Management**: Control node schedulability via the `unschedulable` field

### Administrator Metadata

Administrators attach business metadata to a Node — physical location, one or more Node categories, GPU model, and embodied-device model — as annotations on the Node CR. Annotations are administrator-owned: the Agent preserves them when it refreshes Kubernetes-discovered state, which is what keeps operator intent separate from discovered facts. For the key reference, the editing workflow, and how this metadata affects Node visibility and reported resources, see [Node and Resource Management](admin-guide/nodes.md).

## 5. Node Pause/Resume Scheduling

Node scheduling can be controlled via the `unschedulable` field.

### Concept

Setting `spec.unschedulable: true` pauses placement of new **RLark** workloads on the node; existing workloads, including running RLark Tasks, keep running. The Node Agent enforces this by setting the `rlark.io/unschedulable=true` label on the local Kubernetes Node, which every RLark workload template excludes with a required node affinity. RLark does **not** write `spec.unschedulable` on the Kubernetes Node object, so a node paused this way still accepts Pods from workloads that RLark does not manage.

### Usage

Pausing and resuming is a PATCH of `spec.unschedulable` on the Node CR; the executable commands and operational caveats are in [Node and Resource Management](admin-guide/nodes.md). The Web UI provides a Pause Schedule/Resume Schedule button for each node in the node list.

## 6. Job

Job is the **core resource directly operated by users**, representing a complete RL training task.

### Concept

A Job contains multiple Task templates, each representing a role in training (e.g., Actor, Rollout, Env). The Controller-Manager's Job Controller creates and manages Tasks based on templates.

Before dispatching any Task, the Job Controller validates every template as one desired unit. Template names must be non-empty and unique, and `runtime.kind`, workload kind/version, and carrier type/version must be non-empty open identifiers. For the current Job-to-Ray-on-Kubernetes path, the controller additionally requires a Pod template containing exactly one regular container named `main`. This is an implementation capability check, not a universal Task CRD constraint: the CRD permits omitting `workload.template`, and other Workload Adapter/Runtime combinations define their own requirements. If any template is invalid, the controller creates none of them and reports `Validated=False` on the Job with the failing field path. It does not silently skip individual templates. The Agent independently validates the selected implementation before Runtime effects. The Job Controller does not enforce Ray head count or head replica topology.

The Web UI keeps its existing Job and Workflow creation, editing, cloning, lifecycle, storage, and Worker interactions, but serializes them directly with the generated CRD contracts. New requests use `runtime`, `workload`, `carrier`, `placement`, and `environments`; lifecycle actions write `spec.suspended`; and storage selections become Kubernetes-native Pod template volumes. Volume types the form cannot express, such as `emptyDir`, `configMap`, or `secret`, are displayed read-only and preserved from the source definition when a Job is edited or cloned. The UI does not emit the removed `agentType`, nested `kubernetes.workload`, `stopped`, `pvcStorageMap`, or `pvcSizeGbMap` forms.

### Key Properties

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Job
metadata:
  name: ppo-cartpole-v1
  labels:
    framework: ppo
    env: cartpole
spec:
  domain: ppo-experiment-1    # Virtual network joined by generated Tasks
  tasks:
    - name: actor-head
      head: true               # Whether this is the head node
      role: Actor              # Role: Actor/Rollout/Env
      placement:
        nodeSelector:
          nvidia.com/gpu: "true"
      runtime:
        kind: Kubernetes
      workload:
        kind: rlinf.io/ray
        version: v1
        parameters:
          role: head
          prepare:
            inline: pip install -r requirements.txt
          run:
            inline: python main.py --role=head
        carrier:
          type: rlinf.io/kubernetes-deployment
          version: v1
          parameters:
            replicas: 1
        template:
          spec:
            containers:
              - name: main
                image: pytorch/pytorch:2.3.0
                resources:
                  limits:
                    nvidia.com/gpu: "1"
    - name: rollout
      role: Rollout
      runtime:
        kind: Kubernetes
      workload:
        kind: rlinf.io/ray
        version: v1
        parameters:
          role: worker
          headTaskName: ppo-cartpole-v1-actor-head
        carrier:
          type: rlinf.io/kubernetes-statefulset
          version: v1
          parameters:
            replicas: 2
        template: ...
status:
  phase: Running               # Pending/Running/Succeeded/Failed
  startTime: "2026-06-25T03:20:00Z"
  tasks:
    - name: actor-head
      phase: Running
    - name: rollout
      phase: Running
```

### State Machine

```
(empty) ──init──▶ Pending ──tasks-running──▶ Running
                     │             │              │
                     │ stop        │ stop         │ all-tasks-succeeded
                     ▼             ▼              ▼
                  Stopping ──cleanup-complete──▶ Stopped    Succeeded
                     ▲
                     │ failed-run stop/restart cleanup
                   Failed
```

`Stopping` is transitional: RLark deletes the child Tasks and waits for their Workers to be cleaned up. Referenced external PVCs are not managed by RLark. Pod-scoped PVCs created from `ephemeral.volumeClaimTemplate` remain governed by Kubernetes and are deleted with their Pods. Stopping and then starting a terminal Job creates new Tasks and Workers, but it does not by itself guarantee empty persistent storage.

### Relationship with Task

After Job Controller reconciliation:
- Each Task template generates a Task CR named `<job-name>-<task-name>`
- Tasks carry the `rlinf.io/job` label, which holds a digest of the Job name, the `rlinf.io/job-name` annotation with the readable name, and the `rlinf.io/job-uid` label. Query by the digest or by the Job UID; the Job UID identifies one Job instance, so it does not match Tasks of an earlier Job of the same name. A Task written before these keys existed is matched only after the Job controller has reconciled it once and converged its metadata. See [API Conventions](developer-guide/api-conventions.md) for the rule
- Tasks set OwnerReference to Job; deleting a Job cascades to delete Tasks

## 7. Job Stop/Start

Jobs can be suspended and restarted via the `suspended` field in the Job spec, providing manual lifecycle control over running workloads.

### Concept

Setting `spec.suspended: true` starts an orderly stop without deleting the Job resource. The Job is shown as `Stopping` while RLark waits for the Job and all child Tasks and Workers to stop, and then becomes `Stopped`. After `ArchiveTTL` (default 5 minutes), the Archive Controller deletes the Job CR from kcp (archive), while the persistence backend (PostgreSQL or Kubernetes Secret, test mode) retains the complete Job configuration and final status. Starting the Job later restores it from the persistence backend with the same name and spec.

Stop is a durable desired-state switch rather than an edge-triggered command: it declares that the Job should not be running, and reconciliation converges the child Tasks and their workloads toward that state. Restart is the opposite kind of action — it is not repeatable — so it is carried as a Job-level operation identifier that is performed once instead of being replayed on every reconciliation. Restored or restarted objects receive new Kubernetes UIDs while keeping the same business identity, the Job name.

Archiving separates a Job's business record from its management-API object. Removing the Job CR after `ArchiveTTL` frees etcd and controller memory, while the persistence backend keeps the complete record so the Job stays queryable and restorable.

Storage ownership follows the same split. RLark never manages a PVC referenced through `persistentVolumeClaim.claimName`, nor hostPath data; administrators own their lifecycle, and a later Task can reference the same claim and see the same data. Pod-scoped `ephemeral.volumeClaimTemplate` claims are created and deleted by Kubernetes with each Pod, so they do not survive a stop, restart, or delete.

Starting a Job is rejected when no Node selected by a task template can currently accept work, so the caller learns immediately instead of being left with a Job stuck in `Pending`. A Job created with `spec.suspended: true` is only a template and is accepted without that check.

For the user-visible actions, states, storage caveats, and API equivalents, see [Jobs](user-guide/jobs.md).

When a Workflow is stopped, RLark keeps the Jobs of the current run instead of deleting them. Every Job that is still active is given `spec.suspended: true` and stops in place; Jobs that already reached `Succeeded` or `Failed` keep their own outcome and are not rewritten. The Workflow reports `Stopping` until every Job it owns has come to rest, and only then becomes `Stopped`. Resuming the Workflow dispatches the DAG again and reconciles the surviving Jobs back to their templates, which clears the suspension; a Job that already completed is not run again. Stopped Jobs are still archived like any other Job, so once `ArchiveTTL` (default 5 minutes) has elapsed their CRs are removed from kcp and a later resume recreates them from the templates.

## 8. Task

Task is the **execution unit** of a Job, automatically created by the Job Controller. **Users should not create Tasks directly**.

### Concept

Each Task represents a concrete "training role instance". Agent's Pull controller watches for Tasks and creates corresponding K8s workloads.

### Key Properties

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Task
metadata:
  name: ppo-cartpole-v1-actor-head
  namespace: agent-beijing
  labels:
    # The label holds the digest of the Job name; the readable name is in the
    # annotation. This value is the digest of "ppo-cartpole-v1", so it can be
    # recomputed and compared.
    rlinf.io/job: sha256.5a188f5d26a67bedd7b6a6cfb0225f20
    rlinf.io/job-uid: 3f0a7c1e-9b42-4d8a-9f3b-2c6d5e1a7b04
  annotations:
    rlinf.io/job-name: ppo-cartpole-v1
spec:
  role: Actor
  placement:
    nodeSelector:
      nvidia.com/gpu: "true"
  runtime:
    kind: Kubernetes
  workload:
    kind: rlinf.io/ray
    version: v1
    parameters:
      role: head
    carrier:
      type: rlinf.io/kubernetes-deployment
      version: v1
      parameters:
        replicas: 1
    template:
      metadata:
        labels:
          app: ppo-trainer
      spec:
        containers:
          - name: main
            image: pytorch/pytorch:2.3.0
  environments:
    - type: rlinf.io/network
      version: v1
      parameters:
        domain: ppo-experiment-1
status:
  phase: Running
  observedNodes: ["gpu-node-01"]
  startTime: "2026-06-25T03:20:30Z"
  conditions:
    - type: Ready
      status: "True"
      reason: PodRunning
```

### Task Roles

| Role | Description | Typical Use |
|------|-------------|-------------|
| `Actor` | Execute policy inference, generate training data | PPO Actor process |
| `Rollout` | Environment interaction, collect trajectories | Game environment simulator |
| `Env` | Environment/auxiliary service | Data preprocessing, parameter server |

### Runtime Types

| Type | Description | Use Case |
|------|-------------|----------|
| `Kubernetes` | Run RLark/Ray Tasks using Deployment or StatefulSet as the Kubernetes carrier | GPU clusters for large-scale training |
| `Docker` | Planned provider that lowers the common Pod template to Docker containers; not implemented or advertised | Edge devices (robot arm, sensor, camera) |
| `Raw` | Planned provider that lowers the common Pod template to host processes; not implemented or advertised | Bare metal servers, embedded devices |

`runtime.kind`, `workload.kind`, and `workload.carrier.type` are open identifiers rather than CRD enums. Openness permits provider extension without replacing the Task schema; it does not imply support. The Agent must resolve a registered Provider and Adapter and validate capabilities before any external effect. Workload semantics use `kind`, `version`, and `parameters`; the carrier independently uses `type`, `version`, and `parameters`. `environments` is an ordered list and may contain the same environment type more than once with different parameters.

Built-in environment types:

| Type | Description | Parameters |
|------|-------------|------------|
| `rlinf.io/network` | Join a cross-cluster network domain | `domain` |
| `rlinf.io/ssh` | Inject SSH authorized keys and start an `sshd` sidecar | `authorizedKeys`, `port` |
| `rlinf.io/tensorboard` | Expose a TensorBoard service for the Task | `logDir` |
| `rlinf.io/shared-memory` | Mount a memory-backed `emptyDir` as `/dev/shm` into every regular container | `size` (e.g. `512Mi`, `1Gi`) |

**Embodied AI Mapping**:

```mermaid
graph LR
    subgraph Cloud["Cloud (k8s)"]
        Training["Training (GPU)"]
        Rollout["Rollout (Env)"]
    end
    subgraph Edge["Edge (k8s / Docker / Raw)"]
        Robot["Robot Arm (Inference)"]
        Camera["Camera (Sensor)"]
    end
    Training -->|"grad"| Robot
    Training <-->|"data"| Robot
    Rollout -->|"ctrl"| Camera
    Rollout <-->|"obs"| Camera
```

## 9. Pod

Pod CR is the **control plane mirror** of data plane Pods, reported by the Agent's Push controller.

### Concept

When a Pod is created in the data plane cluster, the Agent's Pod Push controller reports the Pod info to the control plane, creating a corresponding Pod CR. Pod CR contains Pod identification info (name, owning Task) and runtime status (IP, node, phase).

The management Pod CR is removed when its local data plane Pod no longer exists.

### Usage

- **Status Tracking**: Control plane understands underlying Pod real-time status via Pod CR
- **SSH Lookup**: Server's PodCache quickly locates Pod's Agent based on Pod CR
- **Log Queries**: Gateway finds Pod's Agent via Pod CR and forwards log requests

## 10. Resource Relationship Summary

```mermaid
graph TD
    job -->|"1:N"| task["Task<br/>(Namespaced: agent-{id})<br/>Exec Unit"]
    task -->|"1:1 (K8s workload)"| workload["Deployment /<br/>StatefulSet<br/>(Local k8s cluster)"]
    workload -->|"1:N"| pod["Pod + Sidecar<br/>Agent Push reports → Pod CR"]
    domain["Domain<br/>(Cluster scoped)<br/>Network Isolation"] -->|"1:N (one per cluster)"| dp["DomainPeer<br/>(Namespaced: agent-{id})<br/>Pod Routing Table"]
    node["Node<br/>(Namespaced)<br/>Compute Node"]
```

## 11. Naming Conventions

| Namespace Prefix | Meaning | Example |
|-----------------|---------|---------|
| `agent-` | Agent workspace | `agent-beijing-01` |
| `rlark-system` | Default namespace created by Agent | `rlark-system` |
| Label `rlinf.io/job` | Digest of the owning Job's name (see [API Conventions](developer-guide/api-conventions.md)) | `rlinf.io/job=sha256.<32 hex digits>` |
| Annotation `rlinf.io/job-name` | Readable name of the owning Job | `rlinf.io/job-name=ppo-cartpole-v1` |
| Label `rlinf.io/job-uid` | UID of the owning Job | `rlinf.io/job-uid=3f0a7c1e-9b42-4d8a-9f3b-2c6d5e1a7b04` |
| Annotation `rlinf.io/ray-role` | Ray cluster role | `head` / `worker` |

## 12. Ray Cluster Integration

Ray is one Workload implementation, selected by the `rlinf.io/ray` workload type at version `v1`, and its configuration is a typed Task declaration carried in `spec.workload.parameters`: the role, the head Task reference, and the inline prepare and run scripts. The Job controller derives total node count and rank ranges from replica counts and writes them into the same parameters, so the launcher never has to infer topology. Historical Ray annotations remain compatibility metadata only and are not a valid declaration for a new Task.

The Workload Adapter owns everything Ray-specific — launcher environment, head discovery, and the head Service — while process supervision, tool installation, and shutdown ordering are Runtime facilities that no Task declares. Head discovery is resolved from the declared head Task rather than from a matching name, and a trusted Job relationship must be proven before the reference is honored. Ray's platform ports are fixed compatibility contracts: cluster 6379, dashboard 8265, metrics 8080, head SSH 22, and worker SSH 2222. Task and Job configuration controls roles, replicas, the head Task, domain, and the prepare and run scripts; retry counts and ports are not Task-level settings.

Shutdown is primary-first: the Ray launcher is stopped and waited for before auxiliary processes such as `sshd` are terminated, so a Ray cluster is never torn down from the side while the primary is still running.

For the Ray parameter contract, launcher environment, and head Service handling, see the [Ray Kubernetes Workload Adapter documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes/README.md). For process supervision, auxiliary-process policy, and shutdown ordering, see the [Runtime supervision documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes/supervision/README.md).

## 13. Object Storage & PVCs

RLark mounts remote storage to training tasks with Kubernetes generic ephemeral volumes.

### Concept

Each Pod gets a PVC created from its volume's `ephemeral.volumeClaimTemplate`. Kubernetes owns this PVC and removes it with the Pod.

### Configuration

```yaml
workload:
  template:
    spec:
      volumes:
        - name: data
          ephemeral:
            volumeClaimTemplate:
              spec:
                accessModes: [ReadWriteOnce]
                storageClassName: ceph-rbd
                resources:
                  requests:
                    storage: 10Gi
```

### How it works

1. The frontend retrieves RLark-managed StorageClass declarations through `GET /api/v1/storage/storageclass?clusters=<agent-id>`; this filters configured target clusters and does not query the Agent.
2. The selected class and requested size are written into `volumeClaimTemplate`.
3. After the declaration is delivered, Kubernetes creates one PVC for each Pod and binds it through the selected StorageClass.
4. Kubernetes removes the PVC when its Pod is deleted.

A declaration in the list represents configured distribution intent. PVC provisioning also requires successful asynchronous delivery and a working rclone CSI driver in the target cluster.

`pvcStorageMap` and `pvcSizeGbMap` are not part of the canonical Task schema. Use `ephemeral.volumeClaimTemplate`; upgrading deployments may require old Tasks or Jobs to be deleted and recreated.

## 14. User Authentication

RLark authenticates Web UI and API requests with short-lived JWT access tokens. The verified `admin` and `user` roles enforce coarse-grained API authorization: platform operations are available to both roles, while control-plane configuration and credential management require `admin`.

### Authentication Flow

1. During deployment, `rlarkadm` generates random passwords and a JWT signing key and stores them in a KCP Secret (`rlark-ui-auth`)
2. Web UI sends `POST /api/v1/auth/login` with username and password
3. Gateway validates against the Secret and returns an HS256 JWT containing the subject, role, issue time, and expiration time
4. The frontend stores the token in `sessionStorage` and sends it as `Authorization: Bearer <token>` on API requests; the Gateway verifies it before dispatching protected routes

`user` can manage Jobs, Workflows, Tasks, Pods, terminal sessions, SSH keys, and storage objects, and read cluster, node, Domain, image, StorageClass, and system configuration data. Node and Domain mutations, certificates, image registries, system configuration updates, StorageClass management, and Addon management require `admin`. This is role-level authorization; per-user resource ownership, including SSH key ownership, is not yet enforced.

## 15. Addon (Component Management)

Addon is RLark's component management system, allowing users to install, configure, and manage third-party components (device plugins, monitoring agents, etc.) across multiple data plane clusters.

### Concept

Addons are managed through three layers:

1. **Addon Catalog** (`/api/v1/addons`) — A curated list of available addons (e.g., `embodied-runtime-device-plugin`). Each addon includes Kubernetes manifests (DaemonSet, ConfigMap, RBAC) and configurable values.
2. **Addon CRD** (`rlinf.io/v1alpha1/Addon`) — A Kubernetes-style CR representing an installed addon instance in a specific data plane cluster. The Spec specifies the addon name, version, and configuration values.
3. **Addon Controller** — The Agent's Pull controller watches Addon CRs, renders the addon manifests with the configured values, and applies them to the local Kubernetes cluster.

### Addon Lifecycle

```
Catalog Item ──install──▶ Addon CR ──pull──▶ Agent applies manifests
                            │
                            ├── UPDATE values ──▶ Agent re-applies
                            └── DELETE ──▶ Agent removes manifests
```

### Addon Phase

```
Pending ──▶ Installing ──▶ Ready
                │
                └──▶ Failed
                     │
                     └──▶ Upgrading ──▶ Ready
```

### Example: Embodied Runtime Device Plugin

```yaml
apiVersion: rlinf.io/v1alpha1
kind: Addon
metadata:
  name: embodied-device-plugin
  namespace: agent-beijing
spec:
  addonName: embodied-runtime-device-plugin
  version: "0.1.0"
  values:
    image: "rlark/embodied-device-plugin:0.1.0"
    nodeSelector: "nvidia.com/gpu=true"
status:
  phase: Ready
  version: "0.1.0"
```

### Key Properties

- **Multi-cluster**: Each data plane cluster can have different addons installed
- **Configurable**: Addon values can be customized per cluster via `spec.values`
- **Versioned**: Addons support version upgrades via `spec.version`
- **Auto-apply**: Agent's Pull controller automatically applies manifests when Addon CR is created or updated
- **Mutating Webhook**: The Device Plugin includes a mutating admission webhook that auto-injects a `devinit` init container into Pods requesting `rlinf.io/device`, creating macvlans in the Pod's network namespace without manual configuration

## 16. Web Terminal

Web Terminal provides interactive Pod terminal access directly from the Web UI.

### Concept

The Web Terminal allows users to open a terminal session into any Pod managed by RLark, without needing to SSH into the underlying node or install kubectl locally.

### Architecture

```
Browser ──WebSocket──▶ Gateway ──proxy via Server──▶ Agent ──exec──▶ Pod
```

### How it works

Every terminal session runs over a single WebSocket that Gateway proxies through Server to the Pod's Agent, which opens an exec session into the container and streams I/O. Sessions open in their own browser tab, so several Pods can have live terminals at once, and a session lasts exactly as long as its WebSocket. Because the transport is a plain byte stream, interactive full-screen programs such as Vim work; printable and terminal control keys are forwarded while browser shortcuts and IME composition stay with the browser. A shell exit is reported as a normal close with its exit code, which keeps process exit distinguishable from a transport failure. For the endpoint contract see the [API Reference](api/reference.md); for the console workflow see [Jobs](user-guide/jobs.md).

## 17. Pod HTTP Proxy

Pod HTTP Proxy allows direct HTTP access to Pods managed by RLark through the Server → Agent proxy chain.

### Concept

The Pod HTTP Proxy enables users to send HTTP requests to specific Pods without needing to know the Pod's real IP address or establish SSH tunnels. The Server resolves the Pod's location via the pod cache and proxies the request through the Agent's local HTTP server.

### Architecture

```
Client ──HTTP──▶ Gateway ──proxy via Server──▶ Agent ──reverse proxy──▶ Pod (http://<podIP>:<port>/<path>)
```

### How it works

A request names a Pod or a Task plus a port. Server resolves that name to the Pod's real address and owning Agent from its Pod cache, then reverse-proxies the request through that Agent's tunnel into the Pod. Callers therefore never need the Pod IP, and no inbound route into the data plane cluster is required. The proxy is transparent to HTTP method and payload, and access is gated by the client certificate's permissions rather than by the proxy itself. For the endpoint contract see the [API Reference](api/reference.md).

### Key Features

- **No direct Pod IP needed**: Users only need the Pod name or Task name and port
- **Dual resolution**: Proxy by Pod name or by Task name
- **Certificate-based access control**: Access is gated by the client certificate's permissions
- **Transparent proxy**: All HTTP methods (GET, POST, PUT, DELETE, etc.) are supported

## 18. TensorBoard Proxy

TensorBoard Proxy provides a web-based visualization dashboard for training metrics (loss curves, scalar summaries, histograms, etc.) directly from the RLark Web UI, without needing to expose TensorBoard ports externally.

### Concept

When a training Task runs TensorBoard (listening on port 6006), RLark automatically proxies the TensorBoard UI through the Gateway. Users can open TensorBoard from the Web UI by clicking a link, and the browser accesses it via the Gateway proxy.

### Architecture

```
Browser ──HTTP──▶ Gateway ──proxy to Server──▶ Server ──podproxy──▶ Agent ──▶ Pod:6006 (TensorBoard)
```

### How it works

TensorBoard is an explicitly requested Environment, not an implicit feature: the `rlinf.io/tensorboard/v1` Environment Handler declares it as a restartable Kubernetes sidecar when `parameters.logDir` is set, independently of any Ray supervisor process. Gateway advertises the resulting proxy URL in Task status responses and serves the dashboard over the Pod HTTP Proxy chain, rewriting page and asset paths so the UI works behind the proxy prefix. Port 6006 therefore stays internal to the Pod. For the endpoint contract see the [API Reference](api/reference.md).

### Key Features

- **No port exposure**: TensorBoard port 6006 stays internal to the Pod
- **Automatic proxy injection**: Task listing/GET responses include the `tensorBoardProxy` URL
- **HTML rewriting**: Proxied TensorBoard pages are rewritten so all relative and absolute paths work correctly
- **Explicit integration**: TensorBoard starts when the Task requests the Environment below; it is not managed by `rlark-tools supervisor`

```yaml
environments:
  - type: rlinf.io/tensorboard
    version: v1
    parameters:
      logDir: /data/tensorboard
```

## 19. SSH Key Management

SSH Key Management allows users to upload SSH public keys through the API or Web UI. A registered key authenticates its named user to the RLark SSH bastion. Workload SSH is declared by `rlinf.io/ssh/v1`; its `parameters.authorizedKeys` array is Task-scoped desired-state material.

### Concept

Registered keys belong to core security storage. Database-configured Server imports the legacy Secret; Gateway uses that service when `--core-security` is enabled. Secret-backed access remains a compatibility mode. The SSH server verifies the named username and key. Per-user or per-Pod authorization is not implemented. Selecting a key for a Job separately places public-key material in workload configuration. See the [security API contract](api/reference.md) and [rollout procedure](admin-guide/upgrade.md).

### API

- `GET /api/v1/ssh-user-keys` — list all SSH keys (optionally filtered by user)
- `POST /api/v1/ssh-user-keys` — add a new SSH public key for a user
- `DELETE /api/v1/ssh-user-keys/:id` — delete a key using the backend-specific identifier; see the [API reference](api/reference.md)

### Key Features

- **Web UI management**: A dedicated SSH Keys page in the Web UI for viewing and managing keys
- **Explicit workload injection**: a workload requests `rlinf.io/ssh/v1` with an `authorizedKeys` array. Authorized keys are public authentication configuration and may be retained in the Agent's local execution snapshot. They are omitted from portable plans and remote workload transport and must not be copied into status, logs, errors, revisions, or operation keys.
- **Conflict detection**: Duplicate keys are detected and rejected with a 409 response
- **Retry on conflict**: The API automatically retries on write conflicts (up to 5 attempts)
- **Key validation**: Public keys are validated using `golang.org/x/crypto/ssh` before storage
## UniversalPod

UniversalPod is a desired, node-bound container group produced from a Task by
the control plane. One group is one execution instance even when it contains
multiple containers. Task UID identifies its owner incarnation; node business
identity and UID identify its binding; execution ID and version fence its run
and desired definition. Pod remains the observed-instance resource, not the
desired definition. This is a control-plane persistence preview, not Docker
execution support. See the [API boundary](api/reference.md#universalpod-control-plane-preview).
