# Configuration Reference

## Database Configuration

Core PostgreSQL connection configuration is loaded via `--db-config` by Server and Controller Manager.
Gateway uses core HTTPS services; its legacy nonempty `--db-config` selects core archive access without reading the file.

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `host` | string | `localhost` | PostgreSQL host |
| `port` | int | `5432` | PostgreSQL port |
| `database` | string | `rlark` | Database name |
| `user` | string | `rlark` | Database user |
| `password` | string | `rlark` | Database password |
| `sslMode` | string | `disable` | `disable`, `require`, `verify-ca`, or `verify-full`; use TLS for remote services |
| `maxOpenConns` | int | `25` | Maximum open connections |
| `maxIdleConns` | int | `5` | Maximum idle connections |
| `connMaxLifetime` | duration | `30m` | Connection maximum lifetime |
| `connMaxIdleTime` | duration | `5m` | Connection maximum idle time |
| `debug` | bool | `false` | Enable query logging |

!!! note "Connection pooling"
    Adjust `maxOpenConns` and `maxIdleConns` based on actual load. Increase for high-concurrency scenarios.

**Example:**

```yaml
host: postgresql
port: 5432
database: rlark
user: rlark
password: CHANGE_ME
maxOpenConns: 25
maxIdleConns: 5
connMaxLifetime: 30m
connMaxIdleTime: 5m
debug: false
```

## Gateway application database

Gateway's `--application-db-config` selects PostgreSQL for system settings and default login accounts.
Standalone compatibility mode permits an empty path and Secret-backed application data. Formal deployments require
this configuration, independent of the core database, and enable core archive/security services.

The application file accepts the database fields above and `sslMode` (`disable`, `require`, `verify-ca`, or
`verify-full`, default `disable`). It rejects unknown fields, invalid port/pool values, and empty host, database,
user, or password. `debug` is accepted but application queries are not logged. Defaults match the legacy file;
use an explicit Gateway-only database/account, replace the password, and choose TLS for remote connections.

```yaml
host: postgresql
port: 5432
database: rlark_gateway
user: rlark_gateway
password: CHANGE_ME
sslMode: require
```

