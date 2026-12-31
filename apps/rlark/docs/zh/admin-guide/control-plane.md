# 生产级控制面部署

## 架构

生产控制面由以下组件组成：

| 组件 | 角色 | `rlarkadm` 部署端口 |
|------|------|---------------------|
| kcp | 多集群控制面（Kubernetes API Server） | 6443 |
| PostgreSQL | 控制面必需的持久化存储 | 5432 |
| rlark-server | 证书管理、Agent 隧道、SSH、健康检查和指标 | 8443（HTTPS/WSS）、2222（SSH）、8888（内部 HTTP） |
| rlark-gateway | 控制台和 CLI 的 REST API 网关 | 8090 |
| rlark-controller-manager | Job/Domain 调和 | 8080（指标）、8081（健康检查） |
| rlark-ui | Web 管理控制台和 `/api/` 反向代理 | 80 |

Gateway 独立二进制默认监听 `:8080`，`rlarkadm` 部署时会覆盖为 `:8090`。

启用租户默认网络时须配置专用数据库写账号并预留地址池。见[业务租户默认网络](network-security.md)。

## 部署方式

### Docker Compose（开发/测试）

```bash
docker compose -f apps/rlark/docs/examples/docker-compose.yml up -d
```

Compose 示例以 `--use-database-user-system` 启动 Gateway，并通过 `--application-db-config` 指向挂载进来的
`app-db-config.yaml`；该文件在首次启动前读取，且拒绝未知字段。`KCP_IMAGE`、`POSTGRES_IMAGE` 与
`APP_DB_CONFIG` 分别覆盖 kcp 镜像、PostgreSQL 镜像和 Gateway 应用数据库配置的宿主机路径。文件字段约定见
[配置参考](../reference/configuration.md)。

Compose 示例中的凭据仅供本地测试。全新数据卷会通过 `init-db.sql` 创建专用读账号。已有卷不会重放初始化脚本，请在启动前创建该账号，授予 Gateway 应用库的 CONNECT 和 public 模式的 USAGE 权限。确保[配置参考](../reference/configuration.md)中的读账号文件指向该库，用户名与授权角色一致。使用管理员授权时，等待 Gateway 初始化后仅授予该角色 `rlark_node_scheduling_v1` 的 SELECT 权限。用读账号执行 `SELECT 1 FROM rlark_node_scheduling_v1 LIMIT 1` 验证，即使返回零行也表示成功。

### Kubernetes

从仓库维护的示例开始修改，并使用 `rlarkadm` 部署：

```bash
cp apps/rlark/docs/examples/deploy-control-plane.yaml deploy-control-plane.yaml
rlarkadm install -f deploy-control-plane.yaml
```

配置文件使用 kebab-case YAML 字段：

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

控制面需要 PostgreSQL。部署前替换示例中的所有凭据，并使用支持节点调度参数的配套镜像。
为租户分配节点时，保留示例中的 `node-allocation-db`，使用 Helm 时设置 `nodeAllocationDB`。
启用步骤及已有数据卷的处理见[升级指南](upgrade.md)。

全部字段参见[配置项参考](../reference/configuration.md)。

## 关键配置

| 配置项 | 默认值 | 说明 |
|--------|--------|------|
| Server `--https-port` | `8443` | Agent 隧道、代理和证书操作 |
| Server `--ssh-port` | `2222` | 用户和跨集群 SSH |
| Server `--unsafe-http-port` | `8888` | 内部 `/healthz`、`/readyz`、`/livez`、`/metrics` 和 Peer 代理 HTTP |
| Server `--auto-sign-tls-ca-cert` | `false` | 缺少 TLS CA 和 Server 证书时生成；`rlarkadm` 会启用 |
| Server `--tls-domains` | `localhost` | 生成的 Server 证书中的 DNS 名称；`rlarkadm` 会传入 Service DNS 名称 |
| Gateway `--addr` | `:8080` | 独立二进制默认值；`rlarkadm` 使用 `:8090` |
| Controller Manager `--metrics-bind-address` | `:8080` | 指标端点 |
| Controller Manager `--health-probe-bind-address` | `:8081` | `/healthz` 和 `/readyz` |

