package domain

import (
	"context"
	"fmt"
	"testing"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestRunningPodLosesObservationAndRecovers(t *testing.T) {
	for _, multiple := range []bool{false, true} {
		for _, missingNode := range []bool{false, true} {
			t.Run(fmt.Sprintf("multiple=%t/missingNode=%t", multiple, missingNode), func(t *testing.T) {
				p := makePod("p", "rlark-a", "d", "local", "p", "node", "192.168.0.1", rlark.PodPhaseRunning)
				objects := []client.Object{p}
				if multiple {
					objects = append(objects, makePod("q", "rlark-a", "d", "local", "q", "node", "192.168.0.2", rlark.PodPhaseRunning))
				}
				f := newPodChangeFixture(t, objects...)
				f.pass(t)
				before := f.peer(t, "rlark-a")
				var domain rlark.Domain
				require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, &domain))
				allocations := append([]rlark.DomainIPAllocation(nil), domain.Status.IPAllocations...)
				node, ip := "node", ""
				if missingNode {
					node, ip = "", "192.168.0.1"
				}
				f.status(t, p, rlark.PodPhaseRunning, node, ip)
				f.pass(t)
				gap := f.peer(t, "rlark-a")
				if multiple {
					require.Len(t, gap.Spec.Pods, 1)
					require.Equal(t, "q", gap.Spec.Pods[0].UID)
				} else {
					require.Equal(t, before.Spec.Pods, gap.Spec.Pods)
				}
				require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, &domain))
				require.Equal(t, allocations, domain.Status.IPAllocations)
				f.status(t, p, rlark.PodPhaseRunning, "new-node", "192.168.0.3")
				f.pass(t)
				after := f.peer(t, "rlark-a")
				require.Len(t, after.Spec.Pods, len(before.Spec.Pods))
				require.Equal(t, before.Spec.Pods[0].IP, after.Spec.Pods[0].IP)
				require.Equal(t, "new-node", after.Spec.Pods[0].Node)
			})
		}
	}
}

func TestOldPodDeletedBeforeReplacementIsReady(t *testing.T) {
	old := makePod("old", "rlark-a", "d", "local", "worker", "node", "192.168.0.1", rlark.PodPhaseRunning)
	f := newPodChangeFixture(t, old)
	f.pass(t)
	before := f.peer(t, "rlark-a")
	newPod := makePod("new", "rlark-a", "d", "local", "worker", "", "", rlark.PodPhasePending)
	require.NoError(t, f.r.Create(t.Context(), newPod))
	f.pass(t)
	require.Equal(t, before.Spec.Pods, f.peer(t, "rlark-a").Spec.Pods)
	require.NoError(t, f.r.Delete(t.Context(), old))
	f.pass(t)
	require.Equal(t, before.Spec.Pods, f.peer(t, "rlark-a").Spec.Pods)
	f.status(t, newPod, rlark.PodPhaseRunning, "replacement-node", "192.168.0.2")
	f.pass(t)
	after := f.peer(t, "rlark-a")
	require.Len(t, after.Spec.Pods, 1)
	require.Equal(t, "new", after.Spec.Pods[0].UID)
	require.Equal(t, before.Spec.Pods[0].IP, after.Spec.Pods[0].IP)
}

func TestReplacementRefreshesTaskOwnershipWithoutChangingAddress(t *testing.T) {
	old := makePod("z-old", "rlark-a", "d", "local", "worker", "node", "192.168.0.1", rlark.PodPhaseRunning)
	old.Spec.TaskNamespace, old.Spec.TaskName = "jobs", "old-task"
	f := newPodChangeFixture(t, old, ownedTask("jobs", "old-task", "old-job"), ownedTask("jobs", "new-task", "new-job"))
	f.pass(t)
	ip := f.peer(t, "rlark-a").Spec.Pods[0].IP
	f.status(t, old, rlark.PodPhaseSucceeded, "node", "192.168.0.1")
	newPod := makePod("a-new", "rlark-a", "d", "local", "worker", "node", "192.168.0.2", rlark.PodPhaseRunning)
	newPod.Spec.TaskNamespace, newPod.Spec.TaskName = "jobs", "new-task"
	require.NoError(t, f.r.Create(t.Context(), newPod))
	f.pass(t)
	var domain rlark.Domain
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, &domain))
	require.Len(t, domain.Status.IPAllocations, 1)
	require.Equal(t, "jobs/new-task", domain.Status.IPAllocations[0].Task)
	require.Equal(t, "new-job", domain.Status.IPAllocations[0].Job)
	require.Equal(t, ip, domain.Status.IPAllocations[0].IP)
}

func TestPodMovesBetweenDomainsInEitherReconcileOrder(t *testing.T) {
	for _, order := range [][]string{{"d", "other"}, {"other", "d"}} {
		t.Run(order[0], func(t *testing.T) {
			p := makePod("p", "rlark-a", "d", "local", "worker", "node", "192.168.0.1", rlark.PodPhaseRunning)
			other := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "other", UID: "other-uid"}, Spec: rlark.DomainSpec{CIDR: "10.1.0.0/28"}}
			f := newPodChangeFixture(t, p, other)
			f.pass(t)
			require.NoError(t, f.r.Get(t.Context(), client.ObjectKeyFromObject(p), p))
			p.Spec.Domain = "other"
			require.NoError(t, f.r.Update(t.Context(), p))
			for range 2 {
				for _, name := range order {
					_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
					require.NoError(t, err)
				}
			}
			var peers rlark.DomainPeerList
			require.NoError(t, f.r.List(t.Context(), &peers))
			require.Len(t, peers.Items, 1)
			require.Equal(t, "other", peers.Items[0].Name)
			require.Len(t, peers.Items[0].Spec.Pods, 1)
			require.Equal(t, "10.1.0.1", peers.Items[0].Spec.Pods[0].IP)
		})
	}
}

