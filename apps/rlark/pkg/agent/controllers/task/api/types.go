// Package api defines versioned Task workload, carrier, and environment
// parameter contracts.
package api

const (
	WorkloadTypeRay                  = "rlinf.io/ray"
	WorkloadVersionRayV1             = "v1"
	CarrierTypeKubernetesDeployment  = "rlinf.io/kubernetes-deployment"
	CarrierTypeKubernetesStatefulSet = "rlinf.io/kubernetes-statefulset"
	CarrierTypeKubernetesBatchJob    = "rlinf.io/kubernetes-batchjob"
	CarrierVersionKubernetesV1       = "v1"
	EnvironmentTypeSSH               = "rlinf.io/ssh"
	EnvironmentVersionSSHV1          = "v1"
	EnvironmentTypeNetwork           = "rlinf.io/network"
	EnvironmentVersionNetworkV1      = "v1"
	EnvironmentTypeTensorBoard       = "rlinf.io/tensorboard"
	EnvironmentVersionTensorBoardV1  = "v1"
	EnvironmentTypeSharedMemory      = "rlinf.io/shared-memory"
	EnvironmentVersionSharedMemoryV1 = "v1"
)

// RayRole 表示 Task 在 Ray 集群中的角色。
type RayRole string

const (
	RayRoleHead   RayRole = "head"
	RayRoleWorker RayRole = "worker"
)

// InlineScript 表示由兼容 shell 执行的用户脚本。
type InlineScript struct {
	Inline string `json:"inline"`
}

// RayExecutionParametersV1 是 rlinf.io/ray/v1 的参数合同。
type RayExecutionParametersV1 struct {
	Role          RayRole       `json:"role"`
	HeadTaskName  string        `json:"headTaskName,omitempty"`
	TotalNodes    int32         `json:"totalNodes,omitempty"`
	NodeRankStart int32         `json:"nodeRankStart,omitempty"`
	Prepare       *InlineScript `json:"prepare,omitempty"`
	Run           *InlineScript `json:"run,omitempty"`
}

// KubernetesReplicatedCarrierParametersV1 configures replicated Kubernetes
// carriers such as Deployment and StatefulSet.
type KubernetesReplicatedCarrierParametersV1 struct {
	Replicas *int32 `json:"replicas,omitempty"`
}

// KubernetesBatchJobCarrierParametersV1 configures Kubernetes batch jobs.
type KubernetesBatchJobCarrierParametersV1 struct {
	Completions             *int32 `json:"completions,omitempty"`
	Parallelism             *int32 `json:"parallelism,omitempty"`
	ActiveDeadlineSeconds   *int64 `json:"activeDeadlineSeconds,omitempty"`
	BackoffLimit            *int32 `json:"backoffLimit,omitempty"` // Defaults to 0 (no retries).
	CompletionMode          string `json:"completionMode,omitempty"`
	TTLSecondsAfterFinished *int32 `json:"ttlSecondsAfterFinished,omitempty"` // Defaults to 3600 seconds; zero permits immediate cleanup.
}

// SSHEnvironmentParametersV1 是 rlinf.io/ssh/v1 的参数合同。
// AuthorizedKeys contains public authentication material. It may be copied to
// the local execution snapshot, but not to portable Plans or remote transport.
// Port is non-sensitive and may pass through to the Plan-bound requirement.
type SSHEnvironmentParametersV1 struct {
	AuthorizedKeys []string `json:"authorizedKeys,omitempty"`
	Port           int32    `json:"port,omitempty"`
}

// NetworkEnvironmentParametersV1 configures the virtual network joined by a
// Task. Domain is network identity, not workload placement or Runtime identity.
type NetworkEnvironmentParametersV1 struct {
	Domain string `json:"domain"`
}

// TensorBoardEnvironmentParametersV1 是 rlinf.io/tensorboard/v1 的参数合同。
type TensorBoardEnvironmentParametersV1 struct {
	LogDir string `json:"logDir"`
}

// SharedMemoryEnvironmentParametersV1 是 rlinf.io/shared-memory/v1 的参数合同。
// Size 限制共享内存上限以避免耗尽节点资源。共享内存自动应用到 workload
// 的每个 regular 执行容器；runtime 自行决定挂载路径和实现机制
// （Kubernetes 使用 emptyDir+Memory，Docker 使用 --shm-size 等）。
type SharedMemoryEnvironmentParametersV1 struct {
	Size string `json:"size"`
}
