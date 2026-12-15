package kubernetes_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes"
	kubernetesworkload "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	agentruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/workload"
)

func TestBatchJobRetryPolicy(t *testing.T) {
	for _, tt := range []struct {
		name    string
		backoff *int32
		want    int32
	}{
		{"omitted defaults to no retries", nil, 0},
		{"explicit zero", ptr.To(int32(0)), 0},
		{"explicit retry limit", ptr.To(int32(3)), 3},
	} {
		t.Run(tt.name, func(t *testing.T) {
			task := compileTask(kubernetesworkload.CarrierStatefulSet)
			task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesBatchJob
			parameters, err := json.Marshal(taskapi.KubernetesBatchJobCarrierParametersV1{
				Completions:  ptr.To(int32(2)),
				BackoffLimit: tt.backoff,
			})
			if err != nil {
				t.Fatal(err)
			}
			task.Spec.Workload.Carrier.Parameters.Raw = parameters
			task.Spec.Workload.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
			originalTemplate := task.Spec.Workload.Template.DeepCopy()

			plan, err := kubernetesworkload.NewAdapter(
				workload.TypeID(taskapi.WorkloadTypeRay), namespace,
			).Compile(context.Background(), workload.CompileRequest{
				Task:    mustSnapshot(t, task),
				Runtime: agentruntime.Info{Kind: compatibility.RuntimeKindKubernetes},
			})
			if err != nil {
				t.Fatal(err)
			}
			primary := findObject(t, plan.Objects, "workload")
			var job batchv1.Job
			if err := json.Unmarshal(primary.Manifest.Object, &job); err != nil {
				t.Fatal(err)
			}
			if job.Spec.BackoffLimit == nil || *job.Spec.BackoffLimit != tt.want {
				t.Fatalf("backoffLimit = %v, want %d", job.Spec.BackoffLimit, tt.want)
			}
			if job.Spec.Template.Spec.RestartPolicy != corev1.RestartPolicyNever {
				t.Fatalf("restartPolicy = %s, want Never", job.Spec.Template.Spec.RestartPolicy)
			}
			if job.Spec.Completions == nil || *job.Spec.Completions != 2 || job.Spec.Parallelism == nil || *job.Spec.Parallelism != 2 {
				t.Fatalf("replica counts changed: completions=%v parallelism=%v", job.Spec.Completions, job.Spec.Parallelism)
			}
			if job.Spec.ActiveDeadlineSeconds != nil {
				t.Fatal("retry policy must not introduce a runtime deadline")
			}
			if job.Spec.TTLSecondsAfterFinished == nil || *job.Spec.TTLSecondsAfterFinished != 3600 {
				t.Fatalf("ttlSecondsAfterFinished = %v, want default 3600", job.Spec.TTLSecondsAfterFinished)
			}
			if !reflect.DeepEqual(task.Spec.Workload.Template, originalTemplate) {
				t.Fatal("compilation mutated the source Pod template")
			}
			var serialized struct {
				Spec map[string]json.RawMessage `json:"spec"`
			}
			if err := json.Unmarshal(primary.Manifest.Object, &serialized); err != nil {
				t.Fatal(err)
			}
			if _, present := serialized.Spec["backoffLimit"]; !present {
				t.Fatal("backoffLimit must be explicit in the manifest, including zero")
			}
		})
	}
}

