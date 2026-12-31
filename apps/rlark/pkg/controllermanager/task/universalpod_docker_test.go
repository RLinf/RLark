package task

import (
	"context"
	"os"
	"testing"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/node/docker"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// This acceptance joins the real Task Host and Docker Driver through the typed
// store. Server transport and management API CAS require separate acceptance.
func TestUniversalPodDockerTaskStopStart(t *testing.T) {
	endpoint, image := os.Getenv("RLARK_TEST_DOCKER_ENDPOINT"), os.Getenv("RLARK_TEST_DOCKER_IMAGE")
	if endpoint == "" {
		t.Skip("real Docker acceptance is opt-in")
	}
	if image == "" {
		t.Fatal("local Docker image required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	task, cluster, n := universalPodFixture()
	task.UID = types.UID("docker-" + time.Now().Format("20060102150405.000000000"))
	task.Spec.Workload.Carrier.Parameters.Raw = []byte(`{"replicas":1}`)
	task.Spec.Workload.Template.Spec = corev1.PodSpec{NodeName: n.Name, RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{Name: "main", Image: image, Command: []string{"/bin/sh", "-c"}, Args: []string{"sleep 30"}}}}
	scheme := runtime.NewScheme()
	if err := api.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&api.Task{}).WithObjects(task, cluster, n).Build()
	store, err := universalpod.NewStore(memoryUnitAPI(t))
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Client: c, Scheme: scheme, UniversalPods: store}
	engine, err := docker.NewClient(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	driver := &docker.Driver{Engine: engine, OwnerToken: string(task.UID)}
	var created []*api.UniversalPod
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, p := range created {
			p.Spec.Execution.Stopped = true
			if _, err := driver.Reconcile(cleanupCtx, p); err != nil {
				t.Error(err)
			}
		}
	})
	reconcile := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(task)}); err != nil {
			t.Fatal(err)
		}
	}
	publish := func(p *api.UniversalPod) {
		t.Helper()
		o, err := driver.Reconcile(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		o.ReceivedAt = metav1.Now()
		p.Status.Observation = &o
		if _, err := store.UpdateStatus(ctx, p); err != nil {
			t.Fatal(err)
		}
	}
	reconcile()
	pods, err := store.List(ctx, task.Namespace)
	if err != nil || len(pods) != 1 {
		t.Fatalf("compile: %v %+v", err, pods)
	}
	first := pods[0].DeepCopy()
	created = append(created, first.DeepCopy())
	publish(first)
	reconcile()
	if err := c.Get(ctx, client.ObjectKeyFromObject(task), task); err != nil {
		t.Fatal(err)
	}
	if task.Status.Phase != api.TaskPhaseRunning {
		t.Fatalf("Engine Running not aggregated: %+v", task.Status)
	}
	task.Spec.Suspended = true
	task.Generation++
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	reconcile()
	stopped, err := store.Get(ctx, first.Namespace, first.Name)
	if err != nil {
		t.Fatal(err)
	}
	if !stopped.Spec.Execution.Stopped {
		t.Fatal("missing cleanup intent")
	}
	publish(stopped)
	// Fake deletion retention does not emulate API-server finalizer removal;
	// explicitly drive the production cleanup and delete the finalizer-free CR.
	for i := 0; i < 3; i++ {
		reconcile()
	}
	remaining, err := store.Get(ctx, first.Namespace, first.Name)
	if err == nil && len(remaining.Finalizers) == 0 {
		if err := store.Delete(ctx, remaining); err != nil {
			t.Fatal(err)
		}
	}
	reconcile()
	if err := c.Get(ctx, client.ObjectKeyFromObject(task), task); err != nil {
		t.Fatal(err)
	}
	if task.Status.Phase != api.TaskPhaseStopped {
		t.Fatalf("cleanup did not stop Task: %+v", task.Status)
	}
	task.Spec.Suspended = false
	task.Spec.Workload.Template.Spec.Containers[0].Args = []string{"sleep 2; exit 7"}
	task.Generation++
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	reconcile()
	pods, err = store.List(ctx, task.Namespace)
	if err != nil || len(pods) != 1 {
		t.Fatalf("resume: %v %+v", err, pods)
	}
	second := pods[0].DeepCopy()
	created = append(created, second.DeepCopy())
	if second.Spec.Execution.ID == first.Spec.Execution.ID || second.UID == first.UID {
		t.Fatal("explicit start reused old execution")
	}
	publish(second)
	reconcile()
	// A template conflict blocks helper. Only main contributes terminal evidence.
	if err := c.Get(ctx, client.ObjectKeyFromObject(task), task); err != nil {
		t.Fatal(err)
	}
	main := task.Spec.Workload.Template.Spec.Containers[0]
	main.Args = []string{"exit 0"}
	helper := main
	helper.Name = "helper"
	task.Spec.Workload.Template.Spec.Containers = []corev1.Container{main, helper}
	task.Generation++
	if err := c.Update(ctx, task); err != nil {
		t.Fatal(err)
	}
	reconcile()
	get := func() *api.UniversalPod {
		t.Helper()
		p, err := store.Get(ctx, second.Namespace, second.Name)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	for {
		p := get()
		publish(p)
		if p.Status.Observation.Terminal {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	for i := range 3 {
		if i > 0 {
			// Simulate an elapsed observation window without a minute-long sleep.
			p := get()
			p.Status.Observation.ReceivedAt = metav1.NewTime(time.Now().Add(-61 * time.Second))
			if _, err := store.UpdateStatus(ctx, p); err != nil {
				t.Fatal(err)
			}
			publish(get())
		}
		reconcile()
		if err := c.Get(ctx, client.ObjectKeyFromObject(task), task); err != nil {
			t.Fatal(err)
		}
		o := get().Status.Observation
		if task.Status.Phase != api.TaskPhaseFailed || time.Since(o.ReceivedAt.Time) > time.Minute || o.Reason != "TerminalConfigurationConflict" || len(o.Members) != 1 || o.Members[0].ID != second.Status.Observation.Members[0].ID || o.Members[0].ExitCode == nil || *o.Members[0].ExitCode != 7 {
			t.Fatalf("pass %d: task=%+v observation=%+v", i, task.Status, o)
		}
	}
}
