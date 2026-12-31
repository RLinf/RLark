# Quick Start

The core image remains named `rlark` and contains Server, Controller Manager,
Agent, network-sidecar, and rlark-tools only. Gateway uses `rlark-gateway`;
administration tools use `rlarkadm`. Quickstart builds and pushes core and
Gateway separately with the app Dockerfiles. Compose uses `CORE_IMAGE` and
`GATEWAY_IMAGE` rather than a shared `IMAGE`, with `/usr/local/bin/` commands.

!!! warning "Development version"
    RLark does not currently have a stable release. These instructions target the latest `main` branch, which is a development snapshot and may change without backward-compatibility guarantees. Clone or update `main` and build all components from the same commit.

Choose one of two approaches to complete the minimum RLark lifecycle:

| Approach | Description | Best for |
|----------|-------------|----------|
| [**A: One-Click Deployment (CLI)**](#a-one-click-deployment-cli) | One script deploys everything: control plane, data plane, cross-cluster test | Quick evaluation, CI/CD |
| [**B: UI-based (Interactive)**](#b-ui-based-interactive) | Start control plane + UI, then onboard clusters in the Admin Console and submit Jobs in the Platform Console | Understanding the workflow, demos |

---

## Environment Requirements

| Tool | Version | Purpose |
|------|---------|---------|
| Docker | >= 24.0 | Run containers |
| kind | >= 0.20 | Run local k8s data plane |
| kubectl | >= 1.28 | Interact with clusters |
| jq | >= 1.6 | Parse JSON |
| curl | >= 7.68 | Call the Gateway REST API |
| python3 | >= 3.8 + PyYAML | Process kubeconfig |
| node + npm | >= 18 | UI dev server (Method B only) |

Root access is not required. Your user must be able to access the Docker daemon (for example, through membership in the platform's Docker group or Docker Desktop). Verify access before starting:

```bash
docker info
```

If this fails with a permission error, fix Docker access according to your operating system's guidance rather than running the entire quick start with `sudo`.

### Recover from a Failed Run

Use an absolute path to an empty directory for the first run. Both control-plane scripts mark it with `.rlark-quickstart`. Reruns can overwrite generated files and recreate the local Compose volumes, but keep unrelated files. If the directory is unmarked, contains symlinks or belongs to another user, choose a new empty directory. Back up any credentials you need before manually removing old files. After fixing the reported problem, rerun the same script. If automatic cleanup cannot proceed, clean the local environment first:

```bash
docker compose -f apps/rlark/docs/examples/docker-compose.yml down -v
kind delete cluster --name rlark-data-1
kind delete cluster --name rlark-data-2
docker rm -f local-registry
# Inspect the runtime directory and remove only unneeded Quick Start files.
```

Cleanup commands can report that absent resources were not found; that is safe to ignore. These commands remove Quick Start state, including the local PostgreSQL volume, so do not use them for an environment whose data you need to retain.

---

## A: One-Click Deployment (CLI)

One script builds images, starts the control plane, creates kind clusters, deploys agents, and runs a cross-cluster connectivity test. Clone the RLark repository and run the script from inside that clone: it builds the binaries and container images from the repository at the path where the script lives.

### 1. Run the Script

```bash
bash apps/rlark/docs/examples/quickstart.sh
```

The script completes these steps:

| Step | Description |
|------|-------------|
| 0 | Check prerequisites |
| 1 | Create the runtime directory `~/.rlark/quickstart` (or `$RLARK_RUNTIME_DIR`) |
| 2 | Start local Docker registry |
| 3 | Build 5 binaries, create Docker image, push to local registry |
| 4 | Ensure kind node image |
| 5 | Start kcp and PostgreSQL |
| 6 | Configure kubeconfig, install CRDs, create UI credentials |
| 7 | Start control plane (server, gateway, controller-manager) |
| 8 | Create kind clusters (`rlark-data-1`, `rlark-data-2`) |
| 9 | Deploy agents (certificates, RBAC, cluster Agent Deployment and node Agent DaemonSet) |
| 10 | Verify kind Node identities and confirm exclusive scheduling grants for the default tenant |
| 11 | Create cross-cluster test resources (Workspace, Domain, Job) |
| 12 | Verify cross-cluster network connectivity |

#### Advanced options

The one-click script accepts environment variables rather than command-line flags:

```bash
# Create three data plane clusters instead of the default two
CLUSTER_COUNT=3 bash apps/rlark/docs/examples/quickstart.sh

# Use a different kind node image (default: kindest/node:v1.31.0)
KIND_IMAGE=kindest/node:v1.32.0 bash apps/rlark/docs/examples/quickstart.sh

# Combine both settings
CLUSTER_COUNT=3 KIND_IMAGE=kindest/node:v1.32.0 \
  bash apps/rlark/docs/examples/quickstart.sh

# Use a different Ray version for the sample workload image (default: 2.9.0)
RAY_VERSION=2.9.3 bash apps/rlark/docs/examples/quickstart.sh

# Store generated files and kubeconfigs in another directory (default: ~/.rlark/quickstart)
RLARK_RUNTIME_DIR="$HOME/rlark-quickstart" bash apps/rlark/docs/examples/quickstart.sh

# Pull kcp or PostgreSQL from another registry (Compose defaults: ghcr.io/kcp-dev/kcp:v0.30.0, postgres:15)
KCP_IMAGE=registry.example.com/kcp:v0.30.0 POSTGRES_IMAGE=registry.example.com/postgres:15 \
  bash apps/rlark/docs/examples/quickstart.sh
```

`CLUSTER_COUNT` controls how many `rlark-data-N` clusters are created. `KIND_IMAGE` must name a kind-compatible node image; the script first checks the local Docker image cache, then tries Docker Hub and its configured mirror. `RLARK_RUNTIME_DIR` places every generated file (kubeconfigs, kind config, database and application config files, certificates) under one directory; the default stays below `$HOME` because Docker Desktop only shares `$HOME` with containers, so files in `/tmp` cannot be bind-mounted. `APP_DB_CONFIG` points Compose at the Gateway application database config file, defaulting to the `app-db-config.yaml` beside `docker-compose.yml`. `KCP_IMAGE` and `POSTGRES_IMAGE` override the Compose images for restricted networks where the default registries are unreachable. `RAY_VERSION` selects the `rayproject/ray` tag used by the sample cross-cluster workloads; the script appends `-py310` (or `-py310-aarch64` on ARM hosts) and pushes it to the local registry as `localhost:5555/ray:quickstart`. This image is several GB, so the first run needs free disk space and time to pull it.

Both control-plane startup scripts copy the scheduling reader file to `$RLARK_RUNTIME_DIR/node-allocation-db.yaml` (under `$HOME/.rlark/quickstart` by default). With matching images that support node allocations, Controller Manager uses this account to read the Gateway scheduling view. For standalone Compose or an existing volume, see [control-plane deployment](admin-guide/control-plane.md).

The example reserves `10.240.0.0/24` for the platform and `10.241.0.0/16` for tenant /24 networks. When reusing a PostgreSQL volume, create the dedicated domain writer with database CONNECT and schema USAGE before starting the tenant-enabled images. See [Configuration](reference/configuration.md).

Go modules are downloaded during image builds through the `GOPROXY` and `GOSUMDB` build arguments. The quickstart scripts pass `GOPROXY=https://goproxy.cn,direct` and `GOSUMDB=sum.golang.org` by default. For restricted networks, set those environment variables to override them. For direct `make docker-build` / `make docker-push` runs in the application Makefiles, the same values can be passed as `GOPROXY=... GOSUMDB=...`.

### 2. Sign in to the UI

After the script completes, start the UI locally:

```bash
cd apps/rlark-ui
npm install
VITE_DATA_MODE=backend npm run dev
```

Open `http://localhost:5173/admin`. Use the credentials from the script output:

| Service | URL | Purpose |
|---------|-----|---------|
| Admin Console | `http://localhost:5173/admin` | Cluster onboarding, nodes, certificates |
| Platform | `http://localhost:5173` | Jobs, Workers, storage |
| Gateway API | `http://localhost:9000` | Automation |

### 3. Clean Up

```bash
docker compose -f apps/rlark/docs/examples/docker-compose.yml down
kind delete cluster --name rlark-data-1
kind delete cluster --name rlark-data-2
docker rm -f local-registry
# Inspect the runtime directory and remove only unneeded Quick Start files.
```

---

## B: UI-based (Interactive)

This approach separates the control plane and data plane, letting you use the admin console to create clusters and the platform to submit jobs.

### 1. Start the Control Plane and UI

```bash
bash apps/rlark/docs/examples/quickstart-cp.sh
```

This script:
- Builds and pushes Docker images
- Starts kcp, PostgreSQL, and the control plane (server, gateway, controller-manager)
- Starts the UI dev server at `http://localhost:5173`
- Prints admin credentials

!!! tip "Keep the terminal open"
    The UI dev server runs in the foreground. Keep this terminal open while you use the UI. Press `Ctrl+C` to stop the UI when done.

To start only the control plane without installing Node.js or running the UI dev server, pass `--no-ui`:

```bash
bash apps/rlark/docs/examples/quickstart-cp.sh --no-ui
```

The output shows:

```
Control plane:
  kcp:                      localhost:6443
  rlark-server:             localhost:8443
  rlark-gateway (REST API): localhost:9000
  UI (admin console):       http://localhost:5173/admin
  UI (platform):            http://localhost:5173

Credentials:
  admin / <random-password>
  user  / <random-password>

Next steps:
  1. Open http://localhost:5173/admin and sign in as admin
  2. Go to Cluster Management → Create Cluster
  3. Enter a cluster name (e.g. my-cluster) and create it
  4. Copy the cluster name and run: bash quickstart-dp.sh --cluster-id my-cluster
  5. Return to the UI to create domains and submit jobs
```

### 2. Create a Cluster in the Admin Console

1. Open `http://localhost:5173/admin` and sign in as `admin`
2. Open the cluster list in **Cluster Management** and choose **Create Cluster**
3. In the floating dialog, select **Cluster-wide access (Kubernetes)** and enter a cluster ID (e.g. `my-cluster`)
4. Click **Create cluster** — only the empty cluster is created; no credentials are issued. For manual deployment, open **Access management → Add credential** to explicitly issue and securely copy deployment text; the script below obtains its own credential
5. Keep the entered cluster name for the next step (e.g. `my-cluster`)

### 3. Deploy the Data Plane

Run the data plane script with the cluster name from step 2:

```bash
bash apps/rlark/docs/examples/quickstart-dp.sh --cluster-id my-cluster
```

This script:
- Creates a kind cluster
- Requests an agent certificate from the Gateway for the given cluster-id (no need for the `deploy-conf.yaml` from the UI)
- Deploys the agent with the certificate
- Verifies node registration

!!! note "About deploy-conf.yaml"
    The `deploy-conf.yaml` shown in the UI after creating a cluster is for **manual deployment** (e.g., on a real cluster). The script automatically requests certificates from the Gateway API, so this file is not needed.

To deploy multiple data plane clusters, create them in the UI first, then pass all cluster-ids to a single script invocation:

```bash
# Create cluster-1 and cluster-2 in the UI, then:
bash apps/rlark/docs/examples/quickstart-dp.sh \
  --cluster-id my-cluster-1 \
  --cluster-id my-cluster-2
```

The script derives the number of kind clusters from the number of repeated `--cluster-id` options. Use `--cluster-name` to change the kind cluster name prefix (the default is `rlark-data`); an index is always appended, even for one cluster:

```bash
# Creates edge-1 and edge-2 for the two cluster IDs
bash apps/rlark/docs/examples/quickstart-dp.sh \
  --cluster-id my-cluster-1 \
  --cluster-id my-cluster-2 \
  --cluster-name edge

# Override the kind node image (default: kindest/node:v1.31.0)
KIND_IMAGE=kindest/node:v1.32.0 \
  bash apps/rlark/docs/examples/quickstart-dp.sh --cluster-id my-cluster
```

The control-plane and data-plane scripts must use the same `RLARK_RUNTIME_DIR`. The control-plane script creates `kcp-kubeconfig.yaml` at the root of that directory for the data-plane Agent.

`CLUSTER_COUNT` is not an input for `quickstart-dp.sh`; it is calculated internally from the supplied cluster IDs. Set `CLUSTER_COUNT` only when running the one-click `quickstart.sh` script.

### 4. Verify the Cluster and Nodes

**Using the UI:** Admin Console → Clusters and Nodes. Verify both clusters are online and their nodes are synchronized. In **Node Management**, assign the example nodes to the default tenant before submitting Jobs. The one-click script performs this step automatically and stops if the allocation cannot be confirmed.

**Using the API:** Every `/api/v1` route except `/api/v1/auth/login` requires a JWT, so log in first and send the returned token as a bearer token. The `admin` password is printed by the quickstart script and also stored in the `rlark-ui-auth` secret.

```bash
TOKEN=$(curl -fsS -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<admin-password>"}' \
  "http://localhost:9000/api/v1/auth/login" | jq -r .token)

curl -fsS -H "Authorization: Bearer $TOKEN" \
  "http://localhost:9000/api/v1/rlinf.io/v1alpha1/nodes" | \
  jq '.items[] | {name: .metadata.name, cluster: .metadata.labels["rlark.io/cluster-id"]}'
```

`quickstart-dp.sh` performs this login itself. Export `RLARK_TOKEN` with an existing admin token to reuse one instead.

### 5. Create a Job via the UI

1. Open `http://localhost:5173` and sign in as `user`
2. Navigate to **Jobs** → **Create job**
3. Select **Custom job** as the job type
4. In the **Roles & Resources** step, click **Add Role** and name it `worker`. The first role is the Header role
   automatically; no extra action is required.
5. In the **Worker Config** step:
   - **Target cluster**: select your cluster (for example `rlark-agent-my-cluster-1`)
   - **Scheduling mode**: choose **Select nodes** and pick one node, which yields 1 worker
   - **Image**: `localhost:5555/ray:quickstart` (pushed by the quickstart script into the local registry)
6. In the **Common Config** step, set **Run Script** to `echo hello from RLark; sleep 3600`

> **Screenshot note:** Screenshots are from an example environment. Resource names and data are illustrative; your environment will differ.

![Configure the Job worker and placement](images/ui/create-job-worker-configuration.png)

7. Review the YAML preview and click **Submit Job**

For a detailed walkthrough, see [RL Training Best Practices](user-guide/best-practices.md).

### 6. Create and Verify Cross-Cluster Networking

With two data plane clusters deployed, complete the UI flow by creating a Domain and verifying cross-cluster Pod communication
by creating a Domain and a multi-cluster Job.

#### 6.1 Create a Domain

1. Sign in to the Admin Console (`http://localhost:5173/admin`)
2. Navigate to **Domain Management** → **Create Domain**

![Open Domain Management and create a Domain](images/ui/domain-ui.png)

3. Enter a name and CIDR (e.g. `cross-cluster-net`, `10.200.0.0/24`)

#### 6.2 Create a Cross-Cluster Job

1. Open `http://localhost:5173` and sign in as `user`
2. Navigate to **Jobs** → **Create job**
3. Select **Custom job** as the job type
4. Add two roles:
   - **server**: Header role (the first role added), target cluster `rlark-agent-my-cluster-1`,
     image `localhost:5555/ray:quickstart`, run script:
     ```bash
     python -u -m http.server 8000 --bind 0.0.0.0
     ```
   - **client**: target cluster `rlark-agent-my-cluster-2`, image `localhost:5555/ray:quickstart`,
     run script: `sleep infinity`
5. In the **Common Config** step, select the Domain you created
6. Review and submit. On the job details page, confirm that Workers are running on the selected nodes.

![Verify running Workers and Pod details](images/ui/job-details-worker-and-pod.png)

#### 6.3 Verify Cross-Cluster Connectivity

The example uses the default tenant. Once both workloads are running, open the client Pod in `ns-default` and send a request to the server. For a business tenant, use `ns-<tenant-id>` on both data planes.

```bash
# Find the client pod
kubectl --kubeconfig ~/.rlark/quickstart/kind-kubeconfig-2 get pods -n ns-default

# Test connectivity from the client pod
kubectl --kubeconfig ~/.rlark/quickstart/kind-kubeconfig-2 exec -n ns-default \
  <client-pod-name> -c main -- \
  python -c "import urllib.request; print(urllib.request.urlopen('http://<server-pod-name>.rlark-domain:8000').status)"
```

Expected output: `200`

> **Kubernetes runtime constraints.** The Kubernetes runtime currently supports only the `rlinf.io/ray` workload. The Job
> controller always rewrites `workload.parameters` so that the main container runs `rlark-tools ray-launcher` as its primary
> process, so a `command` in the Pod template is replaced and the workload image must ship the Ray CLI, `bash` and `python`.
> Put the workload command in `workload.parameters.run.inline` (the UI "run script" field) instead; only the Ray head executes
> it, after its Ray cluster reaches `parameters.totalNodes` nodes.

See [Networking and Security](admin-guide/network-security.md) for details. Reusable manifests: [domain.yaml](examples/domain.yaml) and [cross-cluster-ping.yaml](examples/cross-cluster-ping.yaml).

### 7. Clean Up

```bash
# Stop control plane and UI
docker compose -f apps/rlark/docs/examples/docker-compose.yml down

# Kill the UI dev server (if running in background)
kill $(lsof -ti:5173) 2>/dev/null || true

# Delete kind clusters
kind delete cluster --name rlark-data-1
kind delete cluster --name rlark-data-2

# Remove local registry
docker rm -f local-registry

# Inspect the runtime directory and remove only unneeded Quick Start files.
```

---

## Cross-Cluster Networking

For cross-cluster network communication between data plane clusters:

### Agent Configuration

```yaml
spec:
  hostNetwork: true
  hostPID: true
  dnsPolicy: ClusterFirstWithHostNet
  containers:
  - args:
    - "--server-address=https://rlark-server:8443"
    - "--rlark-server-ssh-address=client@rlark-server:2222"
    - "--network-sidecar-image=<image>"
```

### Data Flow

```
Client Pod (cluster-2)                    Server Pod (cluster-1)
  ├── HTTP → Domain IP (10.200.0.x)        ├── Python HTTP server :8000
  ├── gVisor netstack intercepts           │
  ├── TUN device → NodeServer socket       │
  └── NodeServer → SSH tunnel → ──────────→ Proxy → localhost:8000
```

## Next Steps

- Read the [Platform User Guide](user-guide/index.md) for resource and Job operations
- Read the [Administrator Guide](admin-guide/index.md) for production deployment and operations
- Read [Core Concepts](concepts.md) for the resource model and naming conventions
- Read [Deployment Guide](deployment.md) for production deployment and real device onboarding
- Read [RL Training Best Practices](user-guide/best-practices.md) for an end-to-end walkthrough
