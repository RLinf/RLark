package task

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"testing"

	generatedfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	executionruntime "github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/workload"
	adapter "github.com/rlinf/rlark/apps/rlark/pkg/execution/workload/universalpod"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	corev1 "k8s.io/api/core/v1"
	ext "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clienttesting "k8s.io/client-go/testing"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/yaml"
)

func universalPodFixture() (*api.Task, *api.Cluster, *api.Node) {
	cluster := &api.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-c", UID: "cluster-uid"}, Spec: api.ClusterSpec{AgentNamespace: "rlark-c", ManagementMode: api.ClusterManagementModeNodeOnly}}
	tenant.SetIdentity(cluster, "tenant-a", "", "")
	node := &api.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "rlark-c", Name: "node-a", UID: "node-uid", OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name, UID: cluster.UID}}}, Spec: api.NodeSpec{Identity: api.NodeIdentity{ID: "node-business-id", Tenant: "tenant-a"}, Runtime: api.NodeRuntimeReference{Type: api.AgentTypeDocker}}}
	tenant.SetIdentity(node, "tenant-a", "", "")
	node.Status.NodeServiceSessionID = "session"
	node.Status.AgentService = &api.NodeAgentService{SessionID: "session", ExecutionSupported: true, ExecutionReason: "UniversalPodDockerPreview", ReceivedAt: metav1.Now()}
	task := &api.Task{ObjectMeta: metav1.ObjectMeta{Namespace: "rlark-c", Name: "demo", UID: "task-uid", Generation: 1}, Spec: api.TaskSpec{Role: "worker", Runtime: api.TaskRuntimeSpec{Kind: "Docker"}, Workload: api.TaskWorkloadSpec{Kind: "rlinf.io/universal-pod", Version: "v1", Carrier: api.TaskWorkloadCarrier{Type: "rlinf.io/universal-pod", Version: "v1", Parameters: ext.JSON{Raw: []byte(`{"replicas":2}`)}}, Template: &corev1.PodTemplateSpec{Spec: corev1.PodSpec{NodeName: "node-a", Containers: []corev1.Container{{Name: "main", Image: "busybox"}, {Name: "sidecar", Image: "busybox"}}}}}}}
	tenant.SetIdentity(task, "tenant-a", "", "")
	task.Spec.Workload.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{{ContainerPort: 8080}}
	return task, cluster, node
}

func TestUniversalPodDocumentedExample(t *testing.T) {
	data, err := os.ReadFile("../../../docs/examples/universalpod-task.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var task api.Task
	if err := yaml.UnmarshalStrict(data, &task); err != nil {
		t.Fatal(err)
	}
	task.UID = "example-task-uid"
	task.Generation = 1
	snapshot, err := decodeUniversalPodTask(&task)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := (&adapter.Adapter{}).Compile(context.Background(), workload.CompileRequest{Task: snapshot, Runtime: executionruntime.Info{ID: snapshot.RuntimeSelector.ID, Kind: snapshot.RuntimeSelector.Kind}})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Objects) != 2 {
		t.Fatal("example does not compile into two groups")
	}
}