func TestBatchJobTTL(t *testing.T) {
	for _, tt := range []struct {
		name string
		ttl  *int32
		want int32
	}{
		{"omitted", nil, 3600},
		{"immediate", ptr.To(int32(0)), 0},
		{"custom", ptr.To(int32(7200)), 7200},
		{"negative", ptr.To(int32(-1)), -1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			task := compileTask(kubernetesworkload.CarrierStatefulSet)
			task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesBatchJob
			parameters, err := json.Marshal(taskapi.KubernetesBatchJobCarrierParametersV1{TTLSecondsAfterFinished: tt.ttl})
			if err != nil {
				t.Fatal(err)
			}
			task.Spec.Workload.Carrier.Parameters.Raw = parameters
			original := task.DeepCopy()
			plan, err := kubernetesworkload.NewAdapter(workload.TypeID(taskapi.WorkloadTypeRay), namespace).Compile(
				context.Background(), workload.CompileRequest{Task: mustSnapshot(t, task), Runtime: agentruntime.Info{Kind: compatibility.RuntimeKindKubernetes}},
			)
			if tt.want < 0 {
				if err == nil {
					t.Fatal("negative TTL accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var job batchv1.Job
			if err := json.Unmarshal(findObject(t, plan.Objects, "workload").Manifest.Object, &job); err != nil {
				t.Fatal(err)
			}
			if job.Spec.TTLSecondsAfterFinished == nil || *job.Spec.TTLSecondsAfterFinished != tt.want {
				t.Fatalf("TTL = %v, want %d", job.Spec.TTLSecondsAfterFinished, tt.want)
			}
			if !reflect.DeepEqual(task, original) {
				t.Fatal("compilation mutated the source Task")
			}
		})
	}
}

func TestBatchJobNoRetriesReportsFirstFailure(t *testing.T) {
	job := &batchv1.Job{Spec: batchv1.JobSpec{BackoffLimit: ptr.To(int32(0))}}
	phase, _ := kubernetesworkload.JobStatusPhase(job)
	if phase != rlarkv1alpha1.TaskPhasePending {
		t.Fatalf("new Job phase = %s, want Pending", phase)
	}
	job.Status.Failed = 1
	phase, _ = kubernetesworkload.JobStatusPhase(job)
	if phase != rlarkv1alpha1.TaskPhasePending {
		t.Fatalf("Job without terminal condition phase = %s, want Pending", phase)
	}
	job.Status.Conditions = []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}}
	phase, _ = kubernetesworkload.JobStatusPhase(job)
	if phase != rlarkv1alpha1.TaskPhaseFailed {
		t.Fatalf("failed Job phase = %s, want Failed", phase)
	}
}

func TestBatchJobStatusUsesTerminalConditions(t *testing.T) {
	for _, tt := range []struct {
		name    string
		status  batchv1.JobStatus
		backoff int32
		phase   rlarkv1alpha1.TaskPhase
		message string
	}{
		{"pending", batchv1.JobStatus{}, 1, rlarkv1alpha1.TaskPhasePending, "job pending"},
		{"running", batchv1.JobStatus{Active: 1}, 1, rlarkv1alpha1.TaskPhaseRunning, "1 pods running"},
		{"retry still running", batchv1.JobStatus{Failed: 1, Active: 1}, 1, rlarkv1alpha1.TaskPhaseRunning, "1 pods running"},
		{"failure count is not terminal", batchv1.JobStatus{Failed: 5}, 1, rlarkv1alpha1.TaskPhasePending, "job pending"},
		{"success count is not terminal", batchv1.JobStatus{Succeeded: 1}, 1, rlarkv1alpha1.TaskPhasePending, "job pending"},
		{"false condition", batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionFalse}}}, 1, rlarkv1alpha1.TaskPhasePending, "job pending"},
		{"unknown condition", batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionUnknown}}}, 1, rlarkv1alpha1.TaskPhasePending, "job pending"},
		{"failure target is not terminal", batchv1.JobStatus{Active: 1, Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailureTarget, Status: corev1.ConditionTrue}}}, 1, rlarkv1alpha1.TaskPhaseRunning, "1 pods running"},
		{"success criteria is not terminal", batchv1.JobStatus{Active: 1, Conditions: []batchv1.JobCondition{{Type: batchv1.JobSuccessCriteriaMet, Status: corev1.ConditionTrue}}}, 1, rlarkv1alpha1.TaskPhaseRunning, "1 pods running"},
		{"complete without counters", batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}}, 1, rlarkv1alpha1.TaskPhaseSucceeded, "all pods completed successfully"},
		{"failed without counters", batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue}}}, 1, rlarkv1alpha1.TaskPhaseFailed, "job failed"},
		{"deadline before retry limit", batchv1.JobStatus{Failed: 1, Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "DeadlineExceeded", Message: "deadline exceeded"}}}, 5, rlarkv1alpha1.TaskPhaseFailed, "DeadlineExceeded: deadline exceeded"},
		{"reason only", batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "BackoffLimitExceeded"}}}, 1, rlarkv1alpha1.TaskPhaseFailed, "BackoffLimitExceeded"},
		{"message only", batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue, Message: "done"}}}, 1, rlarkv1alpha1.TaskPhaseSucceeded, "done"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			job := &batchv1.Job{Spec: batchv1.JobSpec{BackoffLimit: ptr.To(tt.backoff)}, Status: tt.status}
			phase, message := kubernetesworkload.JobStatusPhase(job)
			if phase != tt.phase || message != tt.message {
				t.Fatalf("got (%s, %q), want (%s, %q)", phase, message, tt.phase, tt.message)
			}
		})
	}
}

