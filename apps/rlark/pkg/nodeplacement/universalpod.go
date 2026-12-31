package nodeplacement

import (
	"fmt"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// SelectDockerNode requires one eligible node in the target namespace. For
// preflight, mirror Job dispatch's lexicographically first namespace.
func SelectDockerNode(task, namespace string, eligible []api.Node) (string, error) {
	if namespace == "" {
		for i := range eligible {
			if namespace == "" || eligible[i].Namespace < namespace {
				namespace = eligible[i].Namespace
			}
		}
	}
	var name string
	count := 0
	for i := range eligible {
		if eligible[i].Namespace == namespace {
			name = eligible[i].Name
			count++
		}
	}
	if count == 0 {
		return "", fmt.Errorf("no eligible Docker node for task template %q in target namespace", task)
	}
	if count > 1 {
		return "", &JobPlacementError{Task: task, Reason: "ambiguousDockerNode", Matched: count}
	}
	return name, nil
}

// IsUniversalPod selects only the explicitly supported Docker contract. It does
// not turn all NodeOnly Clusters into workload-capable Clusters.
func IsUniversalPod(task *api.JobTaskTemplate) bool {
	return task.Runtime.Kind == "Docker" && task.Workload.Kind == "rlinf.io/universal-pod" && task.Workload.Version == "v1" && task.Workload.Carrier.Type == "rlinf.io/universal-pod" && task.Workload.Carrier.Version == "v1"
}

// UniversalPodEligible checks the current explicit node scope and execution
// opt-in. Management connectivity or backend discovery alone is insufficient.
func UniversalPodEligible(node *api.Node, cluster *api.Cluster, now time.Time) error {
	if node == nil || cluster == nil || node.UID == "" || cluster.UID == "" || node.Spec.Identity.ID == "" || node.Spec.Identity.Tenant == "" || tenant.IDOf(node) != node.Spec.Identity.Tenant || tenant.IDOf(cluster) != tenant.IDOf(node) || node.Namespace != cluster.Spec.AgentNamespace || node.Spec.Runtime.Type != api.AgentTypeDocker || cluster.Spec.EffectiveManagementMode() != api.ClusterManagementModeNodeOnly || !node.DeletionTimestamp.IsZero() || !cluster.DeletionTimestamp.IsZero() || cluster.Spec.Delisted || cluster.Spec.Cordoned || cluster.Spec.Draining || node.Spec.Unschedulable || len(node.Spec.Operations) != 0 {
		return fmt.Errorf("docker node scope rejects new placement")
	}
	owned := false
	for _, owner := range node.OwnerReferences {
		if owner.APIVersion == api.GroupVersion.String() && owner.Kind == "Cluster" && owner.Name == cluster.Name && owner.UID == cluster.UID {
			owned = true
		}
	}
	if !owned {
		return fmt.Errorf("docker node Cluster ownership is not proven")
	}
	s := node.Status.AgentService
	if s == nil || !s.ExecutionSupported || s.ExecutionReason != "UniversalPodDockerPreview" || s.SessionID == "" || s.SessionID != node.Status.NodeServiceSessionID || s.ReceivedAt.IsZero() || s.ReceivedAt.After(now) || now.Sub(s.ReceivedAt.Time) >= 60*time.Second {
		return fmt.Errorf("docker node execution is disabled or stale")
	}
	return nil
}
