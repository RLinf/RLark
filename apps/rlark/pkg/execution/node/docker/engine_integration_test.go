package docker

import (
	"context"
	"os"
	"testing"
	"time"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// Opt-in acceptance uses only uniquely named resources created by this test.
func TestEngineLifecycle(t *testing.T) {
	endpoint := os.Getenv("RLARK_TEST_DOCKER_ENDPOINT")
	if endpoint == "" {
		t.Skip("set RLARK_TEST_DOCKER_ENDPOINT for real Engine acceptance")
	}
	image := os.Getenv("RLARK_TEST_DOCKER_IMAGE")
	if image == "" {
		t.Fatal("RLARK_TEST_DOCKER_IMAGE must name a locally available image")
	}
	engine, err := NewClient(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	controller := true
	uid := types.UID(time.Now().Format("20060102150405.000000000"))
	p := &api.UniversalPod{ObjectMeta: metav1.ObjectMeta{Name: "acceptance", Namespace: "acceptance", UID: uid, Generation: 1, OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Task", Name: "task", UID: "task", Controller: &controller}}}, Spec: api.UniversalPodSpec{Task: api.UniversalPodTaskReference{Namespace: "acceptance", Name: "task", UID: "task", Generation: 1}, Unit: "replica-0", Runtime: api.UniversalPodRuntimeReference{ID: "control-plane/Docker", Kind: "Docker", Workload: "rlinf.io/universal-pod", Version: "v1"}, Node: api.UniversalPodNodeReference{TenantID: "tenant", ClusterID: "cluster", ClusterUID: "cluster-uid", NodeID: "node", NodeUID: "node-uid"}, Execution: api.UniversalPodExecution{ID: "first", Version: 1}, Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: image, Command: []string{"/bin/sh", "-c"}, Args: []string{"exit 0"}}}, RestartPolicy: corev1.RestartPolicyNever}}}}
	d := &Driver{Engine: engine, OwnerToken: string(uid)}
	defaults, err := universalpod.NewTemplateDefaults()
	if err != nil {
		t.Fatal(err)
	}
	p.Spec.Template, err = defaults.Apply(p.Spec.Template)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		p.Spec.Execution.Stopped = true
		if _, e := d.Reconcile(cleanupCtx, p); e != nil {
			t.Errorf("cleanup: %v", e)
		}
	})
	var observation api.UniversalPodObservation
	for {
		observation, err = d.Reconcile(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if observation.Terminal {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	if observation.Phase != api.PodPhaseSucceeded || len(observation.Members) != 1 {
		t.Fatalf("unexpected terminal observation: %+v", observation)
	}
	id := observation.Members[0].ID
	observation.ReceivedAt = metav1.Now()
	p.Status.Observation = &observation
	// A fresh Driver must recover terminal evidence without restarting it.
	d = &Driver{Engine: engine, OwnerToken: string(uid)}
	again, err := d.Reconcile(ctx, p)
	if err != nil || !again.Terminal || again.Members[0].ID != id {
		t.Fatalf("terminal recovery: %+v %v", again, err)
	}
	p.Spec.Execution.Stopped = true
	p.Spec.Execution.Version++
	p.Generation++
	cleaned, err := d.Reconcile(ctx, p)
	if err != nil || !cleaned.Absent || len(cleaned.Members) != 0 {
		t.Fatalf("cleanup: %+v %v", cleaned, err)
	}
	cleaned, err = d.Reconcile(ctx, p)
	if err != nil || !cleaned.Absent {
		t.Fatalf("repeat cleanup: %+v %v", cleaned, err)
	}
	// Explicitly issued new identity produces a distinct backend instance.
	p.Spec.Execution.ID = "second"
	p.Spec.Execution.Stopped = false
	p.Spec.Execution.Version++
	p.Generation++
	p.Status.Observation = nil
	p.Spec.Template.Spec.Containers[0].Args = []string{"sleep 60"}
	next, err := d.Reconcile(ctx, p)
	if err != nil || len(next.Members) != 1 || next.Members[0].ID == id {
		t.Fatalf("new execution: %+v %v", next, err)
	}
	main := p.Spec.Template.Spec.Containers[0]
	main.Args = []string{"exit 0"}
	helper := main
	helper.Name = "helper"
	for _, members := range [][]corev1.Container{{main, helper}, {helper, main}} {
		p.Generation++
		p.Spec.Execution.Version++
		p.Spec.Template.Spec.Containers = members
		conflict, err := d.Reconcile(ctx, p)
		if err != nil || conflict.Reason != "DockerConfigurationConflict" || len(conflict.Members) != 1 || conflict.Members[0].ID != next.Members[0].ID || conflict.Members[0].Phase != api.PodPhaseRunning {
			t.Fatalf("%s first: expected original running member, got %+v %v", members[0].Name, conflict, err)
		}
		if _, err := engine.Inspect(ctx, containerName(p, "helper")); !notFound(err) {
			t.Fatalf("%s first: expected helper to be absent, got %v", members[0].Name, err)
		}
	}
}
