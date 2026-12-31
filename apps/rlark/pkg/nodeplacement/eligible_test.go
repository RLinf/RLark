package nodeplacement

import (
	"testing"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
)

func TestSupportsTaskCapabilityMessage(t *testing.T) {
	const gpu = "nvidia.com/gpu"
	task := &api.JobTaskTemplate{}
	task.Runtime.Kind = "Kubernetes"
	task.Workload.Kind = "rlinf.io/ray"
	task.Workload.Template = &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Resources: &corev1.ResourceRequirements{
		Requests: corev1.ResourceList{gpu: resource.MustParse("4")},
	}}}
	node := &api.Node{}
	node.Status.CapabilitySnapshot = api.NodeCapabilitySnapshot{
		Runtime: api.NodeRuntimeCapability{Type: "Kubernetes", WorkloadKinds: []string{"rlinf.io/ray"}},
		Devices: []api.NodeDeviceCapability{{Category: gpu, Available: 4}},
	}
	for _, tc := range []struct {
		name   string
		modify func(*api.Node)
		zh, en string
	}{
		{"supported", nil, "", ""},
		{"runtime", func(n *api.Node) { n.Status.CapabilitySnapshot.Runtime.Type = "Docker" }, "任务需要 Kubernetes 运行时，节点使用的是 Docker", "the task requires the Kubernetes runtime, but the node uses Docker"},
		{"unreported runtime", func(n *api.Node) { n.Status.CapabilitySnapshot.Runtime.Type = "" }, "任务需要 Kubernetes 运行时，但节点未上报运行时类型", "the task requires the Kubernetes runtime, but the node has not reported its runtime"},
		{"workload", func(n *api.Node) { n.Status.CapabilitySnapshot.Runtime.WorkloadKinds = []string{"docker.io/basic"} }, "任务需要运行 rlinf.io/ray，节点上报支持的工作负载类型为 docker.io/basic", "the task requires rlinf.io/ray, but the node reports support for docker.io/basic"},
		{"unreported workloads", func(n *api.Node) { n.Status.CapabilitySnapshot.Runtime.WorkloadKinds = nil }, "任务需要运行 rlinf.io/ray，但节点未上报支持的工作负载类型", "the task requires rlinf.io/ray, but the node has not reported which workload types it supports"},
		{"insufficient", func(n *api.Node) { n.Status.CapabilitySnapshot.Devices[0].Available = 2 }, "任务需要 4 个 nvidia.com/gpu 设备，节点上报可用 2 个", "for nvidia.com/gpu, the task requests 4 but the node reports 2 available"},
		{"zero", func(n *api.Node) { n.Status.CapabilitySnapshot.Devices[0].Available = 0 }, "任务需要 4 个 nvidia.com/gpu 设备，节点上报可用 0 个", "for nvidia.com/gpu, the task requests 4 but the node reports 0 available"},
		{"unreported", func(n *api.Node) { n.Status.CapabilitySnapshot.Devices = nil }, "任务需要 4 个 nvidia.com/gpu 设备，但节点没有上报这类设备的可用数量", "for nvidia.com/gpu, the task requests 4 but the node has not reported how many are available"},
		{"legacy runtime", func(n *api.Node) {
			n.Status.CapabilitySnapshot = api.NodeCapabilitySnapshot{}
			n.Spec.Runtime.Type = "Docker"
		}, "任务需要 Kubernetes 运行时，节点声明的运行时是 Docker", "the task requires the Kubernetes runtime, but the node declares Docker"},
		{"legacy agent", func(n *api.Node) {
			n.Status.CapabilitySnapshot = api.NodeCapabilitySnapshot{}
			n.Spec.AgentType = "Docker" //nolint:staticcheck // Test legacy declarations.
		}, "任务需要 Kubernetes 运行时，节点声明的运行时是 Docker", "the task requires the Kubernetes runtime, but the node declares Docker"},
		{"legacy matching runtime", func(n *api.Node) {
			n.Status.CapabilitySnapshot = api.NodeCapabilitySnapshot{}
			n.Spec.Runtime.Type = "Kubernetes"
		}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := node.DeepCopy()
			if tc.modify != nil {
				tc.modify(n)
			}
			var rejection JobPlacementError
			ok := supportsTask(n, task, &rejection)
			if ok != (tc.en == "") || SupportsTask(n, task) != ok || rejection.Message.ZH != tc.zh || rejection.Message.EN != tc.en {
				t.Fatalf("supported=%v message=%+v; want zh=%q en=%q", ok, rejection.Message, tc.zh, tc.en)
			}
		})
	}
}
