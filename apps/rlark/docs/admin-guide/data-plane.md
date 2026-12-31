# GPU Cluster Onboarding

## Overview

Onboarding a Kubernetes data plane requires a Cluster, an Agent certificate and a `DeployConfig` for `rlarkadm`. Cluster creation only declares an empty scope; it does not issue credentials or load deployment defaults. Credential issuance is an explicit action in Access management, separate from connection observation.

`rlarkadm` still installs separate cluster/node workloads with canonical `--agent-type=kubernetes`; node startup responsibility defaults to external. A manual Agent startup file is a different schema, not this DeployConfig. For local embedded composition and startup-only validation/diagnostics, see the [Agent guide](agent.md) and [configuration reference](../reference/configuration.md#agent-startup-file-and-validation). managed deployment and Docker/Raw execution remain unsupported.

## UI-Based Certificate Flow

### Step 1: Sign the Cluster Certificate

1. Sign in to the administrator console at `http://<host>:5173/admin`.
2. Open the cluster list in **Cluster Management**, then choose **Create Cluster**.
3. In the floating dialog, select **Cluster-wide access (Kubernetes)** and enter
   a cluster ID, for example `my-cluster-01`: 1–57 lowercase letters, digits or hyphens,
   starting and ending with a letter or digit.
4. Choose **Create cluster**, then open the created cluster. No credential is issued.
5. In **Access management**, choose **Add credential**, confirm the read-only cluster ID,
   then choose **Issue deployment text**. Save the masked YAML using its copy or reveal
   controls before closing. Deployment-default failures affect signing, not creation.

This value is the Agent's certificate identity, not a free-form display name. Both unified Agent and
NodeOnly creation validate it; the backend also rejects invalid IDs before signing. See the
[certificate API contract](../api/reference.md). If an existing credential contains an invalid ID,
choose a valid ID, issue new credentials and update the affected Agent configuration. Do not edit the
certificate or rely on automatic case conversion.

> **Screenshot note:** Screenshots are from an example environment. Resource names and data are illustrative; your environment will differ.

![Create Cluster](../images/ui/admin-create-cluster.jpg)

Issuance does not confirm connection. In an existing cluster's **Access management**
table, use **View material** on its saved Cluster Agent record to reopen deployment
YAML. Credential record and lifecycle limitations are described in
[node service access](node-service-access.md).

Administrators can set the generated YAML defaults under **System Configuration > Deployment**. These settings follow the `rlarkadm` `DeployConfig` structure. The configured control-plane and SSH addresses override generated values; TLS verification, kubeconfig, Agent image, shared RLark image, image pull policy, image pull Secrets, and containerd socket are also applied when present. Existing saved Cluster Agent records use the current defaults whenever their YAML is opened.

!!! warning "Protect the YAML"
    The displayed `agent-key` is a private key. Store the copied YAML securely and never reuse it for another cluster.

### Step 2: Complete the Deploy YAML

The UI output matches the `DeployConfig` accepted by `rlarkadm`:

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://<control-plane>:8443

cert:
  ca-cert: |
    -----BEGIN CERTIFICATE-----
    <CA certificate>
    -----END CERTIFICATE-----
  agent-cert: |
    -----BEGIN CERTIFICATE-----
    <Agent certificate>
    -----END CERTIFICATE-----
  agent-key: |
    -----BEGIN PRIVATE KEY-----
    <Agent private key>
    -----END PRIVATE KEY-----

kubernetes:
  kubeconfig: ~/.kube/config
  agent-image: ghcr.io/rlinf/rlark:v0.1.1
  image: ghcr.io/rlinf/rlark:v0.1.1
```

Replace `kubernetes.kubeconfig` with a kubeconfig that can deploy to the target cluster and set available Agent and RLark tools images. `kubernetes.image` supplies mandatory Task tools and optional network/SSH facilities; the Kubernetes cluster Agent rejects an empty/blank value at startup. Setting `kubernetes.agent-image` alone does not supply the tools image. See [Configuration Reference](../reference/configuration.md) for all accepted keys.

### Step 3: Install the Data Plane

Save the completed YAML as `deploy-data-plane.yaml`, then run it from a trusted administration host:

```bash
rlarkadm install -f deploy-data-plane.yaml
```

The UI does not generate this command or execute it for you.

### Step 4: Verify Registration

1. Return to **Cluster Management** → **Cluster List** or **Node Management**.
2. Wait for the Agent connection and node synchronization.
3. Confirm that the cluster appears online and expected Worker nodes are present.

![Verify Cluster Nodes](../images/ui/admin-clusters-nodes.jpg)

## CLI-Based Certificate Flow

For automation, sign an Agent certificate and use the maintained deployment example:

```bash
rlarkctl sign \
  --role=agent \
  --client-id=agent-my-cluster-1 \
  --output=/tmp/agent-certs

rlarkadm install -f apps/rlark/docs/examples/deploy-data-plane.yaml
```

Update the example's Server address, certificate values or paths, kubeconfig, and images before installation.

## Add Scheduling Metadata

Use the Node Management batch editor to set city, one or more cloud/edge/robot categories, GPU model, or device model. You can also pause or resume scheduling for selected nodes. These fields are stored on the control-plane Node CR and preserved when the Agent refreshes discovered Kubernetes state.

## Run a Smoke Test

Create a small Job from the platform console, choose the onboarded cluster for its Worker, use an available image, and submit it. Verify that the Worker reaches Running, logs are available, and WebTerminal opens if the image supplies a shell.

## Troubleshooting

| Symptom | Check |
|---------|-------|
| Worker WebTerminal reports that the Cluster Agent disconnected | Check the Cluster Agent Deployment and its tunnel to Server. The Cluster Agent service account needs `create` on `pods/exec` in the workload namespace. Reopen the terminal after the tunnel recovers. |
| Agent not connecting | Server address, CA/Agent certificate pair, outbound connectivity |
| Cluster shows offline | Agent deployment logs and certificate validity |
| Nodes not appearing | Agent mode, local RBAC, and node-controller logs |
| Job does not schedule | Selected cluster, node selectors, resource requests, image pull status |

## Registration Management

- Sign a separate Agent certificate for each data-plane cluster.
- Treat copied deploy YAML as a secret because it contains `agent-key`.
- Rotate certificates with `rlarkctl sign` and redeploy the affected Agent.
