package job

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/go-logr/logr"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	taskapi "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/api"
	raykubernetes "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodeplacement"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestUniversalPodJobPlacementUsesExplicitEnabledDockerNode(t *testing.T) {
	template := v1alpha1.JobTaskTemplate{Name: "worker", TaskSpec: v1alpha1.TaskSpec{Role: "worker", Runtime: v1alpha1.TaskRuntimeSpec{Kind: "Docker"}, Workload: v1alpha1.TaskWorkloadSpec{Kind: "rlinf.io/universal-pod", Version: "v1", Carrier: v1alpha1.TaskWorkloadCarrier{Type: "rlinf.io/universal-pod", Version: "v1", Parameters: ext.JSON{Raw: []byte(`{"replicas":1}`)}}, Template: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "main", Image: "local:test"}}}}}}}
	cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster", UID: "cluster"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "rlark-lab", ManagementMode: v1alpha1.ClusterManagementModeNodeOnly}}
	n := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "rlark-lab", UID: "node", OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name, UID: cluster.UID}}}, Spec: v1alpha1.NodeSpec{Identity: v1alpha1.NodeIdentity{ID: "machine", Tenant: "tenant"}, Runtime: v1alpha1.NodeRuntimeReference{Type: v1alpha1.AgentTypeDocker}}, Status: v1alpha1.NodeStatus{NodeServiceSessionID: "session", AgentService: &v1alpha1.NodeAgentService{ExecutionSupported: true, ExecutionReason: "UniversalPodDockerPreview", SessionID: "session", ReceivedAt: metav1.NewTime(time.Now())}}}
	tenant.SetIdentity(n, "tenant", "", "")
	tenant.SetIdentity(cluster, "tenant", "", "")
	job := &v1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job", UID: "job"}, Spec: v1alpha1.JobSpec{Tasks: []v1alpha1.JobTaskTemplate{template}}}
	tenant.SetIdentity(job, "tenant", "", "")
	scheme := jobTestScheme(t)
	c := jobTestClientBuilder(scheme).WithObjects(n, cluster).Build()
	r := &Reconciler{Client: c, Scheme: scheme}
	task, err := r.reconcileTaskInNamespace(context.Background(), job, template, n.Namespace, logr.Discard(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if task.Spec.Workload.Template.Spec.NodeName != n.Name {
		t.Fatal("Docker Task has no explicit node")
	}
	if task.Annotations[v1alpha1.RayRoleAnnotation] != "" {
		t.Fatal("container workload acquired Ray execution metadata")
	}
	if len(task.Spec.Environments) != 0 {
		t.Fatal("container workload acquired implicit SSH/network environments")
	}
	t.Run("preflight and dispatch require one matching Docker node", func(t *testing.T) {
		first := n.DeepCopy()
		first.Status.ObservedNodeLabels = map[string]string{"pool": "workers"}
		second := first.DeepCopy()
		second.Name, second.UID, second.Spec.Identity.ID = "second", "second", "second"
		management := clientset.NewSimpleClientset(first, second, cluster)
		dispatch := &Reconciler{Client: jobTestClientBuilder(scheme).WithObjects(first, second, cluster).Build(), Scheme: scheme}
		candidate := job.DeepCopy()
		task := &candidate.Spec.Tasks[0]
		for _, selector := range []map[string]string{nil, {"pool": "workers"}} {
			task.Placement.NodeSelector = selector
			preflight := nodeplacement.ValidateJob(t.Context(), management, candidate)
			_, compile := dispatch.compileTaskPlacement(t.Context(), candidate, *task, n.Namespace, nil)
			for _, err := range []error{preflight, compile} {
				var placement *nodeplacement.JobPlacementError
				if !errors.As(err, &placement) || placement.Reason != "ambiguousDockerNode" || placement.Matched != 2 {
					t.Fatalf("expected ambiguity, got %v", err)
				}
			}
		}
		task.Workload.Template.Spec.NodeName = second.Name
		if err := nodeplacement.ValidateJob(t.Context(), management, candidate); err != nil {
			t.Fatal(err)
		}
		selected, err := dispatch.compileTaskPlacement(t.Context(), candidate, *task, n.Namespace, nil)
		if err != nil || selected.Workload.Template.Spec.NodeName != second.Name {
			t.Fatalf("narrowed placement: %v", err)
		}
	})
	t.Run("grant cannot change Docker tenant", func(t *testing.T) {
		foreign := job.DeepCopy()
		tenant.SetIdentity(foreign, "other", "", "")
		selector := map[string]string{"pool": "workers"}
		foreign.Spec.Tasks[0].Placement.NodeSelector = selector
		node := n.DeepCopy()
		node.Status.ObservedNodeLabels = selector
		grants := NodeGrants{node.Name: true}
		if err := nodeplacement.ValidateJobWithGrants(t.Context(), clientset.NewSimpleClientset(node, cluster), foreign, grants); err == nil {
			t.Error("preflight accepted a foreign Docker node")
		}
		if _, err := r.taskCandidates(t.Context(), &template, tenant.IDOf(foreign), grants); err == nil {
			t.Error("dispatch selected a foreign Docker node")
		}
	})
	current := n.DeepCopy()
	current.Status.AgentService.ExecutionSupported = false
	if err := c.Update(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	if _, err := r.taskCandidates(context.Background(), &template, "tenant", nil); err == nil {
		t.Fatal("disabled node remained candidate")
	}
}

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
	task, err := r.reconcileTaskInNamespace(ctx, job, template, "default", logr.Discard(), nil)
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
	task, err := r.reconcileTaskInNamespace(ctx, job, template, "default", logr.Discard(), nil)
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
	if _, err := r.reconcileTaskInNamespace(ctx, job, template, "default", logr.Discard(), nil); err == nil {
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

type testNodeAllocations struct {
	grants NodeGrants
	err    error
}

func (a *testNodeAllocations) WithNodeAllocations(_ context.Context, _ string, dispatch func(NodeGrants) error) error {
	if a.err != nil {
		return a.err
	}
	return dispatch(a.grants)
}
func TestTenantDispatchUsesCurrentAllocationAndRecovers(t *testing.T) {
	ctx := context.Background()
	template := rayTaskTemplate(t, "worker", false, nil, "")
	job := &v1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "training", UID: "job"}, Spec: v1alpha1.JobSpec{Tasks: []v1alpha1.JobTaskTemplate{template}}}
	job.Status.Tasks = []v1alpha1.JobTaskStatus{{Name: template.Name}}
	tenant.SetIdentity(job, "te-a", "u-1", "alice")
	r, c := reconcilerWithDefaultPlacement(t, nil)
	var nodes v1alpha1.NodeList
	if err := c.List(ctx, &nodes); err != nil || len(nodes.Items) != 1 {
		t.Fatalf("nodes: %v %v", nodes.Items, err)
	}
	granted := &testNodeAllocations{err: errors.New("allocation service unavailable")}
	r.NodeAllocations = granted
	if _, err := r.dispatchTasks(ctx, job, logr.Discard()); !errors.Is(err, granted.err) {
		t.Fatalf("dispatch during outage: %v", err)
	}
	granted.err = nil
	if _, err := r.dispatchTasks(ctx, job, logr.Discard()); err == nil {
		t.Fatal("scheduled without grant")
	}
	granted.grants = NodeGrants{nodes.Items[0].Name: true}
	if _, err := r.dispatchTasks(ctx, job, logr.Discard()); err != nil {
		t.Fatal(err)
	}
	var tasks v1alpha1.TaskList
	if err := c.List(ctx, &tasks); err != nil || len(tasks.Items) != 1 || tenant.IDOf(&tasks.Items[0]) != "te-a" {
		t.Fatalf("tasks=%v err=%v", tasks.Items, err)
	}
	if granted.grants.allows("te-a", &nodes.Items[0], 2) {
		t.Fatal("ambiguous allocation accepted")
	}
	if (NodeGrants{nodes.Items[0].Name: false}).allows(tenant.DefaultID, &nodes.Items[0], 1) {
		t.Fatal("foreign exclusive allocation did not fence the owning tenant")
	}
}

func TestDefaultTenantDispatchAfterReleaseAndReallocation(t *testing.T) {
	ctx := t.Context()
	template := rayTaskTemplate(t, "worker", false, nil, "")
	job := &v1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "training", UID: "job"}, Spec: v1alpha1.JobSpec{Tasks: []v1alpha1.JobTaskTemplate{template}}}
	tenant.SetIdentity(job, tenant.DefaultID, "u-user", "user")
	job.Status.Tasks = []v1alpha1.JobTaskStatus{{Name: template.Name}}
	r, c := reconcilerWithDefaultPlacement(t, nil)
	reader := &testNodeAllocations{}
	r.NodeAllocations = reader
	for _, grants := range []NodeGrants{nil, {}, {"node": false}} {
		reader.grants = grants
		if _, err := r.dispatchTasks(ctx, job, logr.Discard()); err == nil {
			t.Fatalf("dispatched without a grant: %v", grants)
		}
		var tasks v1alpha1.TaskList
		if err := c.List(ctx, &tasks); err != nil || len(tasks.Items) != 0 {
			t.Fatalf("tasks=%v err=%v", tasks.Items, err)
		}
	}
	reader.grants = NodeGrants{"node": true}
	if _, err := r.dispatchTasks(ctx, job, logr.Discard()); err != nil {
		t.Fatal(err)
	}
	var tasks v1alpha1.TaskList
	if err := c.List(ctx, &tasks); err != nil || len(tasks.Items) != 1 {
		t.Fatalf("tasks=%v err=%v", tasks.Items, err)
	}
}
