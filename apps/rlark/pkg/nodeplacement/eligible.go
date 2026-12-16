package nodeplacement

import (
	"slices"
	"strings"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ClusterAcceptsWorkloads is the common new-placement lifecycle gate.
func ClusterAcceptsWorkloads(cluster *v1alpha1.Cluster) bool {
	return cluster.Spec.EffectiveManagementMode() == v1alpha1.ClusterManagementModeClusterAgent && cluster.DeletionTimestamp.IsZero() && !cluster.Spec.Cordoned && !cluster.Spec.Draining && !cluster.Spec.Delisted && (cluster.Status.Phase == v1alpha1.ClusterOnline || cluster.Status.Phase == v1alpha1.ClusterDowngraded)
}

// Ready reads the controller-owned scheduling decision, not discovery labels.
func Ready(conditions []metav1.Condition) bool {
	for _, c := range conditions {
		if c.Type == v1alpha1.ConditionTypeSchedulable {
			return c.Status == metav1.ConditionTrue
		}
	}
	return false
}

// SupportsTask checks observed runtime, workload kind and extended device requests.
// Old Nodes without a capability snapshot keep the declared-runtime fallback.
func SupportsTask(node *v1alpha1.Node, task *v1alpha1.JobTaskTemplate) bool {
	c := node.Status.CapabilitySnapshot
	if c.Runtime.Type == "" && len(c.Runtime.WorkloadKinds) == 0 && len(c.Devices) == 0 {
		runtime := node.Spec.Runtime.Type
		if runtime == "" {
			//nolint:staticcheck // Preserve legacy runtime declarations.
			runtime = node.Spec.AgentType
		}
		return runtime == "" || runtime == v1alpha1.AgentType(task.Runtime.Kind)
	}
	if c.Runtime.Type != v1alpha1.AgentType(task.Runtime.Kind) || !slices.Contains(c.Runtime.WorkloadKinds, string(task.Workload.Kind)) {
		return false
	}
	if task.Workload.Template == nil {
		return true
	}
	requests := corev1.ResourceList{}
	spec := task.Workload.Template.Spec
	if spec.Resources != nil {
		requests = spec.Resources.Requests.DeepCopy()
	} else {
		for _, container := range spec.Containers {
			for key, q := range container.Resources.Requests {
				current := requests[key]
				current.Add(q)
				requests[key] = current
			}
		}
		init := corev1.ResourceList{}
		for _, container := range spec.InitContainers {
			for key, q := range container.Resources.Requests {
				current := init[key]
				if q.Cmp(current) > 0 {
					init[key] = q.DeepCopy()
				}
			}
		}
		for key, q := range init {
			current := requests[key]
			if q.Cmp(current) > 0 {
				requests[key] = q.DeepCopy()
			}
		}
	}
	for key, q := range spec.Overhead {
		current := requests[key]
		current.Add(q)
		requests[key] = current
	}
	for key, q := range requests {
		if !strings.Contains(string(key), "/") {
			continue
		}
		available := int64(0)
		for _, device := range c.Devices {
			if device.Category == string(key) {
				available = int64(device.Available)
				break
			}
		}
		if available < q.Value() {
			return false
		}
	}
	return true
}
