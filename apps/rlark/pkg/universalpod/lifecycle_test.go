package universalpod

import (
	"testing"

	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func validPod() *api.UniversalPod {
	yes := true
	return &api.UniversalPod{ObjectMeta: metav1.ObjectMeta{Name: "unit", Namespace: "scope", UID: "pod-uid", ResourceVersion: "1", Generation: 2, OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Task", Name: "task", UID: "task-uid", Controller: &yes}}}, Spec: api.UniversalPodSpec{
		Task: api.UniversalPodTaskReference{Namespace: "scope", Name: "task", UID: "task-uid", Generation: 1}, Unit: "replica-0", Runtime: api.UniversalPodRuntimeReference{ID: "docker", Kind: "Docker", Workload: "rlinf.io/universal-pod", Version: "v1"}, Node: api.UniversalPodNodeReference{TenantID: "tenant", ClusterID: "cluster", ClusterUID: "cluster-uid", NodeID: "node", NodeUID: "node-uid"}, Execution: api.UniversalPodExecution{ID: "run", Version: 1},
	}}
}

func observation(p *api.UniversalPod) api.UniversalPodObservation {
	return api.UniversalPodObservation{ObjectUID: string(p.UID), ObservedGeneration: p.Generation, ExecutionID: p.Spec.Execution.ID, Version: p.Spec.Execution.Version, ReceivedAt: metav1.Now()}
}

func TestRunResultCannotBeReplacedAcrossVersions(t *testing.T) {
	p := validPod()
	old := observation(p)
	old.Terminal, old.Phase = true, api.PodPhaseFailed
	p.Status.Observation = &old
	p.Generation++
	p.Spec.Execution.Version++
	next := observation(p)
	next.Terminal, next.Phase = true, api.PodPhaseSucceeded
	if ValidateObservation(p, next) == nil {
		t.Fatal("accepted conflicting terminal phase")
	}
	next.Phase = api.PodPhaseFailed
	if err := ValidateObservation(p, next); err != nil {
		t.Fatal(err)
	}
}

func TestObservationIdentityFencing(t *testing.T) {
	p := validPod()
	if CurrentObservation(p) || CleanupConfirmed(p) {
		t.Fatal("missing evidence accepted")
	}
	for _, tc := range []struct {
		name   string
		change func(*api.UniversalPodObservation)
	}{
		{"uid", func(o *api.UniversalPodObservation) { o.ObjectUID = "replacement" }},
		{"generation", func(o *api.UniversalPodObservation) { o.ObservedGeneration-- }},
		{"run", func(o *api.UniversalPodObservation) { o.ExecutionID = "old-run" }},
		{"version", func(o *api.UniversalPodObservation) { o.Version++ }},
		{"timestamp", func(o *api.UniversalPodObservation) { o.ReceivedAt = metav1.Time{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := observation(p)
			tc.change(&o)
			if err := ValidateObservation(p, o); err == nil {
				t.Fatal("stale evidence accepted")
			}
		})
	}
	o := observation(p)
	o.Absent = true
	if err := ValidateObservation(p, o); err == nil {
		t.Fatal("active run absence accepted")
	}
	p.Spec.Execution.Stopped = true
	if err := ValidateObservation(p, o); err != nil {
		t.Fatal(err)
	}
	p.Status.Observation = &o
	if !CleanupConfirmed(p) {
		t.Fatal("matching stopped absence not accepted")
	}
	p.Spec.Execution.Version++
	if CleanupConfirmed(p) {
		t.Fatal("old cleanup evidence survived version change")
	}
}

func TestDesiredTransitionFencing(t *testing.T) {
	p := validPod()
	if err := Validate(p); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*api.UniversalPod)
	}{
		{"uid", func(n *api.UniversalPod) { n.UID = "replacement" }},
		{"node", func(n *api.UniversalPod) { n.Spec.Node.NodeUID = "replacement" }},
		{"owner", func(n *api.UniversalPod) { n.OwnerReferences = nil }},
		{"task", func(n *api.UniversalPod) { n.Spec.Task.UID = "replacement" }},
		{"version", func(n *api.UniversalPod) { n.Spec.Execution.Stopped = true }},
		{"run", func(n *api.UniversalPod) { n.Spec.Execution.ID = "new-run" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := p.DeepCopy()
			tc.change(n)
			if err := ValidateTransition(p, n); err == nil {
				t.Fatal("unsafe transition accepted")
			}
		})
	}
	n := p.DeepCopy()
	n.Spec.Execution.Stopped = true
	n.Spec.Execution.Version++
	if err := ValidateTransition(p, n); err != nil {
		t.Fatal(err)
	}
	resumed := n.DeepCopy()
	resumed.Spec.Execution.Stopped = false
	resumed.Spec.Execution.Version++
	if err := ValidateTransition(n, resumed); err == nil {
		t.Fatal("implicit resume accepted")
	}
}
