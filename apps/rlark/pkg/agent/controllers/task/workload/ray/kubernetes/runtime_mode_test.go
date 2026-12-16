package kubernetes_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes"
	kubernetesworkload "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/workload"
)

func TestRayAdapterInjectsRuntimeModeForEveryRole(t *testing.T) {
	for _, carrier := range []struct {
		kind string
		mode string
	}{
		{kubernetesworkload.CarrierDeployment, common.RuntimeModePersistent},
		{kubernetesworkload.CarrierStatefulSet, common.RuntimeModePersistent},
		{kubernetesworkload.CarrierBatchJob, common.RuntimeModeEphemeral},
	} {
		for _, role := range []taskapi.RayRole{taskapi.RayRoleHead, taskapi.RayRoleWorker} {
			t.Run(carrier.kind+"/"+string(role), func(t *testing.T) {
				task := compileTask(carrier.kind)
				setRayRole(t, task, role)
				if carrier.kind == kubernetesworkload.CarrierBatchJob {
					task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesBatchJob
					parameters, err := json.Marshal(taskapi.KubernetesBatchJobCarrierParametersV1{Completions: ptr.To(int32(1))})
					if err != nil {
						t.Fatal(err)
					}
					task.Spec.Workload.Carrier.Parameters.Raw = parameters
				}
				task.Spec.Workload.Template.Spec.Containers = append(task.Spec.Workload.Template.Spec.Containers,
					corev1.Container{Name: "other", Image: "other:v1"})
				task.Spec.Workload.Template.Spec.Containers[0].Env = []corev1.EnvVar{
					{Name: "RLARK_RUNTIME_MODE", Value: "stale-mode"},
					{Name: "USER_VALUE", Value: "keep"},
				}
				originalTemplate := task.Spec.Workload.Template.DeepCopy()
				plan, err := kubernetesworkload.NewAdapter(workload.TypeID(taskapi.WorkloadTypeRay), namespace).Compile(
					context.Background(), workload.CompileRequest{
						Task:    mustSnapshot(t, task),
						Runtime: agentruntime.Info{Kind: compatibility.RuntimeKindKubernetes},
					})
				if err != nil {
					t.Fatal(err)
				}
				primary := findObject(t, plan.Objects, "workload")
				var manifest struct {
					Spec struct {
						Template corev1.PodTemplateSpec `json:"template"`
					} `json:"spec"`
				}
				if err := json.Unmarshal(primary.Manifest.Object, &manifest); err != nil {
					t.Fatal(err)
				}
				modeCount := 0
				for _, env := range manifest.Spec.Template.Spec.Containers[0].Env {
					if env.Name == "RLARK_RUNTIME_MODE" {
						modeCount++
						if env.Value != carrier.mode || env.ValueFrom != nil {
							t.Fatalf("runtime mode = %#v, want %s", env, carrier.mode)
						}
					}
				}
				for _, env := range manifest.Spec.Template.Spec.Containers[0].Env {
					if env.Name == "RLARK_COMPLETION_PORT" || env.Name == "POD_UID" {
						t.Fatalf("unexpected ACK environment: %s", env.Name)
					}
				}
				if role == taskapi.RayRoleHead {
					service := findObject(t, plan.Objects, "ray-service")
					var compiled corev1.Service
					if err := json.Unmarshal(service.Manifest.Object, &compiled); err != nil {
						t.Fatal(err)
					}
					for _, port := range compiled.Spec.Ports {
						if port.Name == "completion" || port.Port == 6380 {
							t.Fatal("Head Service still exposes ACK port")
						}
					}
				}
				if modeCount != 1 {
					t.Fatalf("runtime mode count = %d, want 1", modeCount)
				}
				if manifest.Spec.Template.Spec.Containers[0].Env[1].Value != "keep" {
					t.Fatal("user environment value was overwritten")
				}
				if len(manifest.Spec.Template.Spec.Containers[1].Env) != 0 {
					t.Fatal("runtime mode must only be injected into the main container")
				}
				if !reflect.DeepEqual(task.Spec.Workload.Template, originalTemplate) {
					t.Fatal("compilation mutated the source template")
				}
			})
		}
	}
}
