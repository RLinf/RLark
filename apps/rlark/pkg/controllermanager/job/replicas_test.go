package job

import (
	"reflect"
	"testing"

	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
)

func TestTaskReplicas(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		carrier    string
		parameters string
		want       int32
	}{
		{"deployment", taskapi.CarrierTypeKubernetesDeployment, `{"replicas":3}`, 3},
		{"statefulset", taskapi.CarrierTypeKubernetesStatefulSet, `{"replicas":4}`, 4},
		{"replicated default", taskapi.CarrierTypeKubernetesStatefulSet, `{}`, 1},
		{"replicated zero", taskapi.CarrierTypeKubernetesDeployment, `{"replicas":0}`, 0},
		{"batch completions", taskapi.CarrierTypeKubernetesBatchJob, `{"completions":4}`, 4},
		{"batch default", taskapi.CarrierTypeKubernetesBatchJob, `{}`, 1},
		{"batch null completions", taskapi.CarrierTypeKubernetesBatchJob, `{"completions":null}`, 1},
		{"batch zero completions", taskapi.CarrierTypeKubernetesBatchJob, `{"completions":0}`, 0},
		{"batch parallelism is not total", taskapi.CarrierTypeKubernetesBatchJob, `{"completions":3,"parallelism":1,"backoffLimit":2}`, 3},
		{"batch malformed", taskapi.CarrierTypeKubernetesBatchJob, `{`, 1},
		{"batch invalid count", taskapi.CarrierTypeKubernetesBatchJob, `{"completions":"3"}`, 1},
		{"batch overflow", taskapi.CarrierTypeKubernetesBatchJob, `{"completions":2147483648}`, 1},
		{"batch unknown field", taskapi.CarrierTypeKubernetesBatchJob, `{"completions":3,"unknown":true}`, 1},
		{"batch replicas are not supported", taskapi.CarrierTypeKubernetesBatchJob, `{"replicas":3}`, 1},
		{"unknown carrier", "example.io/custom", `{"replicas":3}`, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			template := rlarkv1alpha1.JobTaskTemplate{TaskSpec: rlarkv1alpha1.TaskSpec{Workload: rlarkv1alpha1.TaskWorkloadSpec{
				Carrier: rlarkv1alpha1.TaskWorkloadCarrier{Type: tt.carrier, Parameters: apiextensionsv1.JSON{Raw: []byte(tt.parameters)}},
			}}}
			if got := taskReplicas(template); got != tt.want {
				t.Fatalf("taskReplicas() = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestBuildTaskMultiReplicaRayRanks(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		carriers   []string
		parameters []string
	}{
		{"batch completions", []string{taskapi.CarrierTypeKubernetesBatchJob, taskapi.CarrierTypeKubernetesBatchJob, taskapi.CarrierTypeKubernetesBatchJob}, []string{`{"completions":1}`, `{"completions":3}`, `{"completions":2}`}},
		{"mixed carriers", []string{taskapi.CarrierTypeKubernetesStatefulSet, taskapi.CarrierTypeKubernetesBatchJob, taskapi.CarrierTypeKubernetesDeployment}, []string{`{"replicas":1}`, `{"completions":3,"parallelism":1}`, `{"replicas":2}`}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			job := &rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "training"}}
			for i, name := range []string{"head", "worker", "environment"} {
				template := validJobTaskTemplate(name)
				template.Head = i == 0
				template.Workload.Kind = taskapi.WorkloadTypeRay
				template.Workload.Carrier = rlarkv1alpha1.TaskWorkloadCarrier{
					Type: tt.carriers[i], Version: taskapi.CarrierVersionKubernetesV1,
					Parameters: apiextensionsv1.JSON{Raw: []byte(tt.parameters[i])},
				}
				job.Spec.Tasks = append(job.Spec.Tasks, template)
			}
			original := job.DeepCopy()
			if got := totalNodeCount(job.Spec.Tasks); got != 6 {
				t.Fatalf("totalNodeCount() = %d, want 6", got)
			}
			for i, template := range job.Spec.Tasks {
				task := buildTask(job, template, "training-"+template.Name, "cluster-a")
				parameters, err := taskapi.DecodeParametersStrict[taskapi.RayExecutionParametersV1](task.Spec.Workload.Parameters)
				if err != nil {
					t.Fatal(err)
				}
				wantStart := []int32{0, 1, 4}[i]
				if parameters.TotalNodes != 6 || parameters.NodeRankStart != wantStart {
					t.Fatalf("%s: total=%d rankStart=%d, want 6/%d", template.Name, parameters.TotalNodes, parameters.NodeRankStart, wantStart)
				}
				if i == 0 {
					if parameters.Role != taskapi.RayRoleHead || parameters.HeadTaskName != "" {
						t.Fatalf("unexpected Head parameters: %#v", parameters)
					}
				} else if parameters.Role != taskapi.RayRoleWorker || parameters.HeadTaskName != "training-head" {
					t.Fatalf("unexpected Worker parameters: %#v", parameters)
				}
				if !reflect.DeepEqual(task.Spec.Workload.Carrier, template.Workload.Carrier) {
					t.Fatal("building a Task changed its carrier parameters")
				}
			}
			if !reflect.DeepEqual(job, original) {
				t.Fatal("building Tasks mutated the source Job")
			}
		})
	}
}
