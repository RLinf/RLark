package nodeplacement

import (
	"fmt"
	"maps"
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

type capabilityMessage struct{ ZH, EN string }

func (m *capabilityMessage) appendf(zh, en string, args ...any) {
	if m.ZH != "" {
		m.ZH += "；"
		m.EN += "; "
	}
	m.ZH += fmt.Sprintf(zh, args...)
	m.EN += fmt.Sprintf(en, args...)
}

// SupportsTask checks observed runtime, workload kind and extended device requests.
// Old Nodes without a capability snapshot keep the declared-runtime fallback.
func SupportsTask(node *v1alpha1.Node, task *v1alpha1.JobTaskTemplate) bool {
	return supportsTask(node, task, nil)
}

func supportsTask(node *v1alpha1.Node, task *v1alpha1.JobTaskTemplate, rejection *JobPlacementError) bool {
	c := node.Status.CapabilitySnapshot
	if c.Runtime.Type == "" && len(c.Runtime.WorkloadKinds) == 0 && len(c.Devices) == 0 {
		runtime := node.Spec.Runtime.Type
		if runtime == "" {
			//nolint:staticcheck // Preserve legacy runtime declarations.
			runtime = node.Spec.AgentType
		}
		if runtime != "" && runtime != v1alpha1.AgentType(task.Runtime.Kind) {
			if rejection != nil {
				rejection.Message.appendf("任务需要 %s 运行时，节点声明的运行时是 %s", "the task requires the %s runtime, but the node declares %s", task.Runtime.Kind, runtime)
			}
			return false
		}
		return true
	}
	runtimeOK := c.Runtime.Type == v1alpha1.AgentType(task.Runtime.Kind)
	if !runtimeOK && rejection == nil {
		return false
	}
	workloadOK := slices.Contains(c.Runtime.WorkloadKinds, string(task.Workload.Kind))
	if !runtimeOK || !workloadOK {
		if rejection != nil {
			if !runtimeOK {
				switch {
				case task.Runtime.Kind == "":
					rejection.Message.appendf("任务未指定运行时，节点使用的是 %s", "the task does not specify a runtime, but the node uses %s", c.Runtime.Type)
				case c.Runtime.Type == "":
					rejection.Message.appendf("任务需要 %s 运行时，但节点未上报运行时类型", "the task requires the %s runtime, but the node has not reported its runtime", task.Runtime.Kind)
				default:
					rejection.Message.appendf("任务需要 %s 运行时，节点使用的是 %s", "the task requires the %s runtime, but the node uses %s", task.Runtime.Kind, c.Runtime.Type)
				}
			}
			if !workloadOK {
				switch {
				case task.Workload.Kind == "":
					rejection.Message.appendf("任务未指定工作负载类型", "the task does not specify a workload type")
				case len(c.Runtime.WorkloadKinds) == 0:
					rejection.Message.appendf("任务需要运行 %s，但节点未上报支持的工作负载类型", "the task requires %s, but the node has not reported which workload types it supports", task.Workload.Kind)
				default:
					rejection.Message.appendf("任务需要运行 %s，节点上报支持的工作负载类型为 %s", "the task requires %s, but the node reports support for %s", task.Workload.Kind, strings.Join(c.Runtime.WorkloadKinds, ", "))
				}
			}
		}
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
	keys := maps.Keys(requests)
	if rejection != nil {
		// Report the same shortage when multiple requested devices are unavailable.
		keys = slices.Values(slices.Sorted(keys))
	}
	for key := range keys {
		if !strings.Contains(string(key), "/") {
			continue
		}
		q := requests[key]
		available := int64(0)
		found := false
		for _, device := range c.Devices {
			if device.Category == string(key) {
				available = int64(device.Available)
				found = true
				break
			}
		}
		if available < q.Value() {
			if rejection != nil {
				if found {
					rejection.Message.appendf("任务需要 %d 个 %s 设备，节点上报可用 %d 个", "for %[2]s, the task requests %[1]d but the node reports %[3]d available", q.Value(), key, available)
				} else {
					rejection.Message.appendf("任务需要 %d 个 %s 设备，但节点没有上报这类设备的可用数量", "for %[2]s, the task requests %[1]d but the node has not reported how many are available", q.Value(), key)
				}
			}
			return false
		}
	}
	return true
}
