# Deployment Guide

## Optional direct cluster access (preview)

Platform administrators can configure direct access to Pod logs and WebTerminal per cluster. For example, in an OpenYurt environment, verify that the cluster uses Kubernetes Cluster Agent management and that Gateway can reach its Kubernetes API. Check the [scope of service access](user-guide/clusters-nodes.md#service-access-for-logs-and-webterminal) first.

### Prepare access

Gateway uses Relay by default. For Kubernetes ClusterAgent deployments, configure the Gateway application database. The [endpoint policy](reference/configuration.md) defaults to `*`, including private networks. To restrict destinations, set `gateway-cluster-access-endpoints: ["api.example.com:6443=192.0.2.10"]` at the top level of the `rlarkadm` control-plane configuration with your actual endpoint. Apply the same policy on all replicas. Restrict outbound traffic and use HTTPS for the console.

**The application database stores credentials in plaintext.** Restrict table and backup access. Use a dedicated identity with `get` on `pods` and `pods/log` and `create` on `pods/exec` in the workload namespaces. Require trusted placement metadata and prevent untrusted replacement of Pods between verification and access.

Prepare a self-contained kubeconfig with one context and either a static token or embedded client certificate and key. Use `certificate-authority-data` for TLS verification. For an endpoint without a trusted CA, set `insecure-skip-tls-verify: true` instead of supplying CA data. HTTPS remains required, but Gateway cannot authenticate the server and an impersonator could receive the token. To restore verification, replace the credential with one containing the CA and omit the skip field.

### Configure and verify direct access

1. In the management console, open **Cluster List**, select the cluster and open **Service access → Data plane service access**. Verify the cluster name and the card marked **Current**.
2. Click **Configure credential**, upload or paste the kubeconfig (up to 1 MiB) and click **Save credential**. The first save keeps standard access active.
3. Wait for the Agent to report at least one managed Pod, then click **Test connection**. This checks permissions in reported workload namespaces without running a container command or switching modes. The result applies only to the displayed revision.
4. Once all Gateway replicas support both operations, click **Enable direct access**. Check that **Direct access** is marked **Current**. Pick a running Worker you can access in that cluster. Refresh its live Pod logs and open a new WebTerminal to verify that you can read output and run a command.

### Restore standard access and troubleshoot

Replacing credentials or switching modes can interrupt active sessions. **Use standard access** retains the credential. **Delete profile** removes the saved credential and restores standard access. Delete the profile before deleting the cluster and revoke the credential separately on the target cluster. To rotate credentials, click **Replace credential**, save, retest and check the active mode.

For a `409` during testing or activation, refresh the page and verify the current revision and reported Pod placement before retrying. A failed request on the direct route does not automatically retry through the relay. See the [API reference](api/reference.md).

Manual tests resolve the endpoint afresh. After a DNS change, new log and terminal requests can still use the old IP for up to ten minutes, even under continuous use. Keep both addresses available during the transition. Existing streams do not migrate and failed operations are not replayed. For `400`, check the kubeconfig and endpoint rules: without `*`, at least one matching IP must be eligible before Gateway queries DNS.

Access settings allow up to 10 seconds for local lookups, 20 seconds in total for target resolution and permission checks across namespaces, and 10 seconds for final verification and saving. For `422`, check the target credential and permissions. For `502`, check target connectivity, DNS and API responsiveness. For `503`, check the management API and application database.

Profiles belong to a Cluster UID. A same-name replacement starts with Relay. Gateway removes orphaned profiles and credentials after confirming absence again at least 24 hours later. Offline or delisted clusters retain their profiles. Configuration changes require a successful audit write to `cluster_access_changes`; check database permissions if changes fail. The Gateway `/metrics` endpoint reports `rlark_gateway_cluster_access_operations_total`, `rlark_gateway_cluster_access_duration_seconds` and `rlark_gateway_cluster_access_sessions`. Terminal latency measures preparation, not command completion.

## 1. Deployment Architecture

RLark supports three deployment modes for different scenarios:

| Mode | Complexity | Use Case |
|------|-----------|----------|
| Docker Compose | Low | Local development, single-machine testing |
| Kubernetes | Medium | Production, cluster deployment |
| Raw Binary | High | Minimal deployment, embedded scenarios |

Two deployment tools are available for Kubernetes:

| Tool | Description |
|------|-------------|
| `rlarkadm` | CLI tool that reads a DeployConfig YAML and applies resources directly |
| Helm Charts | Standard Helm charts under `charts/` for control plane and data plane |

## 2. Helm Chart Deployment

Helm charts provide an alternative to `rlarkadm` for Kubernetes deployments. Two charts are available:

| Chart | Description |
|-------|-------------|
| `charts/rlark-control-plane` | KCP, etcd, PostgreSQL, Server, Gateway, Controller Manager, UI |
| `charts/rlark-data-plane` | Agent (Deployment), Node Agent (DaemonSet) |

### 2.1 Control Plane

All control-plane commands below require `/secure/control-plane-values.yaml` containing the four PostgreSQL
connections from the [configuration reference](reference/configuration.md#managed-control-plane-storage).
Copy and edit [the Helm values example](examples/control-plane-values.yaml); protect it with `chmod 600`.
Scheduling on allocated nodes also requires the dedicated reader in the example. See [reader setup](admin-guide/upgrade.md#control-plane-storage-deployment-and-recovery).
Use matching core/Gateway images that implement startup database initialization and `--storage-managed`; old release images
without this behavior cannot initialize or serve this deployment. Automated Docker/Raw control-plane installers
are not supported; their manual development examples are not the formal storage deployment path.

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --create-namespace
```

With KCP mode (default), a post-install hook Job extracts `admin.kubeconfig` from KCP, installs CRDs, and creates the `rlark-ui-auth` secret. Admin credentials are printed in the hook Job logs:

```bash
kubectl -n rlark-system logs job/kcp-post-install | grep -A2 "Admin password"
```

To use the target Kubernetes cluster as the management API instead of KCP:

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --create-namespace \
  --set managementApi=kubernetes \
  --set kcp.enabled=false \
  --set etcd.enabled=false
```

With `managementApi=kubernetes`, CRDs are installed directly into the target cluster by the chart. In the default kcp mode, a post-install hook installs CRDs into KCP instead.

#### Server Address

Gateway and Controller Manager call the Server API to sign certificates and proxy agent requests. The chart renders `--server-address` from the release namespace as `https://rlark-server.<namespace>.svc:8443`, so an installation in any namespace reaches the Server of the same release. Set `serverAddress` to point them at a different address, for example when the Server is exposed outside the cluster:

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --set serverAddress=https://rlark-server.example.com:8443
```

#### Storage Configuration

```bash
# PVC storage (recommended for production)
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --set global.storage.type=pvc \
  --set global.storage.storageClass=standard \
  --set global.storage.size=10Gi

# hostPath storage (single-node)
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --set global.storage.type=hostPath \
  --set global.storage.hostPath=/data/rlark
```

#### External Database

PostgreSQL is required. Supply `db`, `gatewayDB`, `dbMigration`, and `gatewayDBMigration` through a mode-0600 values
file, not password-bearing `--set` arguments. External databases require administrator-provisioned owners/grants;
`postgresql.enabled=false` does not deploy a local instance. For a fresh installer-owned instance, set
`postgresql.enabled=true` and separate bootstrap credentials. See the authoritative
[storage configuration](reference/configuration.md#managed-control-plane-storage) and
[initialization/recovery procedure](admin-guide/upgrade.md#control-plane-storage-deployment-and-recovery), including
the fresh-install `--wait`/`--atomic` limitation. Automated `rlarkadm` control-plane storage deployment is Kubernetes-only.

#### External etcd

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --set etcd.address=https://my-etcd.example.com:2379
```

#### etcd Cluster with hostPath

Deploy a 3-node etcd cluster using hostPath storage:

```yaml
# values.yaml
etcd:
  enabled: true
  replicas: 3
  storage:
    type: hostPath
    hostPath: /data/rlark/etcd
```

```bash
helm install rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml \
  --namespace rlark-system \
  --create-namespace \
  -f values.yaml
```

> **Note**: When redeploying with `hostPath` or `PVC` storage, delete existing etcd PVCs first:
> ```bash
> kubectl delete pvc -n rlark-system etcd-data-0 etcd-data-1 etcd-data-2
> ```

#### Image Configuration

All component images are configurable via `values.yaml`. Chart defaults use unprefixed tags
(`rlark:latest`, `rlark-gateway:latest`, `rlark-ui:latest`), while `make docker-build-*` defaults to
`rlinf/<image>:latest`. Override the chart image values with the exact tags you build and load,
or build with `REGISTRY=rlinf` and set `images.server=rlinf/rlark:latest`,
`images.controllerManager=rlinf/rlark:latest`, `images.gateway=rlinf/rlark-gateway:latest`,
and `images.ui=rlinf/rlark-ui:latest`. Loading a differently named tag does not satisfy a chart reference.
For registry deployment, override the values:

```yaml
images:
  gateway: your-registry/rlark-gateway:v0.0.50
  controllerManager: your-registry/rlark:v0.0.50
  server: your-registry/rlark:v0.0.50
  kcp: your-registry/kcp:v0.30.0
  etcd: your-registry/etcd:3.5.15-0
  ui: your-registry/rlark-ui:v0.0.50

# Image for KCP post-install hook (requires kubectl + shell)
hookImage: your-registry/bitnami/kubectl:1.33.1
```

Gateway requires the `rlark-gateway` image; Server, Controller Manager, Agent, network sidecar,
and injected tools use `rlark`. With DeployConfig, set `gateway-image` separately from
`server-image`, `controller-manager-image`, `agent-image`, and the data-plane `image` field.
These images are app-specific; `rlark` contains no Gateway or administration tools.
Supply both core and Gateway image references when upgrading a control plane; replacing a shared
core image alone does not update Gateway. Compose accepts `CORE_IMAGE` and `GATEWAY_IMAGE`.
Load locally built tags into every cluster that consumes them, or use published images from
`ghcr.io/rlinf/<image>:<version>`. See [Local Development](developer-guide/local-development.md)
for image build and release procedures.

### 2.2 Data Plane

First, obtain agent certificates from the control plane:

```bash
curl -X POST "http://localhost:8080/api/v1/certificates/agent" \
  -H "Content-Type: application/json" \
  -d '{"cluster_id": "beijing"}'
```

`certs.caCert`, `certs.agentCert`, and `certs.agentKey` have no defaults; the chart fails rendering when any of them is empty. Pass them from files at install time and never commit them into `values.yaml`:

```bash
helm install rlark-data-plane ./charts/rlark-data-plane \
  --namespace rlark-system \
  --set controlPlaneAddress=https://rlark-server.rlark-system.svc:8443 \
  --set-file certs.caCert=ca.crt \
  --set-file certs.agentCert=agent.crt \
  --set-file certs.agentKey=agent.key
```

Enable nodes for the node agent DaemonSet:

```bash
kubectl label node <node-name> rlark.io/enabled=true
```

For k3s or non-standard containerd paths:

```bash
helm install rlark-data-plane ./charts/rlark-data-plane \
  --namespace rlark-system \
  --set controlPlaneAddress=https://rlark-server.rlark-system.svc:8443 \
  --set agentNode.containerdSocket=/run/k3s/containerd/containerd.sock \
  --set-file certs.caCert=ca.crt \
  --set-file certs.agentCert=agent.crt \
  --set-file certs.agentKey=agent.key
```

## 3. Deployment Tool: rlarkadm

`rlarkadm` is RLark's deployment CLI for installing and uninstalling control-plane and data-plane components. Installation waits up to 180 seconds for each Kubernetes workload to become ready; there is no separate `health` subcommand.

```bash
# Install
rlarkadm install -f <config-file>

# Uninstall
rlarkadm uninstall -f <config-file>
```

### Configuration File Structure

A file describes exactly one plane and exactly one environment (`kubernetes`, `docker`, or `raw`). Start from the maintained examples instead of combining both planes in one YAML document:

```yaml
# Control plane
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: control
kubernetes:
  kubeconfig: /path/to/control-kubeconfig
  gateway-image: ghcr.io/rlinf/rlark-gateway:v0.1.1
  controller-manager-image: ghcr.io/rlinf/rlark:v0.1.1
  server-image: ghcr.io/rlinf/rlark:v0.1.1
  kcp-image: kcp:v0.30.0
  ui-image: ghcr.io/rlinf/rlark-ui:v0.1.1
  storage:
    type: pvc
    storage-class: ""
    size: 10Gi
```

`rlarkadm` passes `--server-address` to Gateway and Controller Manager so they call the Server deployed with them. It defaults to `https://rlark-server.<namespace>.svc:8443` for the namespace `rlarkadm` installs into. Set `server-address` at the top level of a control-plane configuration to point them at a different address, for example when the Server is exposed outside the cluster:

```yaml
server-address: https://rlark-server.example.com:8443
```

```yaml
# Data plane
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://rlark.example.com:8443
cert:
  ca-cert: |                # Inline PEM or an existing file path
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
  agent-cert: |
    -----BEGIN CERTIFICATE-----
    ...
    -----END CERTIFICATE-----
  agent-key: |
    -----BEGIN PRIVATE KEY-----
    ...
    -----END PRIVATE KEY-----
kubernetes:
  kubeconfig: /path/to/data-kubeconfig
  agent-image: ghcr.io/rlinf/rlark:v0.1.1
  image: ghcr.io/rlinf/rlark:v0.1.1       # Optional; enables Pod networking and SSH support
```

## 3. Kubernetes Deployment

By default, `rlarkadm` deploys kcp as the management API. To use the target Kubernetes cluster itself, set:

```yaml
kubernetes:
  management-api: kubernetes
```

In this mode, `rlarkadm` installs the RLark CRDs directly into the target cluster and does not deploy kcp or etcd. Server, Gateway, and Controller Manager use dedicated ServiceAccounts, ClusterRoles, and in-cluster credentials. Normal uninstall keeps the cluster-scoped CRDs, RLark custom resources, and management Secrets; removing them is a separate destructive operation.

With kcp, `rlarkadm` stores the Controller Manager election Lease in the management API's `default` namespace. When the target Kubernetes cluster is the management API, it stores the Lease in `rlark-system`, alongside the deployed control-plane workloads.

### 3.1 Control Plane Deployment

```bash
# 1. Prepare configuration file
cp apps/rlark/docs/examples/deploy-control-plane.yaml my-deploy.yaml

# 2. Modify image addresses and kubeconfig
# 3. Execute installation
rlarkadm install -f my-deploy.yaml

# 4. Verify
kubectl get pods -n rlark-system
```

Control plane components:

| Component | Replicas | Ports | Description |
|-----------|----------|-------|-------------|
| kcp | 1 | 6443 | API Server |
| etcd | 1 | 2379 | kcp storage; deployed only with `etcd-image` and no external address |
| postgresql | 1 | 5432 | RLark storage; deployed only when the top-level `db` block is set |
| server | 1 | 8443, 2222, 8888 | HTTPS, SSH, and health/metrics HTTP |
| controller-manager | 1 | 8080, 8081 | Metrics and health probes |
| gateway | 1 | 8090 | API Gateway in an `rlarkadm` deployment |
| ui | 1 | 80 | Web UI; proxies `/api/` to Gateway |

### 3.2 Data Plane Deployment

```bash
# 1. Obtain certificates from control plane (via Gateway API or manual signing)
# 2. Fill in configuration file
cp apps/rlark/docs/examples/deploy-data-plane.yaml my-data.yaml

# 3. Execute installation
rlarkadm install -f my-data.yaml

# 4. Verify
kubectl get pods -n rlark-system
```

Data plane components:

| Component | Replicas | Description |
|-----------|----------|-------------|
| agent | Deployment | Cluster-level synchronization (`--mode=cluster`) |
| agent-node | DaemonSet | Node networking and image pre-pull (`--mode=node`) |
| network-sidecar | Injected container | Added to eligible training Pods when `kubernetes.image` is set |

## 4. Docker Compose Deployment (Development)

Suitable for local development and testing:

```yaml
# docker-compose.yml
services:
  kcp:
    image: kcp:v0.30.0
    command: ["start", "--root-directory", "/data/kcp"]
    ports:
      - "6443:6443"
    volumes:
      - kcp-data:/data

  postgresql:
    image: postgres:15
    environment:
      POSTGRES_DB: rlark
      POSTGRES_USER: rlark
      POSTGRES_PASSWORD: CHANGE_ME
    ports:
      - "5432:5432"
    volumes:
      - pg-data:/var/lib/postgresql/data

volumes:
  kcp-data:
  pg-data:
```

For a NodeOnly Docker-host data-plane Agent, the console emits a copyable Docker Compose
sample (`compose.yaml`, `agent.yaml`) that runs `/usr/local/bin/agent` as a container
without systemd. It supports state persistence, loopback health/metrics, and an optional
read-only Docker version probe. See the [Docker container deployment sample](admin-guide/node-service-access.md#docker-container-deployment-first-sample),
including the separate development-only DinD experiment notes.

## 5. Component Configuration

### 5.1 Server

| Parameter | Default | Description |
|-----------|---------|-------------|
| `--kubeconfig` | `$KUBECONFIG` | Control plane kubeconfig |
| `--https-port` | `8443` | HTTPS service port |
| `--ssh-port` | `2222` | SSH service port |
| `--ssh-max-pending-targets` | `64` | Positive per-SSH-connection upstream-open limit; also bounds additional waiters, excluding established channels |
| `--ssh-admission-wait-timeout` | `5s` | Positive open-slot wait budget within the shared 30-second context deadline; a full wait queue rejects immediately |
| `--unsafe-http-port` | `8888` | Unauthenticated HTTP port for `/healthz`, `/readyz`, and metrics |
| `--db-config` | `""` | Database config file path |
| `--auto-sign-tls-ca-cert` | `false` | Generate the TLS CA and server certificate in Kubernetes when absent |
| `--tls-domains` | `localhost` | Comma-separated DNS names in the generated server certificate |

### 5.2 Controller-Manager

| Parameter | Default | Description |
|-----------|---------|-------------|
| `--kubeconfig` | `$KUBECONFIG` | Control plane kubeconfig |
| `--server-address` | `https://rlark-server.rlark-system.svc:8443` | Server address |
| `--leader-election` | `true` | Enable leader election |
| `--metrics-bind-address` | `:8080` | Metrics bind address |
| `--health-probe-bind-address` | `:8081` | `/healthz` and `/readyz` bind address |
| `--archive-ttl` | `5m` | Time to keep terminal resources in kcp before archiving |
| `--enable-secret-backend` | `false` | Use Kubernetes Secret as persistence backend (test mode, only when PostgreSQL is not configured) |

### 5.3 Gateway

Gateway application storage configuration is documented in the
[configuration reference](reference/configuration.md#gateway-application-database). Enabling it on an existing
deployment requires the [application data migration procedure](admin-guide/upgrade.md#gateway-application-data-migration).

| Parameter | Default | Description |
|-----------|---------|-------------|
| `--kubeconfig` | `$KUBECONFIG` | Control plane kubeconfig |
| `--addr` | `:8080` | Standalone default; `rlarkadm` overrides it to `:8090` |
| `--db-config` | `""` | Legacy core archive selection marker; nonempty enables core APIs, file is not read |
| `--core-archive` | `false` | Enable core snapshot and restore services |
| `--enable-secret-backend` | `false` | Unsupported; enabling blocks Gateway startup |
| `--server-address` | `https://rlark-server.rlark-system.svc:8443` | Server address for certificate signing |

### 5.4 Agent

Ready-to-use data-plane manifests: [agent-rbac.yaml](examples/agent-rbac.yaml) and [agent-deploy.yaml](examples/agent-deploy.yaml).

| Parameter | Default | Description |
|-----------|---------|-------------|
| `--kubeconfig` | `$KUBECONFIG` | Data plane kubeconfig |
| `--server-address` | `https://localhost:8443` | Control plane Server address |
| `--client-cert` | `""` | Agent certificate path |
| `--client-key` | `""` | Agent private key path |
| `--ca-cert` | `""` | CA certificate path |
| `--mode` | `cluster` | Role: `cluster` / `node`; local composition uses `--node-startup=embedded` |
| `--rlark-server-ssh-address` | `""` | Server SSH address (`user@host:port`) |
| `--rlark-server-ssh-host-key` | `""` | Server SSH host public key |
| `--agent-type` | `kubernetes` | Case-insensitive startup selector; Docker/Raw execution unsupported |
| `--leader-election` | `false` | Installer may set this legacy flag; current Agent managers do not enforce leadership through it |
| `--image` | `""` | RLark tools/network/SSH image; required for Kubernetes cluster-mode Task assembly |
| `--in-cluster` | `false` | `rlarkadm` sets it in Kubernetes mode |
| `--insecure-skip-tls-verify` | `false` | Skip TLS certificate verification |

### 5.5 Env Mode

RLark supports three deployment environment modes, configured in the DeployConfig YAML:

| Mode | Description | Use Case |
|------|-------------|----------|
| `kubernetes` | Deploy to K8s cluster | Production, GPU cluster |
| `docker` | Manage via Docker API (TODO) | Edge devices, single-node |
| `raw` | Download artifact and execute (TODO) | Bare metal, embedded |

In the config file, specify exactly one of `kubernetes`, `docker`, or `raw` env blocks.

### 5.6 Agent Modes

Agent supports two roles via `--mode`, independently from deployment method:

| Mode | Description | Component |
|------|-------------|-----------|
| `cluster` | Cluster-level workload management | Deployment (agent) |
| `node` | Node-level network operations | DaemonSet (agent-node) |
| `cluster` + `--node-startup=embedded` | Add local node services under shared fatal-error cancellation/join | Manually supervised process |

External node startup is the default; `rlarkadm` and Helm retain separate Deployment/DaemonSet workloads and canonical lower-case runtime arguments. Embedded does not discover or deploy remote agents and needs both roles' mounts/permissions, node name and separate metrics ports (cluster `:8081`, node `:8082`). Legacy combined mode and unimplemented managed are rejected. Startup-only Agent YAML, local checks, source diagnostics and environment compatibility are described in the [configuration reference](reference/configuration.md#agent-startup-file-and-validation); it is not DeployConfig and has no reload/rollout controller.

When `--mode=node`, the agent runs as a DaemonSet on each node, handling SSH tunnel setup for cross-cluster networking.

The cluster agent reports Node storage capacity by reading kubelet stats through the API server node proxy (`api/v1/nodes/<node>/proxy/stats/summary`). Its ServiceAccount therefore needs `get` on the `nodes/proxy` subresource; without it the agent logs `failed to get kubelet storage stats ... 403 Forbidden` on every sync and Node `status.storage` stays empty. The Helm chart and `rlarkadm` already grant it; a hand-written RBAC manifest must include it (see [agent-rbac.yaml](examples/agent-rbac.yaml)).

## 6. Addon Configuration

rlark supports declarative Addon management across data plane clusters. Addons are defined in the addon catalog (`../pkg/addons/catalog/`) and installed via the Addon API.

### 6.1 Addon Catalog Structure

```
pkg/addons/catalog/
├── embodied-runtime-device-plugin/
│   ├── addon.yaml          # Metadata, renderer, and parameter-to-values mappings
│   └── values.yaml         # Native defaults for the shared chart
├── csi-driver-rclone/
│   ├── addon.yaml          # Addon metadata (name, version, category: storage)
│   └── manifests/
│       ├── controller.yaml  # CSI Controller Deployment
│       ├── node.yaml        # CSI Node DaemonSet
│       ├── configmap.yaml   # RClone configuration
│       ├── csidriver.yaml   # CSIDriver resource
│       └── rbac.yaml        # RBAC permissions
└── fluent-bit/
    ├── addon.yaml           # Addon metadata and logging backend configuration
    └── manifests/
        ├── daemonset.yaml   # Fluent Bit log collector DaemonSet
        ├── configmap.yaml   # Input, filter, and output configuration
        ├── secret.yaml      # Backend credentials
        └── rbac.yaml        # RBAC permissions
```

Key configurable parameters for `embodied-runtime-device-plugin`:

| Parameter | Description | Default |
|-----------|-------------|---------|
| `deviceCount` | Number of devices exposed per node | `"1"` |
| `robots` | Global robot configuration in YAML | `""` |
| `macvlans` | Global MacVlan configuration in YAML | `""` |
| `hostMacvlans` | Host macvlan YAML; non-empty config automatically enables webhook and plugin hostPID | `""` |
| `nodeOverrides` | Per-node YAML overrides keyed by node name | `""` |
| `image` | Device plugin container image | `rlinf/embodied-runtime:v0.1.0-b4b4d6f8` |
| `rendererImage` | Node-level config renderer initContainer image (yq) | `yq:4.53.2` |
| `cameraImage` | Camera controller container image | `rlinf/camera-base:v0.1.0-946787a0` |
| `rosImage` | ROS controller container image | `rlinf/serl_franka_controllers:v0.1.0-libfranka-0.19.0-frankaros-0.10.2` |
| `nodeSelector` | Node selector for DaemonSet scheduling | `""` |
| `robotTolerationKey` | Toleration key for robot nodes | `rlinf.io/robot` |

The addon also deploys two headless Services (`camera-controller-headless` and `ros-controller-headless`) for stable DNS-based discovery of camera and ROS controllers within the cluster.

Key configurable parameters for `csi-driver-rclone`:

| Parameter | Description | Default |
|-----------|-------------|---------|
| `rcloneImage` | RClone CSI driver container image | `rlinf/csi-rclone/csi-driver-rclone:v0.2.0` |
| `csiProvisionerImage` | CSI provisioner sidecar image | `rlinf/csi-rclone/csi-provisioner:v6.2.0` |
| `livenessProbeImage` | Liveness probe sidecar image | `rlinf/csi-rclone/livenessprobe:v2.18.0` |
| `nodeDriverRegistrarImage` | Node driver registrar sidecar image | `rlinf/csi-rclone/csi-node-driver-registrar:v2.16.0` |
| `driverName` | CSI driver registration name | `rclone.csi.veloxpack.io` |
| `nodeSelector` | Node DaemonSet selector in `label=value` format | `""` |
| `controllerReplicas` | Controller Deployment replicas | `1` |
| `controllerLogLevel` | Controller log level (0-10) | `5` |
| `nodeLogLevel` | Node DaemonSet log level (0-10) | `5` |

The RClone CSI driver enables dynamic provisioning of PersistentVolumes backed by remote storage (S3, GCS, Azure Blob, etc.) via RClone.

Key configurable parameters for `fluent-bit`:

| Parameter | Description | Default |
|-----------|-------------|---------|
| `backend` | Logging backend; currently only `sls` is supported | `sls` |
| `endpoint` | Backend endpoint; for SLS, the Kafka endpoint | `""` |
| `project` | SLS project or backend tenant/organization | `""` |
| `logstore` | SLS Logstore or backend index | `""` |
| `accessKeyId` | Backend authentication ID | `""` |
| `accessKeySecret` | Backend authentication secret | `""` |
| `clusterId` | Value attached to logs as the `cluster_id` label | `""` |
| `image` | Fluent Bit container image | `fluent/fluent-bit:3.1.8` |
| `cpuLimit` | Fluent Bit CPU limit | `200m` |
| `memoryLimit` | Fluent Bit memory limit | `256Mi` |

For SLS, set `endpoint` to `<project>.<endpoint>:<port>` (public port `10012`, private port `10011`), `project` to the SLS project, `logstore` to the Kafka topic, and provide an AccessKey with SLS write permission.

The bundled Fluent Bit collector tails Pod stdout and stderr in `rlark-system`, `ns-default` and `ns-te-*`. It sends tenant workload records to SLS only when the Agent supplies a Job name, a Task name and matching Task UIDs, and the namespace matches the tenant ID. It does not echo workload lines to collector stdout.

For [historical Job logs](user-guide/jobs.md), enable SLS indexing and analytics on the JSON subfields `content.tenant`, `content.job`, `content.task`, `content.pod` and `content.container`. Upgrade the cluster Agent and reapply the Fluent Bit add-on on each data plane. Verify that its DaemonSet has rolled out and that a new Job returns indexed records and a Worker list before stopping it. A missing analytics column prevents Worker discovery. A live Pod read does not backfill SLS. Logs that were never collected cannot be recovered after Pod removal.

The built-in Embodied Runtime Addon reuses the single chart in `apps/embodied-runtime/charts/embodied-runtime`. Agent renders it offline through the Helm SDK and owns apply/cleanup, without creating a Helm release. Global or node-specific non-empty `host_macvlans` automatically enables network setup. Update Agent/Gateway/UI for the embedded chart and device editor. No manual initContainer, device Environment, or CRD change is needed.

### 6.2 Installing an Addon

```bash
# Install an addon to a specific cluster
curl -X POST "http://localhost:8080/api/v1/clusters/agent-beijing/addons" \
  -H "Content-Type: application/json" \
  -d '{
    "addonName": "embodied-runtime-device-plugin",
    "version": "v0.1.0",
    "values": {
      "image": "rlinf/embodied-runtime:v0.1.0-b4b4d6f8"
    }
  }'
```

### 6.3 Managing Addons

```bash
# List available addons in catalog
curl "http://localhost:8080/api/v1/addons"

# List installed addons across all clusters
curl "http://localhost:8080/api/v1/installed-addons"

# List addons in a specific cluster
curl "http://localhost:8080/api/v1/clusters/agent-beijing/addons"

# Get addon details
curl "http://localhost:8080/api/v1/clusters/agent-beijing/addons/embodied-runtime-device-plugin"

# Update addon configuration
curl -X PUT "http://localhost:8080/api/v1/clusters/agent-beijing/addons/embodied-runtime-device-plugin" \
  -H "Content-Type: application/json" \
  -d '{
    "values": {
      "image": "rlinf/embodied-runtime:v0.1.0-b4b4d6f8"
    }
  }'

# Uninstall an addon
curl -X DELETE "http://localhost:8080/api/v1/clusters/agent-beijing/addons/embodied-runtime-device-plugin"
```

## 7. Storage Configuration

### 7.1 Control Plane Storage

| Component | Data Content | Recommended Size |
|-----------|-------------|-----------------|
| kcp | All CRD objects | 10Gi |
| etcd | kcp metadata | 8Gi |
| postgresql | SSH keys, user data | 30Gi |

### 7.2 Storage Types

| Type | Description | Use Case |
|------|-------------|----------|
| `emptyDir` | Ephemeral storage, lost on Pod deletion | Testing |
| `hostPath` | Node local path | Single-node deployment |
| `pvc` | Persistent volume | Production |

## 8. Network Requirements

### 8.1 Port Exposure

| Component | Port | Protocol | Description |
|-----------|------|----------|-------------|
| UI | 80 | HTTP | Browser entry; proxies `/api/` to Gateway |
| Gateway | 8090 | HTTP | Internal API in `rlarkadm` (`8080` standalone default) |
| Server | 8443 | HTTPS/WSS | Agent tunnels, proxying, and certificates |
| Server | 2222 | SSH | User and cross-cluster SSH |
| Server | 8888 | HTTP | Internal health and metrics |
| kcp | 6443 | HTTPS | Internal control plane API |

### 8.2 Network Topology

```text
User / browser ──HTTP──▶ UI (:80) ──/api proxy──▶ Gateway (:8090)
User SSH client ───────▶ Server (:2222)
                                      ▲
Data plane cluster ──outbound WSS─────┤ Server (:8443)
  ├─ agent Deployment (cluster mode)  │
  └─ agent-node DaemonSet (node mode) ┘

Server / Gateway / Controller Manager ──HTTPS──▶ kcp (:6443)
```

Both data-plane agents initiate outbound connections to Server, so no inbound data-plane port is required. Expose UI port 80 and, when needed, Server ports 8443 and 2222; keep Gateway, kcp, and health/metrics ports internal.

## 9. Certificate Management

### 9.1 Certificate Types

| Certificate | Purpose | Issuance |
|-------------|---------|----------|
| CA Certificate | Root certificate, signs other certificates | Generated at deployment |
| Agent Certificate | Agent connects to control plane | Admin issues via Gateway API |
| Domain Certificate | Cross-cluster Pod communication | Controller-Manager auto-issues |
| SSH Certificate | User SSH login | Server issues on-the-fly during authentication |

### 9.2 Issuing Agent Certificates

```bash
# UI proxies /api/ to Gateway.
kubectl port-forward -n rlark-system svc/rlark-ui 8080:80

curl -X POST "http://localhost:8080/api/v1/certificates/agent" \
  -H "Content-Type: application/json" \
  -d '{"cluster_id": "beijing"}'
```

Returns certificate and private key for deployment to the data plane Agent.

### 9.3 UI Authentication

During deployment, `rlarkadm` automatically creates a `rlark-ui-auth` Secret containing randomly generated passwords and the JWT signing key. It is stored in the kcp `default` namespace when kcp is used, or in `rlark-system` when the target Kubernetes cluster is the management API:

| Key | Purpose |
|-----|---------|
| `admin-password` | Admin role password (16 random characters) |
| `user-password` | User role password (16 random characters) |
| `jwt-signing-key` | 32-byte HS256 signing key; existing Secrets are upgraded without rotating an existing key |

Passwords are displayed in the install summary; the signing key is not. The web UI uses `POST /api/v1/auth/login` to authenticate and obtain an expiring JWT.

## 10. Production Deployment and High Availability

### 10.1 Current `rlarkadm` Scope

The maintained `rlarkadm` example deploys one replica of each enabled control-plane component. kcp is currently limited to one replica; an explicit `kubernetes.kcp.replicas` value greater than one is rejected, and global `replicas` does not scale kcp. RLark does not currently document or validate a production HA topology for the other components, so increasing replica counts alone must not be assumed to provide high availability.

For production, keep the maintained single-replica topology unless you have independently designed and tested the component topology, shared state, traffic routing, failure recovery, and storage behavior. Use externally managed highly available data services where required; `rlarkadm` does not configure PostgreSQL primary/standby replication.

### 10.2 External etcd

```yaml
kubernetes:
  etcd:
    address: https://my-etcd.example.com:2379
    # Do not deploy built-in etcd
```

### 10.3 External PostgreSQL

Configure all four connections and provision owner/runtime grants using the
[storage configuration](reference/configuration.md#managed-control-plane-storage) and
[migration procedure](admin-guide/upgrade.md#control-plane-storage-deployment-and-recovery).

Configure the Gateway application database with `--application-db-config` separately from core control-plane storage. Gateway initializes its tenant store before serving HTTP. For startup errors and application-database outages, see [Tenant lifecycle operations](admin-guide/tenant-operations.md).

Gateway initializes the tenant schema and reserved tenant before serving requests. Follow the [tenant resource upgrade procedure](admin-guide/upgrade.md#upgrading-tenant-resources) to prepare database roles, check existing volumes and sequence the rollout.

## 11. Monitoring & Operations

### 11.1 Prometheus Metrics

Gateway and Server expose Prometheus metrics:

- `rlark_gateway_requests_total`: Gateway request count
- `rlark_gateway_request_duration_seconds`: Request latency
- `rlark_proxy_requests_total`: Server proxy request count
- `rlark_peer_connections`: Current peer connections
- `rlark_ssh_connections_total`: SSH connection count

Controller Manager publishes one series set per reconcile pass on `--metrics-bind-address`:

- `rlark_controller_reconcile_total{controller,outcome}`: Completed reconcile passes, partitioned by the classified outcome (`Succeeded`, `WaitingForChange`, `Retrying`, `CleanupInProgress`, `Blocked`, `Dropped`)
- `rlark_controller_reconcile_failures_total{controller,reason}`: Passes that returned an error, partitioned by the reason code
- `rlark_controller_reconcile_duration_seconds{controller}`: Wall-clock duration of a pass

Label values come from closed sets declared in Go source (resource kind, outcome enum, reason constants). Object names, namespaces, UIDs, and raw error strings are never used as labels, so series count does not grow with the number of objects.

The full set of RLark metrics and their labels is documented in the [Prometheus Metrics reference](reference/metrics.md).

#### Prometheus Operator integration

Both Helm charts can create Prometheus Operator monitor objects so an Operator-managed Prometheus scrapes the component metrics. The integration is disabled by default because it requires the `monitoring.coreos.com` CRDs:

```bash
helm upgrade rlark-control-plane ./charts/rlark-control-plane \
  -f /secure/control-plane-values.yaml --namespace rlark-system \
  --set monitoring.enabled=true
```

The control-plane chart creates a ServiceMonitor for `rlark-server` (Service port `metrics`, `:8888/metrics`) and a PodMonitor for `rlark-gateway` (`:8090/metrics`) and `rlark-controller-manager` (`:8080/metrics`). The data-plane chart creates a PodMonitor for `rlark-agent` and `rlark-agent-node` (`:8081/metrics`). Every object is created in the release namespace.

`monitoring.interval`, `monitoring.scrapeTimeout`, and `monitoring.labels` customize every generated object; `monitoring.labels` lets a Prometheus that uses a non-empty selector select them. The PodMonitor endpoints reference the metrics port by number, so an endpoint resolves only when the container declares that port as a `containerPort`; the charts declare these ports.

kcp is not covered by the charts: it serves `/metrics` only on its authenticated secure API port, so scraping it requires an authenticated ServiceMonitor rather than the plain-HTTP monitors above.

### 11.2 Logging

Structured logging (zap), controlled via `LOG_LEVEL` environment variable:

```bash
LOG_LEVEL=debug ./bin/server --kubeconfig ...
```

Credential-bearing fields are masked before they are written: passwords, tokens, secrets, API keys, credentials, authorization headers, and cookies appear as `[REDACTED]`, including the same keys nested in logged maps and structs. Masking is based on field names, so a secret interpolated into the message text is not detected.

### 11.3 Health Checks

`rlarkadm install` waits for each Deployment, StatefulSet, and DaemonSet to report all desired replicas ready. For later checks:

```bash
kubectl get deploy,statefulset,daemonset -n rlark-system
kubectl rollout status deployment/rlark-server -n rlark-system
kubectl rollout status deployment/rlark-agent -n rlark-system
kubectl rollout status daemonset/rlark-agent-node -n rlark-system

# Server health (normally cluster-internal)
kubectl port-forward -n rlark-system svc/rlark-server 8888:8888
curl --fail http://localhost:8888/healthz
curl --fail http://localhost:8888/readyz

# Controller Manager health
kubectl port-forward -n rlark-system deployment/rlark-controller-manager 8081:8081
curl --fail http://localhost:8081/healthz
curl --fail http://localhost:8081/readyz
```

Gateway and Agent expose metrics but do not define dedicated HTTP health routes; use Kubernetes workload readiness and logs for them.

Controller Manager separates the two probes:

- `/healthz` (liveness) only answers whether the process itself is alive. It deliberately does not check the management API or any other external dependency, because a dependency outage would otherwise be amplified into a restart storm.
- `/readyz` (readiness) reports whether the informer caches have synced. Before the caches sync, a reconcile pass would decide from an incomplete view, so the instance is not ready to serve.

## 12. Upgrades

```bash
# 1. Update image versions
# 2. Rolling update (Kubernetes native support)
kubectl rollout restart deployment -n rlark-system

# 3. Verify
kubectl get pods -n rlark-system
```

## 13. Troubleshooting

### Agent Cannot Connect to Server

1. Check if Agent certificate is valid (not expired, signed by correct CA)
2. Check network connectivity: `curl -k https://<server>:8443`
3. Check Server logs: `kubectl logs -n rlark-system deployment/rlark-server`

### Training Job Cannot Start

1. Check if Node has sufficient resources: `kubectl describe node <node-name>`
2. Check Task status: query the corresponding Task CR
3. Check cluster Agent logs: `kubectl logs -n rlark-system deployment/rlark-agent`

### Cross-Cluster Network Not Working

1. Check if DomainPeer has been created
2. Check if Domain certificate was signed successfully
3. Check if network-sidecar is injected into the Pod

## 14. Physical Device Onboarding

For the complete workflow for onboarding GPU nodes, robots, cameras, and other physical devices, configuring the Embodied Runtime, and submitting device workloads, see [Embodied Device Onboarding](admin-guide/embodied-runtime.md).