func TestBatchJobObservationKeepsRecoverableFailuresNonTerminal(t *testing.T) {
	for _, tt := range []struct {
		name    string
		status  batchv1.JobStatus
		reason  string
		phase   rlarkv1alpha1.TaskPhase
		message string
	}{
		{"image pull pending", batchv1.JobStatus{}, "ImagePullBackOff", rlarkv1alpha1.TaskPhasePending, "pod worker container main: ImagePullBackOff"},
		{"image pull running", batchv1.JobStatus{Active: 1}, "ImagePullBackOff", rlarkv1alpha1.TaskPhaseRunning, "pod worker container main: ImagePullBackOff"},
		{"container config", batchv1.JobStatus{}, "CreateContainerConfigError", rlarkv1alpha1.TaskPhasePending, "pod worker container main: CreateContainerConfigError"},
		{"retry ignores old OOM", batchv1.JobStatus{Failed: 1, Active: 1}, "OOMKilled", rlarkv1alpha1.TaskPhaseRunning, "pod worker container main: OOMKilled"},
		{"complete ignores old failure", batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobComplete, Status: corev1.ConditionTrue}}}, "ImagePullBackOff", rlarkv1alpha1.TaskPhaseSucceeded, "all pods completed successfully"},
		{"failed preserves native reason", batchv1.JobStatus{Conditions: []batchv1.JobCondition{{Type: batchv1.JobFailed, Status: corev1.ConditionTrue, Reason: "DeadlineExceeded"}}}, "ImagePullBackOff", rlarkv1alpha1.TaskPhaseFailed, "DeadlineExceeded"},
		{"failed create", batchv1.JobStatus{}, "", rlarkv1alpha1.TaskPhasePending, "workload task: quota exceeded"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			manifest, err := json.Marshal(&batchv1.Job{Status: tt.status})
			if err != nil {
				t.Fatal(err)
			}
			object := agentruntime.Object{Manifest: agentruntime.TypedManifest{Object: manifest}, Conditions: []agentruntime.ObjectCondition{{Scope: "object", Subject: "task", Reason: "FailedCreate", Message: "quota exceeded"}}}
			instances := agentruntime.InstanceSnapshot{Instances: []agentruntime.Instance{{Name: "worker", Conditions: []agentruntime.InstanceCondition{{Scope: "container", Subject: "main", Reason: tt.reason}}}}}
			phase, message, err := kubernetesworkload.ObserveObject(kubernetesworkload.CarrierBatchJob, object, instances)
			if err != nil {
				t.Fatal(err)
			}
			if phase != tt.phase || message != tt.message {
				t.Fatalf("got (%s, %q), want (%s, %q)", phase, message, tt.phase, tt.message)
			}
		})
	}
}

