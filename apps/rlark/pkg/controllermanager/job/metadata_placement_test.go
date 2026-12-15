package job

import (
	"context"
	"reflect"
	"testing"

	"github.com/go-logr/logr"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	raykubernetes "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodeplacement"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestBatchJobPlacementSupportsTwoNativeCandidates(t *testing.T) {
	ctx := context.Background()
	template := rayTaskTemplate(t, "worker", false, nil, "")
	template.Workload.Carrier.Type = taskapi.CarrierTypeKubernetesBatchJob
	template.Workload.Carrier.Parameters.Raw = []byte(`{"completions":2}`)
	template.Placement.NodeSelector = map[string]string{"pool": "training"}
	template.Workload.Template.Spec.NodeSelector = map[string]string{"arch": "arm"}
	job := &v1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job", UID: "job"}, Spec: v1alpha1.JobSpec{Tasks: []v1alpha1.JobTaskTemplate{template}}}
	a := schedulableNode("native-a", "default", map[string]string{"pool": "training", "arch": "arm", "rlark.io/enabled": "true", "kubernetes.io/hostname": "not-native-a"})
	a.Status.KubernetesNodeUID = "native-a-uid"
	b := a.DeepCopy()
	b.Name, b.Status.KubernetesNodeUID = "native-b", "native-b-uid"
	other := a.DeepCopy()
	other.Name, other.Status.KubernetesNodeUID = "native-c", "native-c-uid"
	other.Status.ObservedNodeLabels["pool"] = "other"
	cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: "cluster"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "default"}, Status: v1alpha1.ClusterStatus{Phase: v1alpha1.ClusterOnline}}
	scheme := jobTestScheme(t)
	c := jobTestClientBuilder(scheme).WithObjects(a, b, other, cluster).Build()
	r := &Reconciler{Client: c, Scheme: scheme}
	before := job.DeepCopy()
	task, err := r.reconcileTaskInNamespace(ctx, job, template, "default", logr.Discard())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(job, before) {
		t.Fatal("placement mutated the source Job")
	}
	spec := task.Spec.Workload.DeepCopy()
	raykubernetes.ApplyTemplateMutations(spec.Template, task)
	root := raykubernetes.BuildBatchJob(task, "default", spec, taskapi.KubernetesBatchJobCarrierParametersV1{Completions: ptr.To(int32(2))})
	terms := root.Spec.Template.Spec.Affinity.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) != 2 {
		t.Fatalf("affinity=%#v, want two candidate branches", terms)
	}
	for _, tc := range []struct {
		node *v1alpha1.Node
		want bool
	}{{a, true}, {b, true}, {other, false}} {
		got, err := nodeplacement.MatchesPod(nodeplacement.ObservedNative(tc.node), &root.Spec.Template.Spec)
		if err != nil || got != tc.want {
			t.Fatalf("BatchJob native match %s=%t, want %t, err=%v", tc.node.Name, got, tc.want, err)
		}
	}
}

func TestManagementCandidatesReachNativePodAndRunningPlacementIsStable(t *testing.T) {
	ctx := context.Background()
	template := rayTaskTemplate(t, "worker", false, nil, "")
	template.Placement.NodeSelector = map[string]string{"rlark.io/city": "Shanghai", "pool": "training"}
	template.Workload.Template.Spec.NodeSelector = map[string]string{"arch": "arm"}
	job := &v1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job", UID: "job"}, Spec: v1alpha1.JobSpec{Tasks: []v1alpha1.JobTaskTemplate{template}}}
	a := schedulableNode("native-a", "default", map[string]string{"pool": "training", "arch": "arm", "kubernetes.io/hostname": "not-native-a"})
	a.Annotations = map[string]string{"rlark.io/city": "Shanghai"}
	a.Status.KubernetesNodeUID = "native-a-uid"
	b := a.DeepCopy()
	b.Name = "native-b"
	b.Status.KubernetesNodeUID = "native-b-uid"
	b.Annotations["rlark.io/city"] = "Beijing"
	cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: "cluster"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "default"}, Status: v1alpha1.ClusterStatus{Phase: v1alpha1.ClusterOnline}}
	scheme := jobTestScheme(t)
	c := jobTestClientBuilder(scheme).WithObjects(a, b, cluster).Build()
	r := &Reconciler{Client: c, Scheme: scheme}
	before := job.DeepCopy()
	task, err := r.reconcileTaskInNamespace(ctx, job, template, "default", logr.Discard())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(job, before) {
		t.Fatal("compilation mutated Job")
	}
	job.Status.Tasks = []v1alpha1.JobTaskStatus{{Name: "worker"}}
	if _, exists := task.Spec.Placement.NodeSelector["rlark.io/city"]; exists {
		t.Fatal("management description leaked into native placement")
	}
	for _, tc := range []struct {
		node *v1alpha1.Node
		want bool
	}{{a, true}, {b, false}} {
		got, err := nodeplacement.MatchesPod(nodeplacement.ObservedNative(tc.node), &task.Spec.Workload.Template.Spec)
		if err != nil || got != tc.want {
			t.Fatalf("native match %s=%t err=%v", tc.node.Name, got, err)
		}
	}
	task.Status.Phase = v1alpha1.TaskPhaseRunning
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	var saved v1alpha1.Task
	if err := c.Get(ctx, client.ObjectKeyFromObject(task), &saved); err != nil {
		t.Fatal(err)
	}
	a.Annotations["rlark.io/city"] = "Beijing"
	if err := c.Update(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err := r.dispatchTasks(ctx, job, logr.Discard()); err != nil {
		t.Fatal(err)
	}
	var running v1alpha1.Task
	if err := c.Get(ctx, client.ObjectKeyFromObject(task), &running); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.Spec.Workload.Template.Spec.Affinity, running.Spec.Workload.Template.Spec.Affinity) {
		t.Fatal("description change moved running Task")
	}
	// An explicit resume has no candidates and must not drop the old constraint.
	running.Spec.Suspended = true
	if err := c.Update(ctx, &running); err != nil {
		t.Fatal(err)
	}
	if _, err := r.reconcileTaskInNamespace(ctx, job, template, "default", logr.Discard()); err == nil {
		t.Fatal("resume without candidates succeeded")
	}
	var blocked v1alpha1.Task
	if err := c.Get(ctx, client.ObjectKeyFromObject(task), &blocked); err != nil {
		t.Fatal(err)
	}
	if !blocked.Spec.Suspended || !reflect.DeepEqual(blocked.Spec.Workload.Template.Spec.Affinity, saved.Spec.Workload.Template.Spec.Affinity) {
		t.Fatal("failed resume changed placement")
	}
}
