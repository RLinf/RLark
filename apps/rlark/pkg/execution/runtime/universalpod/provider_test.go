package universalpod

import (
	"context"
	"errors"
	"testing"
	"time"

	generatedfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/fault"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/runtime"
	unit "github.com/rlinf/rlark/apps/rlark/pkg/universalpod"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type noPlacement struct{}

func (noPlacement) Node(context.Context, runtime.ApplyRequest) (api.UniversalPodNodeReference, error) {
	return api.UniversalPodNodeReference{}, errors.New("unexpected placement call")
}

func providerPod(now time.Time) *api.UniversalPod {
	yes := true
	p := &api.UniversalPod{ObjectMeta: metav1.ObjectMeta{Namespace: "scope", Name: "unit", UID: "pod-uid", Generation: 1, ResourceVersion: "1", OwnerReferences: []metav1.OwnerReference{{APIVersion: api.GroupVersion.String(), Kind: "Task", Name: "task", UID: "task-uid", Controller: &yes}}}, Spec: api.UniversalPodSpec{Task: api.UniversalPodTaskReference{Namespace: "scope", Name: "task", UID: "task-uid", Generation: 1}, Unit: "replica-0", Node: api.UniversalPodNodeReference{TenantID: "tenant", ClusterID: "cluster", ClusterUID: "cluster-uid", NodeID: "node", NodeUID: "node-uid"}, Runtime: api.UniversalPodRuntimeReference{ID: "docker", Kind: "Docker", Workload: "rlinf.io/universal-pod", Version: "v1"}, Execution: api.UniversalPodExecution{ID: "run", Version: 1}}}
	p.Status.Observation = &api.UniversalPodObservation{ObjectUID: string(p.UID), ObservedGeneration: p.Generation, ExecutionID: "run", Version: 1, ReceivedAt: metav1.NewTime(now), Phase: api.PodPhase("Running"), Members: []api.UniversalPodMember{{ID: "1", Name: "main", Role: "container"}, {ID: "2", Name: "sidecar", Role: "container"}}}
	return p
}

func TestProviderAggregateAndUnavailableEvidence(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name    string
		mutate  func(*api.UniversalPod)
		pending bool
	}{
		{"current", func(*api.UniversalPod) {}, false},
		{"missing", func(p *api.UniversalPod) { p.Status.Observation = nil }, true},
		{"old-generation", func(p *api.UniversalPod) { p.Status.Observation.ObservedGeneration-- }, true},
		{"old-run", func(p *api.UniversalPod) { p.Status.Observation.ExecutionID = "old" }, true},
		{"expired", func(p *api.UniversalPod) { p.Status.Observation.ReceivedAt = metav1.NewTime(now.Add(-2 * time.Minute)) }, true},
		{"future", func(p *api.UniversalPod) { p.Status.Observation.ReceivedAt = metav1.NewTime(now.Add(time.Minute)) }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pod := providerPod(now)
			tc.mutate(pod)
			store, err := unit.NewStore(generatedfake.NewSimpleClientset(pod))
			if err != nil {
				t.Fatal(err)
			}
			p, err := New(store, noPlacement{}, "docker", "Docker", func() time.Time { return now }, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			q := runtime.InstanceQuery{Task: runtime.TaskIdentity{Logical: runtime.LogicalTaskID{Namespace: "scope", Name: "task"}, ObjectUID: "task-uid", Generation: 1}, Workloads: []runtime.ObjectRef{p.ref(pod), p.ref(pod)}}
			result, err := p.ListInstances(context.Background(), q)
			if tc.pending {
				if !errors.Is(err, ErrObservationPending) || len(result.Instances) != 0 {
					t.Fatalf("fabricated observation: %+v %v", result, err)
				}
				return
			}
			if err != nil || len(result.Instances) != 1 || len(result.Instances[0].Conditions) != 2 {
				t.Fatalf("members counted as replicas: %+v %v", result, err)
			}
			q.Task.ObjectUID = "replacement"
			if _, err := p.ListInstances(context.Background(), q); !fault.Is(err, fault.Conflict) {
				t.Fatalf("replacement owner accepted: %v", err)
			}
			ref := p.ref(pod)
			ref.UID = "replacement"
			if _, err := p.Get(context.Background(), ref); !fault.Is(err, fault.Conflict) {
				t.Fatalf("replacement resource accepted: %v", err)
			}
		})
	}
}
