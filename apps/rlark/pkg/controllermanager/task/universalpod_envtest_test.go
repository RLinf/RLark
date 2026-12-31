package task

import (
	"context"
	"testing"
	"time"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/testutil/envtest"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
)

func TestUniversalPodControlAgainstAPIServer(t *testing.T) {
	cfg := envtest.Start(t)
	scheme := envtest.Scheme(t)
	ctx := context.Background()
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	typed, err := versioned.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	store, err := universalpod.NewStore(typed)
	if err != nil {
		t.Fatal(err)
	}
	task, cluster, node := universalPodFixture()
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: task.Namespace}}); err != nil {
		t.Fatal(err)
	}
	cluster.UID = ""
	if err := c.Create(ctx, cluster); err != nil {
		t.Fatal(err)
	}
	node.UID = ""
	node.OwnerReferences[0].UID = cluster.UID
	nodeStatus := node.Status
	if err := c.Create(ctx, node); err != nil {
		t.Fatal(err)
	}
	node.Status = nodeStatus
	if err := c.Status().Update(ctx, node); err != nil {
		t.Fatal(err)
	}
	task.UID = ""
	task.Generation = 0
	if err := c.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: c, Scheme: scheme, UniversalPods: store}
	request := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(task)}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	pods, err := store.List(ctx, task.Namespace)
	if err != nil || len(pods) != 2 {
		t.Fatalf("expansion: %d %v", len(pods), err)
	}
	p := pods[0].DeepCopy()
	if p.UID == "" || p.Generation != 1 || len(p.Spec.Template.Spec.Containers) != 2 {
		t.Fatalf("invalid persisted group: %+v", p)
	}
	if p.Spec.Template.Spec.Containers[0].Ports[0].Protocol != corev1.ProtocolTCP {
		t.Fatal("CRD default did not apply")
	}
	if _, err := r.Reconcile(ctx, request); err != nil {
		t.Fatal(err)
	}
	steady, err := store.Get(ctx, p.Namespace, p.Name)
	if err != nil {
		t.Fatal(err)
	}
	if steady.ResourceVersion != p.ResourceVersion {
		t.Fatal("API defaults caused a desired-state write loop")
	}
	// Status subresource must not modify desired state or generation.
	p.Spec.Template.Spec.Containers[0].Image = "must-not-write-spec"
	p.Status.Observation = &api.UniversalPodObservation{ObjectUID: string(p.UID), ObservedGeneration: p.Generation, ExecutionID: p.Spec.Execution.ID, Version: p.Spec.Execution.Version, ReceivedAt: metav1.Now(), Phase: api.PodPhase("Pending")}
	if _, err := typed.RlinfV1alpha1().UniversalPods(p.Namespace).UpdateStatus(ctx, p, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	actual, err := store.Get(ctx, p.Namespace, p.Name)
	if err != nil {
		t.Fatal(err)
	}
	if actual.Generation != p.Generation || actual.Spec.Template.Spec.Containers[0].Image == "must-not-write-spec" {
		t.Fatal("status write changed desired state")
	}
	stale := actual.DeepCopy()
	next := actual.DeepCopy()
	next.Spec.Execution.Stopped = true
	next.Spec.Execution.Version++
	updated, err := store.Update(ctx, next)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Generation != actual.Generation+1 || universalpod.CurrentObservation(updated) {
		t.Fatal("Spec update did not invalidate prior observation")
	}
	stale.Spec.Execution.Stopped = true
	stale.Spec.Execution.Version++
	if _, err := typed.RlinfV1alpha1().UniversalPods(stale.Namespace).Update(ctx, stale, metav1.UpdateOptions{}); !apierrors.IsConflict(err) {
		t.Fatalf("stale API update should conflict: %v", err)
	}
	if err := store.Delete(ctx, updated); err != nil {
		t.Fatal(err)
	}
	retained, err := store.Get(ctx, p.Namespace, p.Name)
	if err != nil {
		t.Fatal(err)
	}
	if retained.DeletionTimestamp.IsZero() || len(retained.Finalizers) == 0 || universalpod.CleanupConfirmed(retained) {
		t.Fatal("deletion bypassed absence confirmation")
	}
}

func TestUniversalPodManagerWatches(t *testing.T) {
	cfg := envtest.Start(t)
	scheme := envtest.Scheme(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := ctrl.NewManager(cfg, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}, HealthProbeBindAddress: "0"})
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: mgr.GetClient(), Scheme: scheme}
	if err := r.SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("manager stopped: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("manager did not stop")
		}
	})
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		t.Fatal("cache did not synchronize")
	}
	task, cluster, node := universalPodFixture()
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: task.Namespace}}); err != nil {
		t.Fatal(err)
	}
	cluster.UID = ""
	if err := c.Create(ctx, cluster); err != nil {
		t.Fatal(err)
	}
	node.UID = ""
	node.OwnerReferences[0].UID = cluster.UID
	nodeStatus := node.Status
	if err := c.Create(ctx, node); err != nil {
		t.Fatal(err)
	}
	node.Status = nodeStatus
	if err := c.Status().Update(ctx, node); err != nil {
		t.Fatal(err)
	}
	task.UID = ""
	task.Generation = 0
	if err := c.Create(ctx, task); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(task)
	if err := wait.PollUntilContextTimeout(ctx, 20*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		var pods api.UniversalPodList
		if err := c.List(ctx, &pods, client.InNamespace(task.Namespace)); err != nil {
			return false, err
		}
		if len(pods.Items) != 2 {
			return false, nil
		}
		if err := c.Get(ctx, key, task); err != nil {
			return false, err
		}
		return task.Status.Phase == api.TaskPhasePending, nil
	}); err != nil {
		t.Fatal("Task watch did not persist groups", err)
	}
	// Synthetic matching status verifies the child watch, not Docker execution.
	var pods api.UniversalPodList
	if err := c.List(ctx, &pods, client.InNamespace(task.Namespace)); err != nil {
		t.Fatal(err)
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		p.Status.Observation = &api.UniversalPodObservation{ObjectUID: string(p.UID), ObservedGeneration: p.Generation, ExecutionID: p.Spec.Execution.ID, Version: p.Spec.Execution.Version, ReceivedAt: metav1.Now(), Phase: api.PodPhase("Running")}
		if err := c.Status().Update(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	if err := wait.PollUntilContextTimeout(ctx, 20*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		if err := c.Get(ctx, key, task); err != nil {
			return false, err
		}
		return task.Status.Phase == api.TaskPhaseRunning, nil
	}); err != nil {
		t.Fatal("UniversalPod watch did not wake Task", err)
	}
}
