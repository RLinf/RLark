# API Examples

This page provides end-to-end RLark Gateway HTTP API examples, focused on the **Kubernetes runtime** (`spec.runtime.kind=Kubernetes`). For resource operations and schemas, see [API Reference](reference.md). The machine-readable contract is available as the [OpenAPI specification](swagger.yaml).

Authenticate first and use the returned `token` as `Authorization: Bearer <token>` for subsequent Gateway API requests. Tokens expire after 8 hours by default.

## Conventions

- The standalone Gateway listens on `http://localhost:8080` by default. An `rlarkadm` deployment exposes it internally on port `8090` and routes browser traffic through the UI service.
- CRD API root: `/api/v1/rlinf.io/v1alpha1`
- Namespaced resources such as `nodes` and `tasks` accept `namespace=<namespace>` in the query string. Without `namespace`, the Node list includes only Nodes in namespaces currently claimed by a Cluster's `spec.agentNamespace`; orphaned Nodes are excluded.
- Cluster-scoped resources such as `jobs` do not use a namespace query parameter.
- `spec.runtime.kind` is an open Runtime identifier. Kubernetes execution and the restricted Docker UniversalPod preview have distinct contracts; Raw and unknown values do not advertise support and must fail before external effects. See [runtime boundaries](reference.md#universalpod-control-plane-preview).
- `spec.role` is required. Built-in roles include `Actor`, `Rollout` and `Env`. Custom roles can use other names.
- `spec.workload.template` is an optional Kubernetes `corev1.PodTemplateSpec` in the general Task CRD contract. Each selected Workload Adapter and Runtime validates whether it is required and which fields it supports. The current built-in Ray-on-Kubernetes implementation requires the template and exactly one regular container named `main`; custom implementations are not bound by that implementation-specific rule.
- `spec.workload.kind` and `spec.workload.version` select the Adapter contract, while `spec.workload.parameters` carries arbitrary JSON validated by that Adapter. `spec.workload.carrier` independently selects the Runtime carrier by `type`, `version`, and arbitrary JSON `parameters`.
- `spec.environments` is an ordered list of independently typed capabilities. The same type and version may appear more than once with different parameters.

Set a base URL once for the examples:

```bash
export RLARK_GATEWAY=http://localhost:8080
```

## 1. Query and cordon Nodes

Nodes are registered and reported by Agents. Users normally list or inspect them and change only their schedulability.

```bash
# List Nodes in a namespace.
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/nodes?namespace=default"

# Get one Node.
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/nodes/gpu-node-01?namespace=default"

# Mark the Node unschedulable.
curl -X PATCH \
  "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/nodes/gpu-node-01?namespace=default" \
  -H "Content-Type: application/merge-patch+json" \
  -d '{"spec":{"unschedulable":true}}'
```

## 2. Create and inspect a Job

Users create Jobs with complete Task templates. The Gateway stores the submitted `metadata.name` as the display name and returns a generated resource ID in `metadata.name`. API clients must retain that returned ID for later requests. The Job controller creates the corresponding namespaced Task resources and the Agent creates the downstream workload.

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

echo "$JOB_ID" # jo-<16 hexadecimal characters>
```

The image, command, environment, resources, and volumes belong under `workload.template.spec.containers`; they are not top-level Task fields. Ray execution uses the `rlinf.io/ray/v1` parameter contract: `role` is `head` or `worker`, workers set `headTaskName`, and optional scripts use `prepare.inline` and `run.inline`.

### Access an unsupported device through HostNetwork

If embodied-runtime does not yet support a network device but the data-plane node can reach it directly, enable host networking explicitly in the Task PodTemplate:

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

This is a partial structure: retain the Job's registered workload and carrier declarations. This path does not provide embodied-runtime device discovery, resource isolation, controllers, CLIs, or SDK injection. The workload image is responsible for device drivers and lifecycle management. `hostNetwork` reduces network isolation and can cause port conflicts, so use it only on trusted data planes and dedicated device nodes. Do not enable `RLARK_ENABLE_UNSAFE_TASK_PRIVILEGES` for this purpose; that variable globally applies the legacy privileged/hostNetwork mode to multiple tasks.

For the native and compatibility paths, see the "Unsupported devices" section in the embodied-runtime documentation at `apps/embodied-runtime/docs/examples.md`.

```bash
# List Jobs by label.
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs?labelSelector=framework=ppo"

# Get the Job, including its status field.
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID"

# Stop the Job.
curl -X PATCH \
  "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID" \
  -H "Content-Type: application/merge-patch+json" \
  -d '{"spec":{"suspended":true}}'

# Delete the Job.
curl -X DELETE "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID"
```

A merge patch replaces arrays as a whole. When patching `tasks` or `jobTemplates`, send complete array elements, including required fields such as `role`, or use JSON Patch.

## 3. Inspect controller-managed Tasks

Tasks are created by the Job controller and should be treated as read-only by API clients.

```bash
# The rlinf.io/job label holds a digest of the Job name, so select by the Job UID
# instead. Read the UID from the Job itself.
JOB_UID=$(curl -s "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/ppo-cartpole?namespace=default" | jq -r .metadata.uid)

# List Tasks for a Job.
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/tasks?namespace=default&labelSelector=rlinf.io/job-uid=$JOB_UID"

# Get one Task, including its status field.
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/tasks/ppo-cartpole-actor-head?namespace=default"
```

The readable Job name of a Task is in its `rlinf.io/job-name` annotation; the
`rlinf.io/job` label value is a digest and must never be parsed back into a name.

## 4. Obtain a token for workload requests

Sign in with the tenant account for the Job examples (the built-in `user` in a single-tenant deployment). The response includes the account's `role`, the bearer `token`, and `expiresAt`. For cluster administration, sign in separately with the platform administrator account.

```bash
curl -X POST "$RLARK_GATEWAY/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d '{"username":"user","password":"your-password"}'
```

## 5. Other Gateway endpoints

```bash
# List connected clusters.
curl "$RLARK_GATEWAY/api/v1/clusters"

# Read Job logs.
curl "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID/logs"

# List historical Workers for the hour ending at the current time.
curl -H "Authorization: Bearer $RLARK_TOKEN" -H "X-RLark-Tenant: $RLARK_TENANT_ID" \
  "$RLARK_GATEWAY/api/v1/rlinf.io/v1alpha1/jobs/$JOB_ID/logs/label-values?label=pod"

# List your personal SSH keys in the selected tenant.
curl -H "Authorization: Bearer $RLARK_TOKEN" -H "X-RLark-Tenant: $RLARK_TENANT_ID" \
  "$RLARK_GATEWAY/api/v1/ssh-user-keys"
```

## 6. Storage operations

The parameters, response fields, validation rules, and error codes for these routes are defined in [API Reference](reference.md#storage).

```bash
# List RLark-managed StorageClass declarations, optionally filtered by configured target cluster IDs.
curl "$RLARK_GATEWAY/api/v1/storage/storageclass"
curl "$RLARK_GATEWAY/api/v1/storage/storageclass?clusters=cluster-a,cluster-b"

# List storage providers; submit the returned "value" as "provider".
curl "$RLARK_GATEWAY/api/v1/storage/storageclass/provider"

# Create a StorageClass declaration targeting two clusters.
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

# Update the target clusters and keep the stored credentials by omitting them.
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

# Delete the declaration; distributed resources are removed asynchronously.
curl -X DELETE "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd"
```

Browse and transfer bucket objects with the file routes. A directory prefix ends with `/`:

```bash
# List the bucket root, then one directory.
curl "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/list"
curl "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/list?prefix=logs/&maxKeys=100"

# Upload a file with multipart/form-data.
curl -X POST "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/upload" \
  -F "file=@./model-checkpoint.pt"

# Download an object to a local file.
curl -o model-checkpoint.pt \
  "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/object/model-checkpoint.pt"

# Delete an object under a prefix.
curl -X DELETE \
  "$RLARK_GATEWAY/api/v1/storage/storageclass/ceph-rbd/object/logs/training.log"
```

### Mount a managed StorageClass in a Task

A Task declares remote storage through a Kubernetes generic ephemeral volume. Use the `storageClassName` returned by the StorageClass list route:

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

Kubernetes creates a PVC for each Pod from `volumeClaimTemplate` and removes it with the Pod. The volume lifecycles RLark supports are described in [Attach Storage](../user-guide/storage.md).

## Inspect UniversalPod compilation

This Docker execution preview is for evaluation in a test environment by authorized management API writers. Point kubectl at the **RLark management plane**. With the tenant store enabled, direct Task creation through Gateway returns `403` for tenant members.

1. Confirm that the UniversalPod CRD is installed, controller-manager is running and a schedulable Docker node belongs to a NodeOnly cluster in the same tenant. Follow [node service setup](../admin-guide/node-service-access.md) to enable execution, check that the current session reports execution capability and preload `busybox:1.37` on the node.
2. Download the [Task manifest](../examples/universalpod-task.yaml). Set `metadata.namespace` to the cluster's `spec.agentNamespace`, `rlark.io/tenant-id` to the actual tenant ID and the template's `nodeName` to the target Node's `metadata.name`. Keep the two replicas and `restartPolicy: Never`.
3. Verify the context and check that the Task name is unused in the target namespace before creating the example.

```bash
kubectl config current-context
kubectl create -f universalpod-task.yaml
kubectl get -f universalpod-task.yaml -o yaml
ns=$(kubectl get -f universalpod-task.yaml -o jsonpath='{.metadata.namespace}')
kubectl -n "$ns" get universalpods.rlinf.io -o custom-columns='NAME:.metadata.name,TASK:.spec.task.name,PHASE:.status.observation.phase,REASON:.status.observation.reason'
```

Look for two groups belonging to `container-group-demo`, each with `main` and `helper`. Both commands exit after printing a line, so you may see `Succeeded` immediately. Check the reported phase to confirm execution. Group creation alone only confirms the desired state.

If the Task stays `Pending` without groups, check the tenant, node name and execution report. For existing groups, `LocalImageMissing` means you need to preload the requested image on the host. For `UnsupportedDockerTemplate`, simplify the template according to the [preview limits](reference.md#universalpod-control-plane-preview).

After verification, confirm the Task is still the one you created and run `kubectl delete -f universalpod-task.yaml`. Keep the node Agent online until both groups are gone. If the node disconnects, restore the original executor and wait for cleanup confirmation. Leave the finalizer in place.
