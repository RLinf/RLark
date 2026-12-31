# API 调用示例

本页提供 RLark Gateway HTTP API 的端到端调用示例，重点围绕 **Kubernetes 运行时**（`spec.runtime.kind=Kubernetes`）展开。资源操作和字段定义请查看 [API 参考](reference.md)，机器可读的接口契约请查看 [OpenAPI 规范](../../api/swagger.yaml)。

请先登录，并在后续 Gateway API 请求中以 `Authorization: Bearer <token>` 携带响应中的 `token`。token 默认 8 小时过期。

## 约定

- 独立运行的 Gateway 默认监听 `http://localhost:8080`。通过 `rlarkadm` 部署时，Gateway 在集群内部暴露于 `8090` 端口，浏览器流量经由 UI 服务路由。
- CRD API 根路径：`/api/v1/rlinf.io/v1alpha1`。
- `nodes`、`tasks` 等命名空间级资源可在查询字符串中指定 `namespace=<namespace>`。未指定 `namespace` 时，Node 列表只包含当前被某个 Cluster 的 `spec.agentNamespace` 认领的命名空间中的 Node；孤儿 Node 会被排除。
- `jobs` 等集群级资源不使用命名空间查询参数。
- `spec.runtime.kind` 是开放的 Runtime 标识；Kubernetes 执行和受限 Docker UniversalPod preview 具有不同合同。Raw 和未知值不表示支持，必须在外部副作用前拒绝。参见[运行时边界](reference.md)。
- `spec.role` 为必填字段。内置角色包括 `Actor`、`Rollout` 和 `Env`，自定义角色可使用其他名称。
- 在通用 Task CRD 合同中，`spec.workload.template` 是可选的 Kubernetes `corev1.PodTemplateSpec`。所选 Workload Adapter 与 Runtime 负责校验它是否必需以及支持哪些字段。当前内置 Ray-on-Kubernetes 实现要求提供该模板，并且其中必须且只能有一个名为 `main` 的普通容器；自定义实现不受这一实现级规则约束。
- `spec.workload.kind` 与 `spec.workload.version` 选择 Adapter 合同，`spec.workload.parameters` 携带由该 Adapter 校验的任意 JSON。`spec.workload.carrier` 通过 `type`、`version` 和任意 JSON `parameters` 独立选择 Runtime carrier。
- `spec.environments` 是可独立扩展的有序能力列表；同一类型和版本可使用不同参数重复出现。

为后续示例统一设置基础 URL：

```bash
export RLARK_GATEWAY=http://localhost:8080
```

## 1. 查询节点并设置不可调度

Node 由 Agent 注册和上报。用户通常只需列出或查看节点，以及更改其可调度状态。

```bash
# 列出命名空间中的 Node。
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/nodes?namespace=default"

# 获取单个 Node。
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/nodes/gpu-node-01?namespace=default"

# 将 Node 标记为不可调度。
curl -X PATCH \
  "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/nodes/gpu-node-01?namespace=default" \
  -H "Content-Type: application/merge-patch+json" \
  -d '{"spec":{"unschedulable":true}}'
```

## 2. 创建和查看 Job

用户通过完整的 Task 模板创建 Job。Gateway 会将请求中的 `metadata.name` 保存为展示名，并在响应的 `metadata.name` 中返回系统生成的资源 ID；API 客户端必须保存该 ID，后续通过它访问任务。Job 控制器创建对应的命名空间级 Task 资源，Agent 随后创建下层 workload。

```bash
JOB_ID="$(curl -fsS -X POST "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs" \
  -H "Content-Type: application/json" \
  -d '{
    "apiVersion": "rlinf.io/v1alpha1",
    "kind": "Job",
    "metadata": {
      "name": "ppo-cartpole",
      "labels": {"framework": "ppo"}
    },
    "spec": {
      "tasks": [
        {
          "name": "actor-head",
          "head": true,
          "role": "Actor",
          "placement": {
            "nodeSelector": {"rlark.io/cluster-id": "cluster-a"}
          },
          "runtime": {"kind": "Kubernetes"},
          "workload": {
            "kind": "Deployment",
            "replicas": 1,
            "template": {
              "metadata": {"labels": {"app": "ppo-cartpole"}},
              "spec": {
                "containers": [
                  {
                    "name": "trainer",
                    "image": "registry.example.com/rl/ppo:v1",
                    "command": ["python", "main.py"],
                    "args": ["--role=head"],
                    "resources": {
                      "limits": {"nvidia.com/gpu": "1"}
                    }
                  }
                ]
              }
            },
            "execution": {
              "type": "rlinf.io/ray",
              "version": "v1alpha1",
              "parameters": {"role": "head"}
            }
          }
        }
      ]
    }
  }' | jq -r '.metadata.name')"

echo "$JOB_ID" # jo-<16 位十六进制字符>
```