// memoryUnitAPI adds object identity and finalizer retention to the generated
// fake. Real generation, CAS and status isolation are exercised by envtest.
func memoryUnitAPI(t *testing.T) *generatedfake.Clientset {
	t.Helper()
	c := generatedfake.NewSimpleClientset()
	serial := 0
	c.PrependReactor("create", "universalpods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		p := action.(clienttesting.CreateAction).GetObject().(*api.UniversalPod)
		serial++
		p.UID = types.UID(fmt.Sprintf("unit-%d", serial))
		p.ResourceVersion = strconv.Itoa(serial)
		p.Generation = 1
		return false, nil, nil
	})
	c.PrependReactor("update", "universalpods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		p := action.(clienttesting.UpdateAction).GetObject().(*api.UniversalPod)
		old, err := c.Tracker().Get(schema.GroupVersionResource{Group: api.GroupVersion.Group, Version: api.GroupVersion.Version, Resource: "universalpods"}, p.Namespace, p.Name)
		if err != nil {
			return true, nil, err
		}
		before := old.(*api.UniversalPod)
		if !reflect.DeepEqual(before.Spec, p.Spec) {
			p.Generation = before.Generation + 1
		}
		serial++
		p.ResourceVersion = strconv.Itoa(serial)
		return false, nil, nil
	})
	c.PrependReactor("delete", "universalpods", func(action clienttesting.Action) (bool, runtime.Object, error) {
		a := action.(clienttesting.DeleteAction)
		gvr := action.GetResource()
		old, err := c.Tracker().Get(gvr, a.GetNamespace(), a.GetName())
		if err != nil {
			return true, nil, err
		}
		p := old.(*api.UniversalPod).DeepCopy()
		if !p.Spec.Execution.Stopped || len(p.Finalizers) == 0 {
			return false, nil, nil
		}
		now := metav1.Now()
		p.DeletionTimestamp = &now
		serial++
		p.ResourceVersion = strconv.Itoa(serial)
		return true, nil, c.Tracker().Update(gvr, p, p.Namespace)
	})
	return c
}

func TestUniversalPodScaleDownRetainsCompletedReplica(t *testing.T) {
	ctx := t.Context()
	task, cluster, node := universalPodFixture()
	s := runtime.NewScheme()
	if err := api.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&api.Task{}).WithObjects(task, cluster, node).Build()
	store, err := universalpod.NewStore(memoryUnitAPI(t))
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: c, Scheme: s, UniversalPods: store}
	key := client.ObjectKeyFromObject(task)
	reconcile := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	reconcile()
	pods, err := store.List(ctx, task.Namespace)
	if err != nil || len(pods) != 2 {
		t.Fatalf("initial replicas: %v %+v", err, pods)
	}
	for i := range pods {
		p := &pods[i]
		o := &api.UniversalPodObservation{ObjectUID: string(p.UID), ObservedGeneration: p.Generation, ExecutionID: p.Spec.Execution.ID, Version: p.Spec.Execution.Version, ReceivedAt: metav1.Now(), Phase: api.PodPhaseRunning}
		if p.Spec.Unit == "replica-0" {
			o.Phase, o.Terminal = api.PodPhaseSucceeded, true
		}
		p.Status.Observation = o
		if _, err := store.UpdateStatus(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Get(ctx, key, task); err != nil {
		t.Fatal(err)
	}
	task.Spec.Workload.Carrier.Parameters.Raw = []byte(`{"replicas":1}`)
	task.Generation++
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		reconcile()
	}
	for _, old := range pods {
		p, err := store.Get(ctx, old.Namespace, old.Name)
		if err != nil {
			t.Fatal(err)
		}
		if old.Spec.Unit == "replica-0" {
			if !reflect.DeepEqual(p.Spec, old.Spec) || !universalpod.CurrentObservation(p) || !universalpod.TerminalRun(p) {
				t.Fatal("completed replica changed")
			}
		} else if !p.Spec.Execution.Stopped || p.DeletionTimestamp.IsZero() {
			t.Fatal("running surplus replica not stopped")
		}
	}
}