type reversePodListClient struct{ client.Client }

func (c *reversePodListClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if err := c.Client.List(ctx, list, opts...); err != nil {
		return err
	}
	if pods, ok := list.(*rlark.PodList); ok {
		for i, j := 0, len(pods.Items)-1; i < j; i, j = i+1, j-1 {
			pods.Items[i], pods.Items[j] = pods.Items[j], pods.Items[i]
		}
	}
	return nil
}

func TestPodListOrderingDoesNotChangeAllocationsOrRoutes(t *testing.T) {
	var expectedAllocations []rlark.DomainIPAllocation
	var expectedRoutes []rlark.DomainPodInfo
	for _, reverse := range []bool{false, true} {
		a := makePod("z", "rlark-a", "d", "local", "worker-0", "n", "192.168.0.1", rlark.PodPhaseRunning)
		b := makePod("a", "rlark-b", "d", "local", "worker-0", "n", "192.168.0.2", rlark.PodPhaseRunning)
		c := makePod("a", "rlark-a", "d", "local", "worker-1", "n", "192.168.0.3", rlark.PodPhaseRunning)
		f := newPodChangeFixture(t, a, b, c)
		if reverse {
			f.r.Client = &reversePodListClient{Client: f.r.Client}
		}
		f.pass(t)
		var d rlark.Domain
		require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, &d))
		routes := f.peer(t, "rlark-a").Spec.Pods
		if reverse {
			require.Equal(t, expectedAllocations, d.Status.IPAllocations)
			require.Equal(t, expectedRoutes, routes)
		} else {
			expectedAllocations, expectedRoutes = d.Status.IPAllocations, routes
		}
	}
}

func TestRemovedAllocationCanBlockNewReplicaUntilCIDRExpanded(t *testing.T) {
	p := makePod("p", "rlark-a", "d", "local", "old", "n", "192.168.0.1", rlark.PodPhaseRunning)
	f := newPodChangeFixture(t, p)
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, f.d))
	f.d.Spec.CIDR = "10.0.0.1/32"
	require.NoError(t, f.r.Update(t.Context(), f.d))
	f.pass(t)
	require.NoError(t, f.r.Delete(t.Context(), p))
	f.pass(t)
	newPod := makePod("new", "rlark-a", "d", "local", "different", "n", "192.168.0.2", rlark.PodPhaseRunning)
	require.NoError(t, f.r.Create(t.Context(), newPod))
	_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
	require.ErrorContains(t, err, "no available IP")
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, f.d))
	f.d.Spec.CIDR = "10.0.0.0/29"
	require.NoError(t, f.r.Update(t.Context(), f.d))
	f.pass(t)
	require.Equal(t, "10.0.0.2", f.peer(t, "rlark-a").Spec.Pods[0].IP)
}

func TestMultipleTasksTransitionIndependently(t *testing.T) {
	a := makePod("a", "rlark-a", "d", "local", "task-a-0", "n", "192.168.0.1", rlark.PodPhaseRunning)
	b := makePod("b", "rlark-a", "d", "local", "task-b-0", "n", "192.168.0.2", rlark.PodPhaseRunning)
	a.Spec.TaskNamespace, a.Spec.TaskName = "jobs", "a"
	b.Spec.TaskNamespace, b.Spec.TaskName = "jobs", "b"
	f := newPodChangeFixture(t, a, b, ownedTask("jobs", "a", "job"), ownedTask("jobs", "b", "job"))
	f.pass(t)
	before := f.peer(t, "rlark-a")
	bIP := ""
	for _, route := range before.Spec.Pods {
		if route.UID == "b" {
			bIP = route.IP
		}
	}
	f.status(t, a, rlark.PodPhaseFailed, "n", "192.168.0.1")
	f.pass(t)
	require.Len(t, f.peer(t, "rlark-a").Spec.Pods, 1)
	replacement := makePod("new-a", "rlark-a", "d", "local", "task-a-0", "n2", "192.168.0.3", rlark.PodPhaseRunning)
	replacement.Spec.TaskNamespace, replacement.Spec.TaskName = "jobs", "a"
	require.NoError(t, f.r.Create(t.Context(), replacement))
	f.pass(t)
	for _, route := range f.peer(t, "rlark-a").Spec.Pods {
		if route.UID == "b" {
			require.Equal(t, bIP, route.IP)
			require.Equal(t, "192.168.0.2", route.LocalIP)
		}
	}
	var d rlark.Domain
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, &d))
	require.Len(t, d.Status.IPAllocations, 2)
	for _, alloc := range d.Status.IPAllocations {
		require.Equal(t, "job", alloc.Job)
		require.Contains(t, []string{"jobs/a", "jobs/b"}, alloc.Task)
	}
}