func TestBatchJobCompletionParametersCompile(t *testing.T) {
	for _, tt := range []struct {
		name            string
		params          taskapi.KubernetesBatchJobCarrierParametersV1
		wantCount       int32
		wantParallelism int32
	}{
		{"default", taskapi.KubernetesBatchJobCarrierParametersV1{}, 1, 1},
		{"multiple completions", taskapi.KubernetesBatchJobCarrierParametersV1{Completions: ptr.To(int32(3))}, 3, 3},
		{"explicit parallelism", taskapi.KubernetesBatchJobCarrierParametersV1{Completions: ptr.To(int32(3)), Parallelism: ptr.To(int32(4))}, 3, 4},
		{"zero completions", taskapi.KubernetesBatchJobCarrierParametersV1{Completions: ptr.To(int32(0))}, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			task := compileTask(kubernetesworkload.CarrierStatefulSet)
			task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesBatchJob
			parameters, err := json.Marshal(tt.params)
			if err != nil {
				t.Fatal(err)
			}
			task.Spec.Workload.Carrier.Parameters.Raw = parameters
			original := task.DeepCopy()
			plan, err := kubernetesworkload.NewAdapter(workload.TypeID(taskapi.WorkloadTypeRay), namespace).Compile(
				context.Background(), workload.CompileRequest{
					Task: mustSnapshot(t, task), Runtime: agentruntime.Info{Kind: compatibility.RuntimeKindKubernetes},
				},
			)
			if err != nil {
				t.Fatal(err)
			}
			primary := findObject(t, plan.Objects, "workload")
			var job batchv1.Job
			if err := json.Unmarshal(primary.Manifest.Object, &job); err != nil {
				t.Fatal(err)
			}
			if job.Spec.Completions == nil || *job.Spec.Completions != tt.wantCount ||
				job.Spec.Parallelism == nil || *job.Spec.Parallelism != tt.wantParallelism {
				t.Fatalf("unexpected Job counts: completions=%v parallelism=%v, want %d/%d", job.Spec.Completions, job.Spec.Parallelism, tt.wantCount, tt.wantParallelism)
			}
			if job.Spec.CompletionMode == nil || *job.Spec.CompletionMode != batchv1.IndexedCompletion {
				t.Fatalf("completionMode = %v, want Indexed", job.Spec.CompletionMode)
			}
			var manifest struct {
				Spec map[string]json.RawMessage `json:"spec"`
			}
			if err := json.Unmarshal(primary.Manifest.Object, &manifest); err != nil {
				t.Fatal(err)
			}
			if _, found := manifest.Spec["replicas"]; found {
				t.Fatal("native Kubernetes Job must not contain replicas")
			}
			if !reflect.DeepEqual(task, original) {
				t.Fatal("compilation mutated the source Task")
			}
		})
	}
}

func TestBatchJobCompileRejectsReplicas(t *testing.T) {
	task := compileTask(kubernetesworkload.CarrierStatefulSet)
	task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesBatchJob
	task.Spec.Workload.Carrier.Parameters.Raw = []byte(`{"replicas":3}`)
	if _, err := kubernetesworkload.NewAdapter(workload.TypeID(taskapi.WorkloadTypeRay), namespace).Compile(
		context.Background(), workload.CompileRequest{
			Task: mustSnapshot(t, task), Runtime: agentruntime.Info{Kind: compatibility.RuntimeKindKubernetes},
		},
	); err == nil {
		t.Fatal("BatchJob compilation must reject replicas; use completions")
	}
}

func TestRayBatchJobRejectsUnsupportedCompletionLayouts(t *testing.T) {
	for _, tt := range []struct {
		name   string
		role   taskapi.RayRole
		params taskapi.KubernetesBatchJobCarrierParametersV1
	}{
		{"NonIndexed Worker", taskapi.RayRoleWorker, taskapi.KubernetesBatchJobCarrierParametersV1{Completions: ptr.To(int32(2)), CompletionMode: "NonIndexed"}},
		{"sequential Workers", taskapi.RayRoleWorker, taskapi.KubernetesBatchJobCarrierParametersV1{Completions: ptr.To(int32(3)), Parallelism: ptr.To(int32(1))}},
		{"multiple Heads", taskapi.RayRoleHead, taskapi.KubernetesBatchJobCarrierParametersV1{Completions: ptr.To(int32(2))}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			task := compileTask(kubernetesworkload.CarrierStatefulSet)
			setRayRole(t, task, tt.role)
			task.Spec.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesBatchJob
			parameters, err := json.Marshal(tt.params)
			if err != nil {
				t.Fatal(err)
			}
			task.Spec.Workload.Carrier.Parameters.Raw = parameters
			if _, err := kubernetesworkload.NewAdapter(workload.TypeID(taskapi.WorkloadTypeRay), namespace).Compile(
				context.Background(), workload.CompileRequest{Task: mustSnapshot(t, task), Runtime: agentruntime.Info{Kind: compatibility.RuntimeKindKubernetes}},
			); err == nil {
				t.Fatal("unsupported Ray completion layout was accepted")
			}
		})
	}
}