镜像、命令、环境变量、资源和卷应放在 `workload.template.spec.containers` 下，而不是作为 Task 的顶层字段。Ray execution 使用 `rlinf.io/ray/v1` 参数合同：`role` 取 `head` 或 `worker`，worker 设置 `headTaskName`，可选脚本使用 `prepare.inline` 和 `run.inline`。

### 通过 HostNetwork 访问未适配设备

如果 embodied-runtime 尚未适配某个网络设备，但设备能从数据面节点直接访问，可以在 Task 的 PodTemplate 中显式启用宿主机网络：

```json
{
  "placement": {"nodeSelector": {"kubernetes.io/hostname": "worker-1"}},
  "runtime": {"kind": "Kubernetes"},
  "workload": {
    "kind": "Deployment",
    "replicas": 1,
    "template": {
      "metadata": {"labels": {"app": "vendor-device-client"}},
      "spec": {
        "hostNetwork": true,
        "dnsPolicy": "ClusterFirstWithHostNet",
        "containers": [
          {
            "name": "app",
            "image": "registry.example.com/vendor/device-sdk:latest",
            "command": ["sh", "-c"],
            "args": ["./device-client --address 192.168.10.20"]
          }
        ]
      }
    }
  }
}
```

这是局部结构，Job 中已注册的 workload 与 carrier 声明仍需保留。这种方式不会提供 embodied-runtime 的设备发现、资源隔离、controller、CLI 或 SDK 注入，设备驱动和生命周期管理由业务镜像负责。`hostNetwork` 会降低网络隔离并可能造成端口冲突，只应在可信数据面和专用设备节点使用。不要为此开启 `RLARK_ENABLE_UNSAFE_TASK_PRIVILEGES`；该变量会对多个任务全局启用旧版 privileged/hostNetwork 模式。

完整的原生接入与兼容方案，请参阅 embodied-runtime 文档 `apps/embodied-runtime/docs/examples.zh-CN.md` 中的“未适配设备”章节。

```bash
# 按标签列出 Job。
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs?labelSelector=framework=ppo"

# 获取 Job，包括其 status 字段。
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID"

# 停止 Job。
curl -X PATCH \
  "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID" \
  -H "Content-Type: application/merge-patch+json" \
  -d '{"spec":{"suspended":true}}'

# 删除 Job。
curl -X DELETE "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID"
```

Merge Patch 会整体替换数组。修补 `tasks` 或 `jobTemplates` 时，应发送包含 `role` 等必填字段的完整数组元素，或者改用 JSON Patch。

## 3. 查看控制器管理的 Task

Task 由 Job 控制器创建，API 客户端应将其视为只读资源。

```bash
# rlinf.io/job 标签保存的是 Job name 的摘要，因此改用 Job UID 查询。
# 先从 Job 本身读取 UID。
JOB_UID=$(curl -s "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/ppo-cartpole?namespace=default" | jq -r .metadata.uid)

# 列出某个 Job 的 Task。
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/tasks?namespace=default&labelSelector=rlinf.io/job-uid=$JOB_UID"

# 获取单个 Task，包括其 status 字段。
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/tasks/ppo-cartpole-actor-head?namespace=default"
```

Task 所属 Job 的可读 name 在 `rlinf.io/job-name` 注解中；`rlinf.io/job` 标签值
是摘要，不得反解析还原成 name。

## 4. 获取工作负载请求使用的令牌

运行 Job 示例时使用租户账号登录（单租户部署可使用内置 `user`）。成功响应包含账号的 `role`、Bearer 令牌 `token` 和过期时间 `expiresAt`。执行集群管理操作时，另用平台管理员账号登录。

```bash
curl -X POST "$RLARK_GATEWAY/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"username":"user","password":"your-password"}'
```

## 5. 其他 Gateway 端点

```bash
# 列出已连接的集群。
curl "$RLARK_GATEWAY/api/v1/clusters"

# 读取 Job 日志。
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID/logs"

# 列出最近一小时内有历史日志的 Worker。
curl -H "Authorization: Bearer $RLARK_TOKEN" -H "X-RLark-Tenant: $RLARK_TENANT_ID" \
  "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID/logs/label-values?label=pod"

# 列出本人在所选租户中的个人 SSH 公钥。
curl -H "Authorization: Bearer $RLARK_TOKEN" -H "X-RLark-Tenant: $RLARK_TENANT_ID" \
  "$RLARK_GATEWAY/api/v1/ssh-user-keys"
```

## 6. 存储操作

这些路由的参数、响应字段、校验规则和错误码定义在 [API 参考](reference.md)中。