func TestUniversalPodControlLifecycle(t *testing.T) {
	ctx := context.Background()
	task, cluster, node := universalPodFixture()
	s := runtime.NewScheme()
	if err := api.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&api.Task{}).WithObjects(task, cluster, node).Build()
	units := memoryUnitAPI(t)
	store, err := universalpod.NewStore(units)
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: c, Scheme: s, UniversalPods: store}
	key := types.NamespacedName{Namespace: task.Namespace, Name: task.Name}
	reconcile := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	getTask := func() {
		t.Helper()
		if err := c.Get(ctx, key, task); err != nil {
			t.Fatal(err)
		}
	}
	list := func() []api.UniversalPod {
		t.Helper()
		pods, err := store.List(ctx, task.Namespace)
		if err != nil {
			t.Fatal(err)
		}
		return pods
	}
	reconcile()
	first := list()
	if len(first) != 2 {
		t.Fatalf("expected two groups, got %d", len(first))
	}
	for _, p := range first {
		if len(p.Spec.Template.Spec.Containers) != 2 || p.Spec.Node.NodeUID != string(node.UID) || tenant.IDOf(&p) != "tenant-a" {
			t.Fatalf("incomplete group: %+v", p.Spec)
		}
	}
	// A fresh reconciler repairs from API state, not a process-local cache.
	r = &Reconciler{Client: c, Scheme: s, UniversalPods: store}
	reconcile()
	if !reflect.DeepEqual(first, list()) {
		t.Fatal("steady-state reconcile mutated UniversalPods")
	}
	getTask()
	if task.Status.Phase != api.TaskPhasePending || task.Status.ObservedGeneration != task.Generation {
		t.Fatalf("creation fabricated execution: %+v", task.Status)
	}
	for i := range first {
		p := first[i].DeepCopy()
		p.Status.Observation = &api.UniversalPodObservation{ObjectUID: string(p.UID), ObservedGeneration: p.Generation, ExecutionID: p.Spec.Execution.ID, Version: p.Spec.Execution.Version, ReceivedAt: metav1.Now(), Phase: api.PodPhaseRunning}
		if _, err := store.UpdateStatus(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	reconcile()
	getTask()
	if task.Status.Phase != api.TaskPhaseRunning {
		t.Fatalf("matching aggregate observation not published: %+v", task.Status)
	}
	task.Spec.Workload.Template.Spec.Containers[0].Image = "busybox:1.37"
	task.Generation++
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	reconcile()
	updated := list()
	for _, p := range updated {
		if p.Spec.Execution.Version != 2 || p.Spec.Template.Spec.Containers[0].Image != "busybox:1.37" {
			t.Fatal("template update not persisted")
		}
	}
	getTask()
	if task.Status.Phase != api.TaskPhasePending {
		t.Fatal("template update retained stale running state")
	}
	getTask()
	task.Spec.Workload.Carrier.Parameters.Raw = []byte(`{"replicas":1}`)
	task.Generation++
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	reconcile()
	stopping := 0
	for _, p := range list() {
		if p.Spec.Execution.Stopped {
			stopping++
			if p.DeletionTimestamp.IsZero() || len(p.Finalizers) == 0 {
				t.Fatal("scale-down did not retain cleanup evidence")
			}
		}
	}
	if stopping != 1 {
		t.Fatalf("expected one scale-down target, got %d", stopping)
	}
	getTask()
	task.Spec.Suspended = true
	task.Generation++
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		reconcile()
	}
	getTask()
	if task.Status.Phase == api.TaskPhaseStopped {
		t.Fatal("absence was inferred without runtime evidence")
	}
	for _, p := range list() {
		if len(p.Finalizers) == 0 {
			t.Fatal("suspension lost cleanup target")
		}
	}
}