Migration accounts own schema/table creation; serving accounts need application read/write privileges, not DDL.
See [storage deployment and migration](../admin-guide/upgrade.md#control-plane-storage-deployment-and-recovery).

## Managed control-plane storage

`rlarkadm` control-plane install/upgrade and the control-plane Helm chart require PostgreSQL. Automated control-plane
storage deployment supports Kubernetes only; Docker/Raw installers reject control-plane configurations because their
storage bootstrap lifecycle is incomplete. Manually supervised binaries retain explicit initialization commands and
development compatibility modes; these do not constitute an automated formal deployment.

| DeployConfig field | Helm value | Contract |
| --- | --- | --- |
| `db` | `db` | Core runtime connection; preserve an existing core database name/location |
| `gateway-db` | `gatewayDB` | Gateway runtime connection; a different database and user from core |
| `db-migration` | `dbMigration` | Core schema owner connection to exactly the same host/port/database/TLS mode as `db` |
| `gateway-db-migration` | `gatewayDBMigration` | Gateway schema owner connection to the Gateway database |
| `postgresql.enabled` | `postgresql.enabled` | Explicitly deploy an installer-owned PostgreSQL instance; false/absent means external PostgreSQL |
| `postgresql.user`, `postgresql.password` | Same | Bootstrap credentials, distinct from all application accounts; required only for installer-owned PostgreSQL |

Each connection requires `host`, `port`, `database`, `user`, and `password`. DeployConfig uses `ssl-mode`; the generated
connection files and Helm values use `sslMode`. Empty mode means `disable`. Database/user names use lowercase SQL
identifiers of at most 63 characters; passwords cannot contain NUL or line breaks. All four application usernames
must be distinct. Core/Gateway may share a PostgreSQL instance, but not a database. Migration users must not be shared
with serving processes. External PostgreSQL is provisioned by its administrator, including object ownership and grants.

Installer-owned PostgreSQL uses host `postgresql`, port `5432`, one replica, and defaults to a 30Gi PVC when no storage
override applies. It does not configure replication or PostgreSQL TLS. Explicit `emptyDir` is ephemeral and is not a
durable deployment. Bootstrap SQL runs only for a fresh data directory: changing Secrets or configuration does not
rotate existing database passwords, rename databases, transfer ownership, or migrate a populated volume.

Kubernetes credentials use separate `rlark-core-db`, `rlark-gateway-db`, `rlark-core-db-migration`, and
`rlark-gateway-db-migration` Secrets. Server and Gateway mount only their own runtime and initialization credentials;
Controller Manager mounts only core runtime credentials. Owner connections are closed after startup initialization.
Bootstrap credentials are available to PostgreSQL, not application containers. Kubernetes
RBAC/encryption-at-rest and restricted operator access remain necessary; a Secret is not an authorization redesign.

Server, Controller Manager, and Gateway use `--storage-managed` in generated deployments, which requires PostgreSQL.
Server and Gateway initialize their own storage before serving; Controller Manager verifies core migration state. Gateway also
requires `--core-security` and `--core-archive`. `/readyz` checks the configured database with a two-second timeout;
database failure makes readiness unavailable without changing liveness or selecting a Secret fallback.

Server uses `--db-migration-config=<owner-file>` at startup to initialize core tables. Existing public-key tables are
used unchanged; only missing tables are created and populated from legacy SSH data. Gateway uses `--application-db-migration-config=<owner-file>` to initialize application tables and
import legacy settings and fixed-account password hashes only when its settings table is missing. Existing tables skip legacy reads, including empty tables; absent legacy data produces fresh
initial state. Gateway creates random initial credentials in `rlark-ui-auth` when it is absent. Read errors and conflicts
fail startup and can be retried, rather than being treated as empty data. Existing core databases remain in use; there
is no database-copy step or application initialization marker. Without
owner connection flags, standalone startup uses its configured database account for initialization.

Gateway uses only `rlark_gateway_settings`: `key` (text primary key), `value` (JSONB) and `revision` (bigint,
default 1). Each concrete setting has a dotted key, for example `ssh.jumpHost`; arrays, null and empty objects
remain JSON values. Nonempty objects are split recursively. Literal dots and empty field names are rejected.
Only the fixed `admin`/`user` identities are supported; their password hashes are settings named
`auth.admin.passwordHash` and `auth.user.passwordHash`. The `auth` namespace is not exposed or writable through
ordinary system configuration APIs. Missing or invalid password hashes fail startup/login; existing tables are
not repaired by reading legacy Secrets. There is no user table or user-management capability.

## rlark-server

Control plane server. Manages TLS/SSH certificates, agent registration, and the Gateway API.

| Flag | Type | Default | Description |
| ------ | ------ | --------- | ------------- |
| `--https-port` | int | `8443` | HTTPS listen port |
| `--ssh-port` | int | `2222` | SSH listen port |
| `--ssh-max-pending-targets` | int | `64` | Positive per-SSH-connection limit for pending upstream opens and, separately, additional waiters; established channels excluded |
| `--ssh-admission-wait-timeout` | duration | `5s` | Positive maximum wait for an SSH open slot, within the shared 30-second open context budget; a full wait queue rejects immediately |
| `--unsafe-http-port` | int | `8888` | Internal HTTP for `/healthz`, `/readyz`, `/livez`, `/metrics`, and peer proxying |
| `--auto-sign-tls-ca-cert` | bool | `false` | Auto-sign TLS CA certificate if not present |
| `--tls-domains` | strings | `["localhost"]` | TLS certificate domain list |
| `--db-config` | string | `""` | Database configuration file path |
| `--storage-managed` | bool | `false` | Require core PostgreSQL |
| `--db-migration-config` | string | empty | Core owner connection used and closed during startup initialization |
| `--peer-service` | string | `""` | Cluster peer service DNS name |
| `--peers` | strings | `[]` | Cluster peer server addresses |
| `--kubeconfig` | string | `$KUBECONFIG` | kubeconfig file path |
| `--master` | string | `""` | Kubernetes API server address |
| `--in-cluster` | bool | `false` | Use in-cluster Kubernetes config |
| `--kube-namespace` | string | `""` | Kubernetes namespace |
| `--kube-qps` | float32 | `5000` | Kubernetes client QPS |
| `--kube-burst` | int | `8000` | Kubernetes client burst |
| `--kube-timeout` | duration | `0` | Kubernetes client request timeout |

!!! tip "`--unsafe-http-port`"
    Agents use this port for certificate signing. In production, only expose to internal networks.

**Example:**

```bash
rlark-server \
  --https-port=8443 \
  --ssh-port=2222 \
  --auto-sign-tls-ca-cert \
  --tls-domains=localhost,rlark.example.com \
  --db-config=/etc/rlark/db-config.yaml
```

## rlark-gateway

API gateway. Handles all REST API requests including cluster management, job management, and storage operations.

| Flag | Type | Default | Description |
| ------ | ------ | --------- | ------------- |
| `--addr` | string | `:8080` | API gateway bind address; `rlarkadm` overrides it to `:8090` |
| `--db-config` | string | `""` | Legacy archive marker; nonempty selects core services, file is not read |
| `--application-db-config` | string | `""` | Gateway-only PostgreSQL connection; standalone compatibility startup imports legacy Secrets |
| `--storage-managed` | bool | `false` | Require application PostgreSQL and core services |
| `--application-db-migration-config` | string | empty | Gateway owner connection used and closed during startup initialization |
| `--core-security` | bool | `false` | Forward SSH key APIs to Server; requires core database and completed legacy key import |
| `--core-archive` | bool | `false` | Use core snapshot query and synchronous Job restore; requires Server PostgreSQL |
| `--server-address` | string | `https://rlark-server.rlark-system.svc:8443` | RLark server address for certificate signing |
| `--kubeconfig` | string | `$KUBECONFIG` | kubeconfig file path |
| `--master` | string | `""` | Kubernetes API server address |
| `--in-cluster` | bool | `false` | Use in-cluster Kubernetes config |
| `--kube-namespace` | string | `""` | Kubernetes namespace |
| `--kube-qps` | float32 | `5000` | Kubernetes client QPS |
| `--kube-burst` | int | `8000` | Kubernetes client burst |
| `--kube-timeout` | duration | `0` | Kubernetes client request timeout |

**Example:**

```bash
rlark-gateway \
  --addr=:8080 \
  --core-archive=true \
  --server-address=https://rlark-server:8443
```

## rlark-controller-manager

Controller manager. Reconciles Jobs and Domain resources.

| Flag | Type | Default | Description |
| ------ | ------ | --------- | ------------- |
| `--server-address` | string | `https://rlark-server.rlark-system.svc:8443` | RLark server address |
| `--db-config` | string | `""` | Database configuration file path |
| `--storage-managed` | bool | `false` | Require migrated PostgreSQL and reject Secret persistence; no startup DDL |
| `--leader-election` | bool | `true` | Enable leader election for HA |
| `--leader-election-key` | string | `rlark-controller-manager` | Leader election lock key (`name` or `namespace/name`) |
| `--leader-election-id` | string | `""` | Reserved participant identity; controller-runtime currently generates its own identity |
| `--metrics-bind-address` | string | `:8080` | Metrics endpoint bind address |
| `--health-probe-bind-address` | string | `:8081` | Health probe endpoint bind address |
| `--management-unreachable-grace-period` | duration | `5m` | How long the management API may stay unreachable before `/healthz` fails and the kubelet restarts the container; the kubeconfig is mounted with `subPath`, so a restarted container still reads the same address and endpoint or CA changes require updating the configuration and recreating the Pod. `0` disables the check and negative values are invalid |
| `--job-controller-workers` | int | `8` | Maximum concurrent Job reconciles |
| `--task-controller-workers` | int | `8` | Maximum concurrent Task reconciles |
| `--workflow-controller-workers` | int | `8` | Maximum concurrent Workflow reconciles |
| `--node-controller-workers` | int | `8` | Maximum concurrent Node reconciles |
| `--domain-controller-workers` | int | `8` | Maximum concurrent Domain reconciles |
| `--job-sync-controller-workers` | int | `8` | Maximum concurrent Job database sync reconciles |
| `--task-sync-controller-workers` | int | `8` | Maximum concurrent Task database sync reconciles |
| `--workflow-sync-controller-workers` | int | `8` | Maximum concurrent Workflow database sync reconciles |
| `--node-sync-controller-workers` | int | `8` | Maximum concurrent Node database sync reconciles |
| `--orphan-sweep-interval` | duration | `10m` | Base period between orphan sweeps over DomainPeers and Tasks whose parent is gone; intervals carry 80–120% jitter and the value must be positive |
| `--orphan-sweep-page-size` | int | `200` | Maximum number of children an orphan sweep lists per page; must be positive |
| `--orphan-stale-ttl` | duration | `15m` | How long a child stays marked as orphaned before the sweeper deletes it; must be positive |
| `--task-freshness-resync-interval` | duration | `2m` | Base period for the fallback scan that re-enqueues Pending Tasks so a lost Node watch event cannot keep aggregated `pullProgress`/`events` stale; intervals use 80–120% jitter, `0` disables the scan, and negative values are invalid |
| `--task-freshness-resync-page-size` | int | `200` | Maximum number of Tasks listed per page during a Task freshness resync scan |
| `--kubeconfig` | string | `$KUBECONFIG` | kubeconfig file path |
| `--master` | string | `""` | Kubernetes API server address |
| `--in-cluster` | bool | `false` | Use in-cluster Kubernetes config |
| `--kube-namespace` | string | `""` | Kubernetes namespace |
| `--kube-qps` | float32 | `5000` | Kubernetes client QPS |
| `--kube-burst` | int | `8000` | Kubernetes client burst |
| `--kube-timeout` | duration | `0` | Kubernetes client request timeout |

!!! note "Single-instance deployment"
    Set `--leader-election=false` for single-instance deployments to avoid unnecessary election overhead.

!!! note "Task freshness is event-driven"
    The Task controller aggregates `pullProgress` and `events` from the Nodes a Pending Task observes. Its fast path is a Node watch that wakes only the Pending Tasks whose reported progress or events actually changed; the controller never requeues itself on a fixed interval. The freshness resync is the only mechanism that bounds staleness when a watch event is lost, and it runs on the elected leader only. Each round pages through every Task, so no Task is skipped however large the population grows; when the controller falls behind, the scan waits for it instead of dropping work, so a round can take longer than `--task-freshness-resync-interval` and the next round simply starts later. Setting `--task-freshness-resync-interval=0` leaves aggregated status dependent on watch delivery alone and is intended for troubleshooting, not production.

**Example:**

```bash
rlark-controller-manager \
  --server-address=https://rlark-server:8443 \
  --db-config=/etc/rlark/db-config.yaml \
  --leader-election=false \
  --metrics-bind-address=:8080 \
  --health-probe-bind-address=:8081
```

## rlark-agent

Data plane agent. Deployed on each cluster or node. Manages node registration, Task execution, and cross-cluster networking.

| Flag | Type | Default | Description |
| ------ | ------ | --------- | ------------- |
| `--server-address` | string | `https://localhost:8443` | RLark server address |
| `--server-hostname` | string | `""` | Expected server TLS hostname |
| `--client-cert` | string | `""` | Client TLS certificate path |
| `--client-key` | string | `""` | Client TLS private key path |
| `--ca-cert` | string | `""` | CA certificate path |
| `--insecure-skip-tls-verify` | bool | `false` | Skip TLS certificate verification |
| `--agent-type` | string | `kubernetes` | Startup runtime: kubernetes/docker/raw; case-insensitive legacy input accepted; Docker/Raw have a development-stage node-only service path, not workload execution |
| `--node-state-dir` | string | `/var/lib/rlark/agent` | Docker/Raw private persistent labels directory (0700); Linux service processes only |
| `--docker-endpoint` | string | `""` | Optional Docker-only local `unix:///path` endpoint for bounded read-only version probes; no execution capability implied |
| `--mode` | string | `cluster` | Agent role: cluster or node |
| `--node-startup` | string | `external` | Cluster-only node responsibility: external or embedded; managed unsupported |
| `--embedded-node-metrics-bind-address` | string | `:8082` | Cluster+embedded only; node health/metrics/pprof, separate port from cluster metrics; `0` disables |
| `--config` | string | `""` | Startup-only v1 YAML file; explicit CLI overrides file |
| `--tensorboard-image` | string | `rlinf/tensorboard:2.15.1-rc1` | Cluster-only trusted image; legacy environment default supported |
| `--sidecar-containers` | string | `auto` | Cluster-only selection of how declared sidecars are realized (`auto`/`enabled`/`disabled`); see [Agent sidecar containers mode](#agent-sidecar-containers-mode) |
| `--leader-election` | bool | `false` | Legacy accepted option; not wired to current Agent managers (does not enforce leadership) |
| `--leader-election-key` | string | `default/rlark-agent` | Leader election key (namespace/name) |
| `--leader-election-id` | string | `$HOSTNAME` / `$POD_NAME` / `node` | Leader election participant identity; use a unique value per participant |
| `--metrics-bind-address` | string | `:8081` | Metrics endpoint bind address |
| `--task-pull-controller-workers` | int | `8` | Maximum concurrent Task pull reconciles |
| `--task-runtime-resync-period` | duration | `15m` | Base period for cluster-mode shared Task Runtime repair scans; intervals use 80–120% jitter, `0` disables scans, and negative values are invalid; node-only mode accepts the shared flag but does not run the scanner |
| `--addon-pull-controller-workers` | int | `8` | Maximum concurrent Addon pull reconciles |
| `--task-runtime-push-controller-workers` | int | `8` | Maximum concurrent root/instance hint reconciles per registered workload root; see [Agent guide](../admin-guide/agent.md) for RBAC preflight and flag migration |
| `--node-push-controller-workers` | int | `8` | Maximum concurrent Node push reconciles |
| `--pod-push-controller-workers` | int | `8` | Maximum concurrent Pod push reconciles |
| `--pod-orphan-sweep-interval` | duration | `5m` | Interval between management Pod orphan sweeps, including legacy Pod CRs whose local Pod no longer exists |
| `--pod-orphan-sweep-page-size` | int | `200` | Management Pods processed per orphan sweep page |
| `--pod-stale-ttl` | duration | `15m` | Time a missing local Pod is retained as `Unknown`/stale before its management Pod is deleted |
| `--rlark-server-ssh-address` | string | `""` | RLark server SSH address (user@host:port) |
| `--rlark-server-ssh-host-key` | string | `""` | RLark server SSH host key |
| `--ssh-max-connections-per-domain` | int | `4` | Upper bound for physical SSH connections per Domain; the pool adds transports as per-connection channel load grows |
| `--image` | string | `""` | RLark tools/network/SSH image; Kubernetes cluster Task assembly requires a non-empty value before preflight (no implicit default) |
| `--enable-same-cluster-direct` | bool | `true` | Enable same-cluster direct Pod access |
| `--enable-cross-cluster-direct` | bool | `true` | Not implemented. The flag is accepted but ignored; cross-cluster traffic always uses the SSH relay |
| `--kubelet-dir` | string | `""` | Kubelet directory for pod UID discovery |
| `--image-pull-enabled` | bool | `true` | Enable image pre-pull |
| `--containerd-socket` | string | `/run/containerd/containerd.sock` | Containerd socket path |
| `--containerd-namespace` | string | `k8s.io` | Containerd namespace |
| `--node-name` | string | `$NODE_NAME` | Local node name |
| `--nodeserver-unix-socket` | string | `/var/run/rlark/nodeserver.sock` | NodeServer Unix socket path |
| `--kubeconfig` | string | `$KUBECONFIG` | kubeconfig file path |
| `--master` | string | `""` | Kubernetes API server address |
| `--in-cluster` | bool | `false` | Use in-cluster Kubernetes config |
| `--kube-namespace` | string | `""` | Kubernetes namespace |
| `--kube-qps` | float32 | `5000` | Kubernetes client QPS |
| `--kube-burst` | int | `8000` | Kubernetes client burst |
| `--kube-timeout` | duration | `0` | Kubernetes client request timeout |

The Pod orphan sweep is a fallback for missed local delete events. It deletes only agent-scoped mirrors whose local Pod UID or verified management Task UID is no longer current. Legacy mirrors are adopted only when the UID-named mirror, live local Pod annotations, management namespace, Task UID, and available domain all agree; ambiguous legacy objects remain untouched and require manual cleanup. A delayed delete intentionally preserves a same-name replacement, so stale mirrors may remain until the next sweep interval.

The SSH pool starts with one transport per active Domain and expands in the background when a transport carries sustained channel load, up to `--ssh-max-connections-per-domain`. Requests continue on existing transports while expansion is in progress, and idle transports are reclaimed automatically.

!!! tip "`--mode` values"
    - `cluster`: Cluster-level agent only, manages cluster-wide resources
    - `node`: NodeServer, networking, image pre-pull and events; no node-local Task assignment controller
    - To compose local node services with cluster controllers use `--mode=cluster --node-startup=embedded`. External is the default and does not discover or deploy other agents. The legacy combined-role value is rejected without an alias.

**Example:**

```bash
rlark-agent \
  --mode=cluster --node-startup=embedded \
  --server-address=https://rlark-server:8443 \
  --client-cert=/etc/rlark/agent-cert.pem \
  --client-key=/etc/rlark/agent-key.pem \
  --ca-cert=/etc/rlark/ca-cert.pem \
  --image=ghcr.io/rlinf/rlark:v0.1.1 \
  --node-name=worker-01
```

### Agent sidecar containers mode

`--sidecar-containers` selects how the cluster Agent realizes the sidecars it declares for Kubernetes Tasks. It is a desired-behavior switch, not a report of what the data plane actually supports. An empty value is equivalent to `auto`.

| Value | Resolution | Resulting form |
| --- | --- | --- |
| `auto` (default) | Reads the data-plane API Server version once | `>= 1.29` keeps restartable init containers; a lower version lowers every declared sidecar into an ordinary container. A version that cannot be read or parsed fails startup instead of guessing |
| `enabled` | No version read | Always restartable init containers |
| `disabled` | No version read | Always the lowered form |

`auto` infers the expected behavior from the version at which the `SidecarContainers` feature gate is enabled by default; it does not verify that the gate is actually in effect. A v1.29 or later cluster that disables the gate on the API Server, or whose kubelet or nodes do not honor `Container.restartPolicy`, can still ignore the declared restart policy. Pin `disabled` on such clusters.

The mode is resolved once while the cluster Agent assembles its runtime and is then frozen, so changing the value requires an Agent restart. The `auto` version read follows the startup context and is additionally bounded by a 15-second probe timeout; a context that is already cancelled fails without issuing a request. `enabled` and `disabled` never contact the API Server.

The option is cluster-only: an explicit value is rejected in node mode. `rlarkadm` exposes the same setting as `kubernetes.sidecar-containers` in DeployConfig and renders it as the cluster Agent argument. The deprecated `KUBERNETES_SUPPORT_SIDECAR_FEATURE` environment variable is honored only while the resolved mode is `auto`, where exactly `false` forces the lowered form; migrate to `--sidecar-containers=disabled`.

For the operational consequences of each choice and the recovery procedure, see the [Agent guide](../admin-guide/agent.md). For how the resolved capability is applied during Task lowering, see the [Kubernetes Task Runtime documentation](https://github.com/RLinf/RLark/blob/main/apps/rlark/pkg/agent/controllers/task/runtime/kubernetes/README.md).

### Agent startup file and validation

This is a separate contract from `rlarkadm` DeployConfig. One YAML document with `version: v1` and an `options` map accepts the Agent flags above (excluding CLI diagnostics/help/version), with keys written without `--`. Unknown fields/options, duplicate keys, aliases, nulls, collections and wrong scalar types are rejected. String and duration options must be YAML strings; booleans and numeric options must have their native YAML types. Explicit `false` and `0` are not absence.

```yaml
version: v1
options:
  mode: cluster
  agent-type: kubernetes
  node-startup: external
  server-address: https://rlark-server:8443
  client-cert: certs/agent.pem
  client-key: certs/agent-key.pem
  ca-cert: certs/ca.pem
  kubeconfig: kubeconfig
  image: ghcr.io/rlinf/rlark:v0.1.1
  sidecar-containers: disabled
  task-runtime-resync-period: 0s
```

Run `rlark-agent check-config --config agent.yaml` to validate locally, or `rlark-agent print-config --config agent.yaml` to validate and print redacted effective options and sources. Both subcommands accept the same configuration flags as normal startup, before or after the subcommand; neither connects or starts workers. The old diagnostic flags are not accepted. File paths resolve relative to the config directory; CLI/environment paths resolve against startup working directory. No shell/environment interpolation or file reload is performed: changing configuration requires restart. `managed` deployment, file watching and shared rollout desired state are not supported by this loader.

Priority is explicit CLI > file > the following compatibility environment defaults > built-in defaults. Diagnostics identify these layers but redact arbitrary strings (including paths, identity and SSH key material); only validated role/runtime enums and typed numeric/boolean/duration values are displayed. The output is not a reusable configuration file.

| Environment | Option | Applicability / preserved interpretation |
| --- | --- | --- |
| `KUBECONFIG` | `kubeconfig` | Local Kubernetes API; empty keeps client-go in-cluster fallback |
| `NODE_NAME` | `node-name` | Node/embedded local Kubernetes node name |
| `HOSTNAME`, then `POD_NAME` | `leader-election-id` | Cluster participant identity; otherwise `node` |
| `RLARK_TENSORBOARD_IMAGE` | `tensorboard-image` | Cluster; trimmed non-empty value, otherwise built-in image |
| `KUBERNETES_SUPPORT_SIDECAR_FEATURE` | `sidecar-containers` | Deprecated. Cluster; honored only while the resolved mode is `auto`, where exactly `false` forces the lowered form; every other value leaves the automatic version comparison untouched |

Explicit new cluster-only options are rejected in node mode, including `node-startup: external`; an explicit embedded metrics address additionally requires embedded. Historical shared flags remain accepted where unused (for example Task resync in node mode and image pre-pull in external cluster mode); this does not enable their services. Kubernetes cluster requires trusted tools and TensorBoard images. Node/embedded requires `node-name`, a socket and positive drain timeout, positive SSH connection limit, and containerd configuration when pre-pull is enabled. `in-cluster` cannot coexist with kubeconfig/master; Kubernetes QPS/burst must be finite positive values and timeout non-negative. Bind addresses must be host:numeric-port or `0`; embedded listeners require separate nonzero ports. Certificates and an HTTPS Server endpoint are required; omitted CA retains existing system-root trust behavior, and insecure TLS remains an explicit unsafe opt-in.

Local diagnostics do not prove credential validity, authorization, backend identity or API availability. Normal startup still builds clients and performs the existing bounded Task assembly permission/metadata preflight before starting managers. Management scope derives from the certificate namespace; node name is not proof of identity or authorization. Lower-case startup type maps explicitly to the existing `Kubernetes` API/Provider/claimant kind; persistent selectors are unchanged.

Normal startup checks local dependencies before starting a supervised bootstrap tunnel. Its successful handshake confirms Server registration before management API preflight runs; permission propagation is retried within a deadline, never skipped. Local checks, registration waiting, management checks and initial node informer sync each have a 30-second deadline. Every selected role must be built before business workers start. Failures close/join the bootstrap tunnel without rolling back registered objects; restore access/configuration and restart. See the [Agent guide](../admin-guide/agent.md). Local diagnostic subcommands never connect, register or perform these API checks.

## rlark-network-sidecar

Network sidecar. Runs alongside each Task Pod to provide cross-cluster Pod-to-Pod networking via TUN device and gVisor netstack.

| Flag | Type | Default | Description |
| ------ | ------ | --------- | ------------- |
| `--sidecar-unix-socket` | string | `/var/run/rlark/nodeserver.sock` | NodeServer Unix socket path |
| `--sidecar-tun-name` | string | `gnet0` | TUN device name |
| `--sidecar-tun-mtu` | int | `1500` | TUN device MTU |
| `--sidecar-proxy-listen` | string | `:5700` | Proxy TCP listen address |
| `--sidecar-metrics-listen` | string | `:5790` | Metrics and pprof HTTP listen address; set to an empty value to disable |
| `--sidecar-hosts-sync-enabled` | bool | `true` | Enable hosts file synchronization |
| `--sidecar-hosts-sync-interval` | duration | `30s` | Fallback polling interval for NodeServers without the hosts watch API |
| `--sidecar-hosts-file` | string | `/etc/hosts` | Hosts file path |

New sidecars use the NodeServer `/watch_hosts` long-poll endpoint to receive host changes within approximately one second. If the endpoint is unavailable, they automatically fall back to the configured polling interval, preserving compatibility with older NodeServers.

**Example:**

```bash
rlark-network-sidecar \
  --sidecar-unix-socket=/var/run/rlark/nodeserver.sock \
  --sidecar-tun-name=gnet0 \
  --sidecar-tun-mtu=1500
```

## rlark-tools sshd

The `sshd` subcommand provides SSH access to running Task Pods. The agent always injects the `rlark-tools` binary at `/rlark-tools/rlark-tools`; workloads that need SSH start it with `rlark-tools sshd`.

| Flag | Type | Default | Description |
| ------ | ------ | --------- | ------------- |
| `--port` | string | `22` | SSH listen port |
| `--shell` | string | `""` | Shell binary path (default: /bin/bash) |
| `--authorized-key-file` | string list | `/var/run/rlark/ssh/authorized_key` | Authorized-key files reopened for every authentication attempt; repeat the flag or provide a comma-separated list |

The Kubernetes workload Environment Handler mounts a Task-incarnation Secret at the default path. The mount is a directory projection without `subPath`, allowing kubelet to publish Secret updates. Empty files contribute no keys; public-key authentication is disabled when every configured source is empty. Every explicitly configured file must remain readable—if any read fails, that authentication attempt fails closed rather than silently using a subset. Updates are eventually consistent with kubelet Secret projection and are not guaranteed to revoke access instantaneously. `RLARK_SSH_PUBLIC_KEY` and the user's `~/.ssh/authorized_keys` are not fallback sources; use repeated `--authorized-key-file` flags when starting `rlark-tools sshd` outside the built-in workload path.

```bash
rlark-tools sshd \
  --authorized-key-file=/var/run/rlark/ssh/authorized_key \
  --authorized-key-file=/etc/rlark/admin_authorized_keys
```

## Cluster management mode

Agent role (`--mode=cluster|node`) and runtime (`--agent-type`) do not select Cluster
management topology. The resource field contract is in the
[CRD reference](crd.md); enrollment and explicit configuration are in
[node service access](../admin-guide/node-service-access.md).

## Agent Task Execution Environment Variables

| Variable | Default | Description |
| ---------- | --------- | ------------- |
| `RLARK_TENSORBOARD_IMAGE` | `rlinf/tensorboard:2.15.1-rc1` | Trusted TensorBoard image, resolved once at Agent startup and injected into Task assembly. Empty/blank values use the default; non-empty values are trimmed. The environment variable remains a transitional operator configuration interface. |
| `KUBERNETES_SUPPORT_SIDECAR_FEATURE` | unset | Deprecated override for `--sidecar-containers`, read only when the mode is `auto`. Exactly `false` lowers restartable init sidecars into regular containers and logs a deprecation warning; every other value keeps the automatic API Server version comparison. Use `--sidecar-containers=disabled` instead. |
| `RLARK_ENABLE_UNSAFE_TASK_PRIVILEGES` | `false` | Set to exactly `true` to enable the legacy unsafe Task mode. |

The unsafe Task mode grants privileged access during Workload compilation to the containers and init containers already declared in the Task Pod template. It also enables host networking for tasks other than Ray heads. Containers added later by Environment binding are not covered by this legacy privilege override; each trusted Environment Handler declares its own required security context. In particular, the cross-domain network sidecar remains privileged with `NET_ADMIN` through its trusted Network profile, while RLark Tools and TensorBoard retain their own declared permissions. Enable this mode only in trusted clusters.

## Storage Provider Configuration

Object storage backend configuration used by the gateway.

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `accessKeyId` | string | `""` | Access key ID |
| `secretAccessKey` | string | `""` | Secret access key |
| `bucket` | string | `""` | Bucket name |
| `endpoint` | string | `http://localhost:9000` | Storage endpoint |
| `region` | string | `us-east-1` | Region |
| `usePathStyle` | bool | `false` | Use path-style addressing |
| `provider` | string | `""` | Storage provider name |

!!! tip "MinIO vs AWS S3"
    Set `usePathStyle: true` for MinIO. Leave `false` for AWS S3.

## rlarkadm Deploy Configuration

The YAML file passed to `rlarkadm install -f`. See [CLI Reference](cli.md#rlarkadm) for usage.

### Top-level Fields

These names are the exact YAML keys accepted by `rlarkadm`.

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `apiVersion` | string | — | API version (required); maintained examples use `rlark.io/v1alpha1` |
| `kind` | string | — | Must be `DeployConfig` |
| `plane` | string | — | Required: `control` or `data` |
| `control-plane-address` | string | `""` | Server HTTPS/WSS address; required for the data plane |
| `server-address` | string | `https://rlark-server.<namespace>.svc:8443` | Address Gateway and Controller Manager use to reach the Server; defaults to the Server Service in the deployment namespace |
| `db` | DBConfig | unset | Database configuration; enables PostgreSQL components in `rlarkadm` deployments |
| `kubernetes` | KubernetesEnv | unset | Kubernetes deployment environment |
| `docker` | DockerEnv | unset | Docker deployment environment |
| `raw` | RawEnv | unset | Raw deployment environment |
| `cert` | CertConfig | unset | Certificate configuration; required for the data plane |
| `insecure-skip-tls-verify` | bool | `false` | Skip Server TLS verification |

!!! warning "Runtime support"
    The configuration schema retains `kubernetes`, `docker`, and `raw`, but the current supported workload path is Kubernetes only. Do not use Docker or Raw for current deployments; they are not recommended or supported workload paths. For a Kubernetes data plane, also provide `control-plane-address` and `cert`.

### DBConfig

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `host` | string | `postgresql` | PostgreSQL host |
| `port` | int | `5432` | PostgreSQL port |
| `database` | string | `rlark` | Database name |
| `user` | string | `rlark` | Database user |
| `password` | string | `rlark` | Database password |

### KubernetesEnv

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `management-api` | string | `kcp` | Management API mode: `kcp` deploys kcp/optional etcd; `kubernetes` stores RLark resources in the target cluster and deploys neither kcp nor etcd |
| `kubeconfig` | string | `""` | kubeconfig file path; an empty value uses the normal client-go loading rules |
| `gateway-image` | string | `""` | Gateway image |
| `controller-manager-image` | string | `""` | Controller Manager image |
| `server-image` | string | `""` | Server image |
| `agent-image` | string | `""` | Agent image |
| `image` | string | `""` | Shared RLark image fallback; on the data plane also enables network sidecar and SSH support |
| `kcp-image` | string | `""` | kcp image |
| `etcd-image` | string | `""` | Built-in etcd image; built-in etcd is enabled only when set and no external address is configured |
| `postgresql-image` | string | `""` | PostgreSQL image; PostgreSQL is enabled only when the top-level `db` block is set |
| `ui-image` | string | `""` | UI image |
| `image-pull-secrets` | string list | empty | Names of existing image pull Secrets in the `rlark-system` namespace, applied to all component Pods |
| `replicas` | int | `0` (resolved to `1`) | Default component replicas |
| `storage` | StorageConfig | unset | Default storage configuration |
| `kcp` | ComponentConfig | unset | kcp component config. kcp is currently limited to one replica. Without `etcd`, it uses a StatefulSet and supports persistent storage; with deployed or external etcd, it uses a Deployment |
| `etcd` | EtcdConfig | unset | etcd component config. An empty `address` deploys etcd; a non-empty value selects external etcd |
| `postgresql` | ComponentConfig | unset | PostgreSQL component config |
| `containerd-socket` | string | `/run/containerd/containerd.sock` | Node Agent containerd socket path |
| `sidecar-containers` | string | `""` (resolved to `auto`) | Cluster Agent sidecar form: `auto`, `enabled` or `disabled`; see [Agent sidecar containers mode](#agent-sidecar-containers-mode) |

!!! tip "Image priority"
    A component-specific image such as `gateway-image` takes priority over `image`.

### DockerEnv

!!! warning "Not currently supported"
    These fields remain in the schema for compatibility, but Docker is not a supported workload path and is not recommended for deployment.

| Field | Type | Description |
| ------- | ------ | ------------- |
| `gateway-image` | string | Gateway image |
| `controller-manager-image` | string | Controller Manager image |
| `server-image` | string | Server image |
| `agent-image` | string | Agent image |
| `image` | string | Shared RLark image fallback |
| `kcp-image` | string | kcp image |
| `etcd-image` | string | etcd image |
| `postgresql-image` | string | PostgreSQL image |
| `ui-image` | string | UI image |

### RawEnv

!!! warning "Not currently supported"
    These fields remain in the schema for compatibility, but Raw is not a supported workload path and is not recommended for deployment. Use Kubernetes.

| Field | Type | Description |
| ------- | ------ | ------------- |
| `gateway-artifact` | string | Gateway binary path |
| `controller-manager-artifact` | string | Controller Manager binary path |
| `server-artifact` | string | Server binary path |
| `agent-artifact` | string | Agent binary path |
| `network-sidecar-artifact` | string | Network sidecar binary path |
| `kcp-artifact` | string | kcp binary path |
| `etcd-artifact` | string | etcd binary path |
| `postgresql-artifact` | string | PostgreSQL binary path |

### CertConfig

Required for data plane deployment.

| Field | Type | Description |
| ------- | ------ | ------------- |
| `ca-cert` | string | Inline CA PEM or an existing file path |
| `agent-cert` | string | Inline Agent certificate PEM or an existing file path |
| `agent-key` | string | Inline Agent private key PEM or an existing file path |

### StorageConfig

| Field | Type | Default | Description |
| ------- | ------ | --------- | ------------- |
| `type` | string | | Storage type: emptyDir, hostPath, pvc |
| `host-path` | string | `""` | Host path for hostPath type |
| `storage-class` | string | `""` | StorageClass for PVC type; empty uses the cluster default |
| `size` | string | `""` | Storage size |
| `node-selector` | map | empty | Node selector for the workload |

### ComponentConfig

| Field | Type | Description |
| ------- | ------ | ------------- |
| `replicas` | int | Number of replicas |
| `storage` | StorageConfig | Storage configuration |

### EtcdConfig

| Field | Type | Description |
| ------- | ------ | ------------- |
| `address` | string | etcd address |
| `replicas` | int | Number of replicas |
| `storage` | StorageConfig | Storage configuration |

**Example (control plane):**

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: control
kubernetes:
  gateway-image: ghcr.io/rlinf/rlark-gateway:v0.1.1
  controller-manager-image: ghcr.io/rlinf/rlark:v0.1.1
  server-image: ghcr.io/rlinf/rlark:v0.1.1
  kcp-image: kcp:v0.30.0
  postgresql-image: postgres:15
  ui-image: ghcr.io/rlinf/rlark-ui:v0.1.1
  replicas: 1
db:
  host: postgresql
  port: 5432
  database: rlark
  user: rlark
  password: CHANGE_ME
```

**Example (data plane):**

```yaml
apiVersion: rlark.io/v1alpha1
kind: DeployConfig
plane: data
control-plane-address: https://rlark.example.com:8443
cert:
  ca-cert: /path/to/ca-cert.pem
  agent-cert: /path/to/agent-cert.pem
  agent-key: /path/to/agent-key.pem
kubernetes:
  kubeconfig: ~/.kube/config
  agent-image: ghcr.io/rlinf/rlark:v0.1.1
  image: ghcr.io/rlinf/rlark:v0.1.1
```
