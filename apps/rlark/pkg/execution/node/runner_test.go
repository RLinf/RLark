package node

import (
	"context"
	"errors"
	"testing"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type testAccess struct {
	pod       *api.UniversalPod
	deny      bool
	published []api.UniversalPodObservation
}

func (a *testAccess) List(context.Context) ([]api.UniversalPod, error) {
	return []api.UniversalPod{*a.pod.DeepCopy()}, nil
}
func (a *testAccess) Get(context.Context, string) (*api.UniversalPod, error) {
	if a.deny {
		return nil, errors.New("session revoked")
	}
	return a.pod.DeepCopy(), nil
}
func (a *testAccess) Publish(_ context.Context, _ string, o api.UniversalPodObservation) error {
	a.published = append(a.published, o)
	return nil
}

type testDriver struct {
	calls int
	fail  bool
}

func (d *testDriver) Reconcile(_ context.Context, p *api.UniversalPod) (api.UniversalPodObservation, error) {
	d.calls++
	if d.fail {
		return api.UniversalPodObservation{}, errors.New("sensitive engine data")
	}
	return api.UniversalPodObservation{ObjectUID: string(p.UID), ObservedGeneration: p.Generation, ExecutionID: p.Spec.Execution.ID, Version: p.Spec.Execution.Version, Phase: api.PodPhaseRunning}, nil
}

func TestRunnerReauthorizesAndPublishesSafeFailure(t *testing.T) {
	controller := true
	p := &api.UniversalPod{ObjectMeta: metav1.ObjectMeta{Name: "unit", Namespace: "scope", UID: "pod", Generation: 1, OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Task", Name: "task", UID: "task", Controller: &controller}}}, Spec: api.UniversalPodSpec{Task: api.UniversalPodTaskReference{Namespace: "scope", Name: "task", UID: "task", Generation: 1}, Unit: "unit", Runtime: api.UniversalPodRuntimeReference{ID: "docker", Kind: "Docker", Workload: "rlinf.io/universal-pod", Version: "v1"}, Node: api.UniversalPodNodeReference{TenantID: "tenant", ClusterID: "cluster", ClusterUID: "cluster", NodeID: "node", NodeUID: "node"}, Execution: api.UniversalPodExecution{ID: "run", Version: 1}}}
	a := &testAccess{pod: p, deny: true}
	d := &testDriver{}
	r := &Runner{Access: a, Driver: d, Node: p.Spec.Node}
	if r.Reconcile(context.Background()) == nil || d.calls != 0 {
		t.Fatal("effect before reauthorization")
	}
	a.deny = false
	d.fail = true
	if r.Reconcile(context.Background()) == nil || len(a.published) != 1 {
		t.Fatal("failure not published")
	}
	o := a.published[0]
	if o.Terminal || o.Absent || o.Phase != api.PodPhaseUnknown || o.Message == "sensitive engine data" {
		t.Fatal("unsafe failure observation")
	}
	terminal := o
	terminal.Terminal = true
	terminal.Phase = api.PodPhaseSucceeded
	p.Status.Observation = &terminal
	if r.Reconcile(context.Background()) == nil || len(a.published) != 1 {
		t.Fatal("failed runtime read refreshed terminal evidence")
	}
}