func TestUniversalPodPlacementDeniesUnprovenBindings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*api.Task, *api.Cluster, *api.Node)
	}{
		{"tenant", func(_ *api.Task, _ *api.Cluster, n *api.Node) { n.Spec.Identity.Tenant = "other" }},
		{"cluster-agent", func(_ *api.Task, c *api.Cluster, _ *api.Node) {
			c.Spec.ManagementMode = api.ClusterManagementModeClusterAgent
		}},
		{"ownership", func(_ *api.Task, _ *api.Cluster, n *api.Node) { n.OwnerReferences = nil }},
		{"disabled", func(_ *api.Task, _ *api.Cluster, n *api.Node) { n.Status.AgentService.ExecutionSupported = false }},
		{"unobserved-label", func(t *api.Task, _ *api.Cluster, n *api.Node) {
			n.Spec.NodeLabels = map[string]string{"zone": "new"}
			n.Status.ObservedNodeLabels = map[string]string{"zone": "old"}
			t.Spec.Workload.Template.Spec.NodeSelector = map[string]string{"zone": "new"}
		}},
		{"cordoned", func(_ *api.Task, _ *api.Cluster, n *api.Node) { n.Spec.Unschedulable = true }},
		{"raw", func(_ *api.Task, _ *api.Cluster, n *api.Node) { n.Spec.Runtime.Type = api.AgentTypeRaw }},
		{"no-explicit-node", func(t *api.Task, _ *api.Cluster, _ *api.Node) { t.Spec.Workload.Template.Spec.NodeName = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task, cluster, node := universalPodFixture()
			tc.mutate(task, cluster, node)
			s := runtime.NewScheme()
			if err := api.AddToScheme(s); err != nil {
				t.Fatal(err)
			}
			c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&api.Task{}).WithObjects(task, cluster, node).Build()
			store, err := universalpod.NewStore(memoryUnitAPI(t))
			if err != nil {
				t.Fatal(err)
			}
			r := &Reconciler{Client: c, Scheme: s, UniversalPods: store}
			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(task)}); err == nil {
				t.Fatal("invalid binding accepted")
			}
			pods, err := store.List(context.Background(), task.Namespace)
			if err != nil {
				t.Fatal(err)
			}
			if len(pods) != 0 {
				t.Fatal("invalid binding persisted execution")
			}
		})
	}
}

func TestUniversalPodFailedListDoesNotMeanAbsence(t *testing.T) {
	task, cluster, node := universalPodFixture()
	s := runtime.NewScheme()
	if err := api.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&api.Task{}).WithObjects(task, cluster, node).Build()
	units := memoryUnitAPI(t)
	store, err := universalpod.NewStore(units)
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: c, Scheme: s, UniversalPods: store}
	key := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(task)}
	want := errors.New("management API unavailable")
	failing := true
	units.PrependReactor("list", "universalpods", func(clienttesting.Action) (bool, runtime.Object, error) {
		if failing {
			return true, nil, want
		}
		return false, nil, nil
	})
	if _, err := r.Reconcile(context.Background(), key); !errors.Is(err, want) {
		t.Fatalf("list error lost: %v", err)
	}
	failing = false
	if _, err := r.Reconcile(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	pods, err := store.List(context.Background(), task.Namespace)
	if err != nil || len(pods) != 2 {
		t.Fatalf("recovery failed: %v, %d", err, len(pods))
	}
}

func TestUniversalPodDeletionUsesFrozenIdentity(t *testing.T) {
	ctx := context.Background()
	task, cluster, node := universalPodFixture()
	s := runtime.NewScheme()
	if err := api.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&api.Task{}).WithObjects(task, cluster, node).Build()
	store, err := universalpod.NewStore(memoryUnitAPI(t))
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: c, Scheme: s, UniversalPods: store}
	key := client.ObjectKeyFromObject(task)
	request := ctrl.Request{NamespacedName: key}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	before, err := store.List(ctx, task.Namespace)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, task); err != nil {
		t.Fatal(err)
	}
	// Neither runtime selector edits nor undecodable templates grant migration.
	task.Spec.Runtime.Kind = "Raw"
	task.Spec.Runtime.Name = "different"
	task.Spec.Workload.Template = nil
	task.Generation++
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	after, err := store.List(ctx, task.Namespace)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("selector edit mutated existing execution")
	}
	if err := c.Delete(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, task); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, task); err != nil {
		t.Fatal("Task removed before runtime cleanup", err)
	}
	after, err = store.List(ctx, task.Namespace)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 2 {
		t.Fatal("cleanup lost units")
	}
	for _, pod := range after {
		if !pod.Spec.Execution.Stopped || pod.DeletionTimestamp.IsZero() || len(pod.Finalizers) == 0 {
			t.Fatalf("deletion did not preserve pending backend cleanup: %+v", pod)
		}
	}
}