```bash
# 列出 RLark 管理的 StorageClass 声明；可按已配置的目标集群 ID 过滤。
curl "$RLARK_GATEWAY/api/v1/storage/storageclass"
curl "$RLARK_GATEWAY/api/v1/storage/storageclass?clusters=cluster-a,cluster-b"

# 列出存储提供商；将返回的 "value" 作为 "provider" 提交。
curl "$RLARK_GATEWAY/api/v1/storage/storageclass/provider"

# 创建以两个集群为目标的 StorageClass 声明。
curl -X POST "$RLARK_GATEWAY/api/v1/storage/storageclass" \
  -H "Content-Type: application/json" \
  -d '{
    "name": "ceph-rbd",
    "description": "Checkpoint bucket",
    "clusters": ["cluster-a", "cluster-b"],
    "provider": "AWS",
    "endpoint": "https://s3.us-east-1.amazonaws.com",
    "region": "us-east-1",
    "bucket": "rl-checkpoints",
    "path_style": false,
    "access_key_id": "AKIAEXAMPLE",
    "access_key_secret": "your-secret"
  }'

# 更新目标集群，并通过省略凭据字段保留已存储的凭据。
curl -X PUT "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd" \
  -H "Content-Type: application/json" \
  -d '{
    "description": "Checkpoint bucket",
    "clusters": ["cluster-a"],
    "provider": "AWS",
    "endpoint": "https://s3.us-east-1.amazonaws.com",
    "region": "us-east-1",
    "bucket": "rl-checkpoints",
    "path_style": false
  }'

# 删除声明；已分发的资源会被异步清理。
curl -X DELETE "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd"
```

使用文件路由浏览和传输存储桶对象，目录前缀以 `/` 结尾：

```bash
# 先列出存储桶根目录，再列出某个目录。
curl "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/list"
curl "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/list?prefix=logs/&maxKeys=100"

# 以 multipart/form-data 上传文件。
curl -X POST "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/upload" \
  -F "file=@./model-checkpoint.pt"

# 将对象下载到本地文件。
curl -o model-checkpoint.pt \
  "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/object/model-checkpoint.pt"

# 删除某个前缀下的对象。
curl -X DELETE \
  "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/object/logs/training.log"
```

### 在 Task 中挂载已管理的 StorageClass

Task 通过 Kubernetes 通用临时卷声明远程存储，`storageClassName` 使用 StorageClass 列表接口返回的值：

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
                storageClassName: sc-0123456789abcdef
                resources:
                  requests:
                    storage: 10Gi
```

Kubernetes 根据 `volumeClaimTemplate` 为每个 Pod 创建 PVC，并随 Pod 删除。RLark 支持的卷生命周期见[挂载存储](../user-guide/storage.md)。

## 查看 UniversalPod 编译结果

此 Docker 执行预览供有管理 API 写权限的人员在测试环境评估。下列命令使用指向 **RLark 管理面**的 kubectl 上下文。启用租户存储时，普通成员通过 Gateway 直接创建 Task 会返回 `403`。

1. 确认已安装 UniversalPod CRD、controller-manager 正在运行，且同租户的分散节点集群中有一台可调度的 Docker 节点。按[节点服务接入指南](../admin-guide/node-service-access.md)启用执行，确认当前会话已上报执行能力，并在该节点预加载 `busybox:1.37`。
2. 下载 [Task 清单](../../examples/universalpod-task.yaml)。将 `metadata.namespace` 改为该集群的 `spec.agentNamespace`，将 `rlark.io/tenant-id` 改为实际租户 ID，将模板的 `nodeName` 改为目标 Node 的 `metadata.name`。保留示例中的两个副本和 `restartPolicy: Never`。
3. 核对上下文，确认目标命名空间中没有同名 Task，再创建示例。

```bash
kubectl config current-context
kubectl create -f universalpod-task.yaml
kubectl get -f universalpod-task.yaml -o yaml
ns=$(kubectl get -f universalpod-task.yaml -o jsonpath='{.metadata.namespace}')
kubectl -n "$ns" get universalpods.rlinf.io -o custom-columns='NAME:.metadata.name,TASK:.spec.task.name,PHASE:.status.observation.phase,REASON:.status.observation.reason'
```

查找属于 `container-group-demo` 的两个容器组，每组包含 `main` 和 `helper`。示例命令输出后立即退出，因此可能直接看到 `Succeeded`。创建了容器组后仍需查看节点上报的状态，才能确认执行结果。

若 Task 停在 `Pending` 且没有容器组，先核对租户、节点名称和执行能力上报。若已有容器组，`LocalImageMissing` 表示需要在目标主机预加载对应镜像，`UnsupportedDockerTemplate` 表示需要按[预览限制](reference.md)精简模板。

验证后，确认仍为本次创建的 Task，执行 `kubectl delete -f universalpod-task.yaml`。保持节点 Agent 在线，直到两个容器组清理完成。节点断连时请恢复原执行器，等待清理确认，不要手动移除 finalizer。
