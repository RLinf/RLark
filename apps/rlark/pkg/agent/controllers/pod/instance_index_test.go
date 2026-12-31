package pod

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
)

func TestExtractInstanceIndex(t *testing.T) {
	statefulSet := metav1.OwnerReference{APIVersion: appsv1.SchemeGroupVersion.String(), Kind: "StatefulSet", Name: "task", UID: "workload-uid", Controller: ptr.To(true)}
	job := metav1.OwnerReference{APIVersion: batchv1.SchemeGroupVersion.String(), Kind: "Job", Name: "task", UID: "workload-uid", Controller: ptr.To(true)}
	replicaSet := metav1.OwnerReference{APIVersion: appsv1.SchemeGroupVersion.String(), Kind: "ReplicaSet", Name: "task", UID: "workload-uid", Controller: ptr.To(true)}
	nonController := statefulSet
	nonController.Controller = ptr.To(false)
	wrongGroup := job
	wrongGroup.APIVersion = "other.io/v1"

	for _, tt := range []struct {
		name        string
		owner       *metav1.OwnerReference
		labels      map[string]string
		annotations map[string]string
		want        string
	}{
		{"statefulset zero", &statefulSet, map[string]string{appsv1.PodIndexLabel: "0"}, nil, "0"},
		{"statefulset index", &statefulSet, map[string]string{appsv1.PodIndexLabel: "3"}, nil, "3"},
		{"statefulset missing index falls back to name", &statefulSet, nil, nil, "7"},
		{"job zero", &job, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "0"}, "0"},
		{"job index", &job, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "4"}, "4"},
		{"nonindexed job", &job, nil, nil, ""},
		{"job ignores statefulset label", &job, map[string]string{appsv1.PodIndexLabel: "2"}, nil, ""},
		{"statefulset ignores job annotation", &statefulSet, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "2"}, "7"},
		{"negative", &job, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "-1"}, ""},
		{"invalid", &job, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "2abc"}, ""},
		{"overflow", &job, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "2147483648"}, ""},
		{"maximum", &job, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "2147483647"}, "2147483647"},
		{"normalized", &job, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "002"}, "2"},
		{"no owner", nil, map[string]string{appsv1.PodIndexLabel: "0"}, nil, ""},
		{"noncontroller owner", &nonController, map[string]string{appsv1.PodIndexLabel: "0"}, nil, ""},
		{"unsupported workload", &replicaSet, map[string]string{appsv1.PodIndexLabel: "0"}, nil, ""},
		{"wrong api group", &wrongGroup, nil, map[string]string{batchv1.JobCompletionIndexAnnotation: "0"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "task-7", Labels: tt.labels, Annotations: tt.annotations}}
			if tt.owner != nil {
				pod.OwnerReferences = []metav1.OwnerReference{*tt.owner}
			}
			if got := extractInstanceIndex(pod); got != tt.want {
				t.Fatalf("extractInstanceIndex() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractStatefulSetInstanceIndexFromName(t *testing.T) {
	for _, tt := range []struct {
		name      string
		ownerName string
		podName   string
		label     string
		want      string
	}{
		{"zero", "task", "task-0", "", "0"},
		{"nonzero start ordinal", "task", "task-10", "", "10"},
		{"owner name with hyphens", "my-task", "my-task-3", "", "3"},
		{"normalized", "task", "task-002", "", "2"},
		{"maximum", "task", "task-2147483647", "", "2147483647"},
		{"label takes precedence", "task", "task-7", "2", "2"},
		{"invalid label does not fall back", "task", "task-7", "invalid", ""},
		{"wrong owner name", "task", "other-7", "", ""},
		{"missing separator", "task", "task7", "", ""},
		{"missing ordinal", "task", "task-", "", ""},
		{"extra name segment", "task", "task-extra-7", "", ""},
		{"negative ordinal", "task", "task--1", "", ""},
		{"invalid ordinal", "task", "task-2abc", "", ""},
		{"overflow", "task", "task-2147483648", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Name:   tt.podName,
				Labels: map[string]string{appsv1.PodIndexLabel: tt.label},
				OwnerReferences: []metav1.OwnerReference{{
					APIVersion: appsv1.SchemeGroupVersion.String(), Kind: "StatefulSet",
					Name: tt.ownerName, UID: "workload-uid", Controller: ptr.To(true),
				}},
			}}
			if got := extractInstanceIndex(pod); got != tt.want {
				t.Fatalf("extractInstanceIndex() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestReconcileManagementPodInstanceIndex(t *testing.T) {
	for _, tt := range []struct {
		name       string
		apiVersion string
		kind       string
		podName    string
		indexKey   string
		annotation bool
	}{
		{"statefulset", appsv1.SchemeGroupVersion.String(), "StatefulSet", "task-0", appsv1.PodIndexLabel, false},
		{"indexed job", batchv1.SchemeGroupVersion.String(), "Job", "task-0-random", batchv1.JobCompletionIndexAnnotation, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := testScheme(t)
			task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "agent-a", UID: "task-uid"}}
			localPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
				Name: tt.podName, Namespace: apis.Namespace, UID: "pod-uid",
				Labels: map[string]string{},
				Annotations: map[string]string{
					"rlark.io/management-task-name":      task.Name,
					"rlark.io/management-task-namespace": task.Namespace,
					"rlark.io/management-task-uid":       string(task.UID),
					rlarkv1alpha1.PodAliasesAnnotation:   "head-0",
				},
				OwnerReferences: []metav1.OwnerReference{{APIVersion: tt.apiVersion, Kind: tt.kind, Name: "task", UID: "workload-uid", Controller: ptr.To(true)}},
			}}
			rootMeta := metav1.ObjectMeta{Name: task.Name, Namespace: localPod.Namespace, UID: "workload-uid", Annotations: kubernetesobjects.WorkloadAnnotations(task)}
			var root client.Object = &appsv1.StatefulSet{ObjectMeta: rootMeta}
			if tt.kind == "Job" {
				root = &batchv1.Job{ObjectMeta: rootMeta}
			}
			local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(localPod, root).Build()
			management := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&rlarkv1alpha1.Pod{}).WithObjects(task).Build()
			r := &pushPodReconciler{c: NewPodController(base.Controller{LocalKubeClient: local, ManagementClient: management, ManagementNamespace: "agent-a"})}
			request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(localPod)}
			managementKey := types.NamespacedName{Name: string(localPod.UID), Namespace: "agent-a"}

			for _, value := range []string{"0", "2", "invalid", "3", ""} {
				if err := local.Get(ctx, request.NamespacedName, localPod); err != nil {
					t.Fatal(err)
				}
				metadata := localPod.Labels
				if tt.annotation {
					metadata = localPod.Annotations
				} else if metadata == nil {
					localPod.Labels = make(map[string]string)
					metadata = localPod.Labels
				}
				if value == "" {
					delete(metadata, tt.indexKey)
				} else {
					metadata[tt.indexKey] = value
				}
				if err := local.Update(ctx, localPod); err != nil {
					t.Fatal(err)
				}
				if _, err := r.Reconcile(ctx, request); err != nil {
					t.Fatal(err)
				}
				var got rlarkv1alpha1.Pod
				if err := management.Get(ctx, managementKey, &got); err != nil {
					t.Fatal(err)
				}
				want := value
				if value == "invalid" {
					want = ""
				} else if value == "" && tt.kind == "StatefulSet" {
					want = "0"
				}
				if got.Labels[rlarkv1alpha1.PodLabelInstanceIndex] != want {
					t.Fatalf("source %q: label = %q, want %q", value, got.Labels[rlarkv1alpha1.PodLabelInstanceIndex], want)
				}
				if want == "" {
					if _, found := got.Labels[rlarkv1alpha1.PodLabelInstanceIndex]; found {
						t.Fatal("missing or invalid source must remove the managed index label")
					}
				}
				if len(got.Spec.Aliases) != 1 || got.Spec.Aliases[0] != "head-0" {
					t.Fatalf("aliases changed: %v", got.Spec.Aliases)
				}
				if value != "0" && got.Labels["other.io/label"] != "keep" {
					t.Fatal("unrelated label was not preserved")
				}
				got.Labels["other.io/label"] = "keep"
				if err := management.Update(ctx, &got); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
