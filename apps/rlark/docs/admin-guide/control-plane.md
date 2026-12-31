# Production Control Plane

## Architecture

The production control plane consists of the following components:

| Component | Role | `rlarkadm` port |
|-----------|------|-----------------|
| kcp | Multi-cluster control plane (Kubernetes API server) | 6443 |
| PostgreSQL | Required persistent storage for the control plane | 5432 |
| rlark-server | Certificate management, Agent tunnels, SSH, health, and metrics | 8443 (HTTPS/WSS), 2222 (SSH), 8888 (internal HTTP) |
| rlark-gateway | REST API gateway for the console and CLI | 8090 |
| rlark-controller-manager | Job/Domain reconciliation | 8080 (metrics), 8081 (health) |
| rlark-ui | Web management console and `/api/` reverse proxy | 80 |

The standalone Gateway binary defaults to `:8080`; `rlarkadm` overrides it to `:8090`.

Tenant-enabled installs configure a dedicated database writer and reserved address ranges for automatic tenant networks. See [Default tenant networks](network-security.md#default-networks-for-business-tenants).

## Deployment Methods

### Docker Compose (Development/Testing)

```bash
docker compose -f apps/rlark/docs/examples/docker-compose.yml up -d
```

The Compose example runs Gateway with `--application-db-config` pointing at the mounted
`app-db-config.yaml` and with `--use-database-user-system`; the file is read before first startup and rejects
unknown fields. `KCP_IMAGE`, `POSTGRES_IMAGE`, and `APP_DB_CONFIG` override the kcp image, the PostgreSQL
image, and the host path of the Gateway application database config. See
[configuration reference](../reference/configuration.md#gateway-application-database) for the file contract.

The sample credentials are for local testing only. On a fresh volume, `init-db.sql` creates a dedicated reader. Existing volumes skip this script. Before startup, provision the role with CONNECT on the Gateway application database and USAGE on schema public. Point the [reader file](../reference/configuration.md) at that database and match the username to the granted role. For administrator-managed grants, wait for Gateway initialization and grant the reader SELECT only on `rlark_node_scheduling_v1`. Run `SELECT 1 FROM rlark_node_scheduling_v1 LIMIT 1` as the reader to verify access. An empty result is valid.

### Kubernetes

Start from the maintained example and use `rlarkadm`:

```bash
cp apps/rlark/docs/examples/deploy-control-plane.yaml deploy-control-plane.yaml
rlarkadm install -f deploy-control-plane.yaml
```

The configuration uses kebab-case YAML fields:

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: control
kubernetes:
  kubeconfig: ~/.kube/config
  gateway-image: ghcr.io/rlinf/rlark-gateway:v0.1.1
  controller-manager-image: ghcr.io/rlinf/rlark:v0.1.1
  server-image: ghcr.io/rlinf/rlark:v0.1.1
  kcp-image: kcp:v0.30.0
  postgresql-image: postgres:15
  ui-image: ghcr.io/rlinf/rlark-ui:v0.1.1
  storage:
    type: pvc
    storage-class: ""
    size: 10Gi
```

The control plane requires PostgreSQL. Replace all example credentials and select matching images that support the scheduling options.
For tenant node allocations, keep `node-allocation-db` in the example or set `nodeAllocationDB` in Helm.
See the [upgrade guide](upgrade.md#control-plane-storage-deployment-and-recovery) for setup and existing volumes.

See [Configuration Reference](../reference/configuration.md#rlarkadm-deploy-configuration) for all fields.

## Key Configuration

| Setting | Default | Description |
|---------|---------|-------------|
| Server `--https-port` | `8443` | Agent tunnels, proxying, and certificate operations |
| Server `--ssh-port` | `2222` | User and cross-cluster SSH |
| Server `--unsafe-http-port` | `8888` | Internal `/healthz`, `/readyz`, `/livez`, `/metrics`, and peer proxy HTTP |
| Server `--auto-sign-tls-ca-cert` | `false` | Generate missing TLS CA and server certificates; `rlarkadm` enables it |
| Server `--tls-domains` | `localhost` | DNS names in generated server certificates; `rlarkadm` supplies service DNS names |
| Gateway `--addr` | `:8080` | Standalone default; `rlarkadm` uses `:8090` |
| Controller Manager `--metrics-bind-address` | `:8080` | Metrics endpoint |
| Controller Manager `--health-probe-bind-address` | `:8081` | `/healthz` and `/readyz` |

## Security

- Replace example database credentials and keep secrets outside source control.
- Use certificates valid for every Server access name; use a trusted CA for production ingress.
- Expose UI port 80 and Server ports 8443/2222 only as required. Keep Gateway, kcp, metrics, and health ports internal.
- Restrict Gateway access with a trusted authenticated ingress or reverse proxy.
- Configure persistent storage, backups, and an upgrade procedure before onboarding production clusters.

## Post-Deployment Verification

`rlarkadm install` waits up to 180 seconds for each Kubernetes workload. There is no `rlarkadm health` subcommand. Verify the workloads and the actual health endpoints:

```bash
kubectl get deploy,statefulset,daemonset -n rlark-system
kubectl rollout status deployment/rlark-server -n rlark-system
kubectl rollout status deployment/rlark-controller-manager -n rlark-system

# Server health is on the internal HTTP port, not HTTPS 8443.
kubectl port-forward -n rlark-system svc/rlark-server 8888:8888
curl --fail http://localhost:8888/healthz
curl --fail http://localhost:8888/readyz

# Run in a second terminal for Controller Manager health.
kubectl port-forward -n rlark-system deployment/rlark-controller-manager 8081:8081
curl --fail http://localhost:8081/healthz
curl --fail http://localhost:8081/readyz

# Verify the UI and its /api/ proxy to Gateway.
kubectl port-forward -n rlark-system svc/rlark-ui 8080:80
curl --fail http://localhost:8080/
```

Gateway has no dedicated health route; use its Deployment readiness and logs.

For Controller Manager, `/readyz` fails until the informer caches have synced, so a Controller Manager that is live but not ready is warming its caches rather than broken. `/healthz` reports process liveness together with management API reachability: a background probe queries the management API `/version` every 15 seconds and the endpoint fails once the management API has stayed unreachable for longer than `--management-unreachable-grace-period` (default `5m`; `0` disables the check). The grace period absorbs management API restarts and leader-election churn, while a sustained outage fails the liveness probe and the kubelet restarts the container. Both `rlarkadm` and the Helm chart declare `/healthz` as the liveness probe and `/readyz` as the readiness probe on the Controller Manager Deployment.

The check makes a silent stall observable; it does not heal it. Controller Manager resolves the management API address from its kubeconfig once at startup and does not re-read the file while the process runs, and the kubeconfig is mounted from a ConfigMap with `subPath`, so the file inside the container keeps its content even after the ConfigMap is updated. A restarted container therefore reads the same stale address and fails liveness again, which surfaces as `Unhealthy` events, repeated restarts, and eventually `CrashLoopBackOff` instead of a process that stays up while reconciling nothing. Recovery stays operator-driven: redistribute the kubeconfig, then recreate the Pods so the new content is picked up.

```bash
kubectl rollout restart deployment/rlark-controller-manager -n rlark-system
```

!!! warning "kcp reissues its serving certificate on every restart"
    In `management-api: kcp` deployments, the kubeconfig distributed to control-plane components addresses the kcp Pod IP: the kcp self-signed serving certificate carries only `localhost` and the current Pod IP in its SANs, and the kubeconfig CA data is that serving certificate itself. With external etcd the kcp Pod keeps no persistent volume for `/.kcp`, so a replacement Pod changes both the address and the CA. After any kcp Pod replacement, redistribute the kubeconfig and restart rlark-server, rlark-gateway, and rlark-controller-manager. A component still holding the previous kubeconfig logs repeated `dial tcp <previous-pod-ip>:6443: i/o timeout` errors and stops reconciling, which leaves Jobs in their last recorded phase while the console and Agents continue to work.

Gateway stores newly changed and reset tenant passwords in the same format as imported local credentials. Users can change an existing local password after import.