## 安全加固

- 替换示例数据库凭据，不要把密钥写入源码仓库。
- 确保证书覆盖所有 Server 访问名称；生产入口使用可信 CA。
- 只按需开放 UI 80 和 Server 8443/2222 端口；Gateway、kcp、指标和健康检查端口保持内部可见。
- 通过可信且带认证的入口或反向代理限制 Gateway 访问。
- 接入生产集群前配置持久化存储、备份和升级流程。

## 部署后验证

`rlarkadm install` 会为每个 Kubernetes 工作负载等待最多 180 秒。当前没有 `rlarkadm health` 子命令，请检查工作负载和实际健康端点：

```bash
kubectl get deploy,statefulset,daemonset -n rlark-system
kubectl rollout status deployment/rlark-server -n rlark-system
kubectl rollout status deployment/rlark-controller-manager -n rlark-system

# Server 健康检查位于内部 HTTP 端口，而不是 HTTPS 8443。
kubectl port-forward -n rlark-system svc/rlark-server 8888:8888
curl --fail http://localhost:8888/healthz
curl --fail http://localhost:8888/readyz

# 在另一个终端中检查 Controller Manager。
kubectl port-forward -n rlark-system deployment/rlark-controller-manager 8081:8081
curl --fail http://localhost:8081/healthz
curl --fail http://localhost:8081/readyz

# 验证 UI 及其到 Gateway 的 /api/ 代理。
kubectl port-forward -n rlark-system svc/rlark-ui 8080:80
curl --fail http://localhost:8080/
```

Gateway 没有专用健康路由，请通过 Deployment 就绪状态和日志检查。

Controller Manager 的 `/readyz` 在 informer 缓存同步完成前会失败，因此「存活但未就绪」表示正在预热缓存，而不是出现故障。`/healthz` 同时反映进程存活和管理面连通性：后台探测每 15 秒访问一次管理面的 `/version`，当管理面持续不可达的时间超过 `--management-unreachable-grace-period`（默认 `5m`，`0` 表示关闭该检查）时该端点失败。宽限期用于容忍管理面重启和选主抖动；持续故障会让存活探针失败，由 kubelet 重启容器。`rlarkadm` 和 Helm Chart 都会在 Controller Manager Deployment 上声明 `/healthz` 存活探针与 `/readyz` 就绪探针。

该检查只把静默停摆变成可观测信号，并不负责自动恢复。Controller Manager 只在启动时从 kubeconfig 解析一次管理面地址，进程运行期间不会重新读取该文件；而 kubeconfig 以 ConfigMap 的 `subPath` 形式挂载，即使 ConfigMap 被更新，容器内文件内容也不会变化。因此重启后的容器仍会读到同一个陈旧地址并再次探测失败，表现为 `Unhealthy` 事件、反复重启，最终进入 `CrashLoopBackOff`，而不是进程始终存活却什么都不调和。恢复仍需人工介入：重新分发 kubeconfig，然后重建 Pod 以加载新内容。

```bash
kubectl rollout restart deployment/rlark-controller-manager -n rlark-system
```

!!! warning "kcp 每次重启都会重新签发服务端证书"
    在 `management-api: kcp` 部署中，分发给控制面组件的 kubeconfig 指向 kcp Pod IP：kcp 自签服务端证书的 SAN 只包含 `localhost` 和当前 Pod IP，而 kubeconfig 中的 CA 数据就是该服务端证书本身。使用外部 etcd 时，kcp Pod 的 `/.kcp` 没有持久卷，因此新 Pod 会同时更换地址和 CA。kcp Pod 被替换后，需要重新分发 kubeconfig，并重启 rlark-server、rlark-gateway 和 rlark-controller-manager。仍持有旧 kubeconfig 的组件会反复输出 `dial tcp <旧 Pod IP>:6443: i/o timeout` 并停止调和，此时控制台和 Agent 仍可正常工作，但 Job 会停留在最后记录的阶段。

Gateway 对租户改密、重置和导入的本地凭据使用相同的写入格式。导入的本地账号可以使用已有密码完成改密。
