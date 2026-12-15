package domain

import (
	"testing"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type podChangeFixture struct {
	r *Reconciler
	d *rlark.Domain
}

func newPodChangeFixture(t *testing.T, objects ...client.Object) *podChangeFixture {
	t.Helper()
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "domain-uid"}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/28"}}
	objects = append(objects, d)
	cl := newTestClientBuilder(t).WithObjects(objects...).WithStatusSubresource(&rlark.Domain{}, &rlark.Pod{}).Build()
	return &podChangeFixture{d: d, r: &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: boundarySigner(t)}}
}

func (f *podChangeFixture) pass(t *testing.T) {
	t.Helper()
	for range 2 {
		_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: f.d.Name}})
		require.NoError(t, err)
	}
}

func (f *podChangeFixture) peer(t *testing.T, ns string) *rlark.DomainPeer {
	t.Helper()
	p := &rlark.DomainPeer{}
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d", Namespace: ns}, p))
	return p
}

func (f *podChangeFixture) status(t *testing.T, pod *rlark.Pod, phase rlark.PodPhase, node, ip string) {
	t.Helper()
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKeyFromObject(pod), pod))
	pod.Status.Phase, pod.Status.Node, pod.Status.IP = phase, node, ip
	require.NoError(t, f.r.Status().Update(t.Context(), pod))
}

func TestPodCreationReadinessRestartAndDeletionSequence(t *testing.T) {
	p := makePod("old-uid", "rlark-a", "d", "local", "worker", "", "", rlark.PodPhasePending)
	f := newPodChangeFixture(t, p)
	f.pass(t)
	var peers rlark.DomainPeerList
	require.NoError(t, f.r.List(t.Context(), &peers))
	require.Empty(t, peers.Items)
	// Node and IP may arrive in separate observations.
	f.status(t, p, rlark.PodPhaseRunning, "node-a", "")
	f.pass(t)
	require.NoError(t, f.r.List(t.Context(), &peers))
	require.Empty(t, peers.Items)
	f.status(t, p, rlark.PodPhaseRunning, "node-a", "192.168.0.1")
	f.pass(t)
	first := f.peer(t, "rlark-a")
	require.Len(t, first.Spec.Pods, 1)
	allocated := first.Spec.Pods[0].IP
	// Restart gap keeps the peer, address and old route while the old report ends.
	f.status(t, p, rlark.PodPhaseFailed, "node-a", "192.168.0.1")
	f.pass(t)
	require.Equal(t, first.Spec.Pods, f.peer(t, "rlark-a").Spec.Pods)
	replacement := makePod("new-uid", "rlark-a", "d", "local", "worker", "node-b", "192.168.0.2", rlark.PodPhaseRunning)
	replacement.Spec.Aliases = []string{"worker-0"}
	require.NoError(t, f.r.Create(t.Context(), replacement))
	f.pass(t)
	current := f.peer(t, "rlark-a")
	require.Len(t, current.Spec.Pods, 1)
	require.Equal(t, "new-uid", current.Spec.Pods[0].UID)
	require.Equal(t, allocated, current.Spec.Pods[0].IP)
	require.Equal(t, "node-b", current.Spec.Pods[0].Node)
	require.Equal(t, []string{"worker-0"}, current.Spec.Pods[0].Aliases)
	require.NoError(t, f.r.Delete(t.Context(), p))
	f.pass(t)
	require.Equal(t, current.Spec.Pods, f.peer(t, "rlark-a").Spec.Pods)
	require.NoError(t, f.r.Delete(t.Context(), replacement))
	f.pass(t)
	require.NoError(t, f.r.List(t.Context(), &peers))
	require.Empty(t, peers.Items)
	// Reappearance after the namespace becomes empty reuses the retained address.
	replacement.ResourceVersion = ""
	replacement.UID = ""
	require.NoError(t, f.r.Create(t.Context(), replacement))
	f.pass(t)
	require.Equal(t, allocated, f.peer(t, "rlark-a").Spec.Pods[0].IP)
}

func TestPodOverlapIsRejectedUntilOldReportTerminates(t *testing.T) {
	old := makePod("old", "rlark-a", "d", "local", "worker", "node-a", "192.168.0.1", rlark.PodPhaseRunning)
	f := newPodChangeFixture(t, old)
	f.pass(t)
	before := f.peer(t, "rlark-a")
	newPod := makePod("new", "rlark-a", "d", "local", "worker", "node-b", "192.168.0.2", rlark.PodPhaseRunning)
	require.NoError(t, f.r.Create(t.Context(), newPod))
	// The fake client does not increment generation for Spec updates.
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, f.d))
	f.d.Generation = 7
	f.d.Spec.CIDR = "10.0.0.0/27"
	require.NoError(t, f.r.Update(t.Context(), f.d))
	for range 2 {
		_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
		require.ErrorContains(t, err, "ambiguous active Pod reports")
		require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, f.d))
		condition := apimeta.FindStatusCondition(f.d.Status.Conditions, rlark.ConditionTypeCredentialPolicyReady)
		require.NotNil(t, condition)
		require.Equal(t, metav1.ConditionFalse, condition.Status)
		require.Equal(t, rlark.ConditionReasonPodIdentityConflict, condition.Reason)
		require.Equal(t, int64(7), condition.ObservedGeneration)
	}
	require.Equal(t, before.Spec, f.peer(t, "rlark-a").Spec)
	s := f.r.CredentialSigner.(*policySigner)
	s.policy.Disabled = true
	s.policy.DeniedKeys = []string{"SHA256:policy-during-overlap"}
	_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
	require.ErrorContains(t, err, "ambiguous active Pod reports")
	require.Equal(t, before.Spec.Pods, f.peer(t, "rlark-a").Spec.Pods)
	require.Equal(t, s.policy.DeniedKeys, f.peer(t, "rlark-a").Spec.DeniedPeerPublicKeyFingerprints)
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, f.d))
	require.True(t, apimeta.IsStatusConditionFalse(f.d.Status.Conditions, rlark.ConditionTypeCredentialPolicyReady))
	s.policy.Disabled, s.policy.DeniedKeys = false, nil
	f.status(t, old, rlark.PodPhaseSucceeded, "node-a", "192.168.0.1")
	f.pass(t)
	current := f.peer(t, "rlark-a")
	require.Len(t, current.Spec.Pods, 1)
	require.Equal(t, "new", current.Spec.Pods[0].UID)
	require.Equal(t, before.Spec.Pods[0].IP, current.Spec.Pods[0].IP)
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, f.d))
	condition := apimeta.FindStatusCondition(f.d.Status.Conditions, rlark.ConditionTypeCredentialPolicyReady)
	require.NotNil(t, condition)
	require.Equal(t, metav1.ConditionTrue, condition.Status)
	require.Equal(t, "PolicyApplied", condition.Reason)
	require.Equal(t, int64(7), condition.ObservedGeneration)
}

func TestPodPhaseAndIncompleteObservationMatrix(t *testing.T) {
	for _, phase := range []rlark.PodPhase{"", rlark.PodPhasePending, rlark.PodPhaseRunning, rlark.PodPhaseSucceeded, rlark.PodPhaseFailed} {
		for _, node := range []string{"", "node"} {
			for _, ip := range []string{"", "192.168.0.1"} {
				t.Run(string(phase)+"/"+node+"/"+ip, func(t *testing.T) {
					p := makePod("uid", "rlark-a", "d", "local", "worker", node, ip, phase)
					f := newPodChangeFixture(t, p)
					f.pass(t)
					var peers rlark.DomainPeerList
					require.NoError(t, f.r.List(t.Context(), &peers))
					ready := node != "" && ip != "" && phase != rlark.PodPhaseSucceeded && phase != rlark.PodPhaseFailed
					if ready {
						require.Len(t, peers.Items, 1)
						require.Len(t, peers.Items[0].Spec.Pods, 1)
					} else {
						require.Empty(t, peers.Items)
					}
				})
			}
		}
	}
}

func TestReplicaExpansionExhaustionDoesNotCommitPartialAllocations(t *testing.T) {
	a := makePod("a", "rlark-a", "d", "local", "worker-0", "n", "192.168.0.1", rlark.PodPhaseRunning)
	f := newPodChangeFixture(t, a)
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKeyFromObject(f.d), f.d))
	f.d.Spec.CIDR = "10.0.0.0/30" // two usable addresses
	require.NoError(t, f.r.Update(t.Context(), f.d))
	f.pass(t)
	before := f.peer(t, "rlark-a")
	b := makePod("b", "rlark-a", "d", "local", "worker-1", "n", "192.168.0.2", rlark.PodPhaseRunning)
	c := makePod("c", "rlark-b", "d", "local", "worker-0", "n", "192.168.0.3", rlark.PodPhaseRunning)
	require.NoError(t, f.r.Create(t.Context(), b))
	require.NoError(t, f.r.Create(t.Context(), c))
	_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
	require.ErrorContains(t, err, "no available IP")
	require.Equal(t, before.Spec.Pods, f.peer(t, "rlark-a").Spec.Pods)
	var stored rlark.Domain
	require.NoError(t, f.r.Get(t.Context(), client.ObjectKey{Name: "d"}, &stored))
	require.Len(t, stored.Status.IPAllocations, 1)
	// Expand the CIDR and retry: the original address remains stable.
	stored.Spec.CIDR = "10.0.0.0/29"
	require.NoError(t, f.r.Update(t.Context(), &stored))
	f.pass(t)
	require.Len(t, f.peer(t, "rlark-a").Spec.Pods, 3)
	require.Equal(t, before.Spec.Pods[0].IP, f.peer(t, "rlark-a").Spec.Pods[0].IP)
}

func TestTerminatingPodDoesNotCompeteWithReplacement(t *testing.T) {
	old := makePod("old", "rlark-a", "d", "local", "worker", "node-a", "192.168.0.1", rlark.PodPhaseRunning)
	old.Finalizers = []string{"test/hold"}
	f := newPodChangeFixture(t, old)
	f.pass(t)
	ip := f.peer(t, "rlark-a").Spec.Pods[0].IP
	require.NoError(t, f.r.Delete(t.Context(), old))
	f.pass(t)
	replacement := makePod("new", "rlark-a", "d", "local", "worker", "node-b", "192.168.0.2", rlark.PodPhaseRunning)
	require.NoError(t, f.r.Create(t.Context(), replacement))
	f.pass(t)
	peer := f.peer(t, "rlark-a")
	require.Len(t, peer.Spec.Pods, 1)
	require.Equal(t, "new", peer.Spec.Pods[0].UID)
	require.Equal(t, ip, peer.Spec.Pods[0].IP)
}

func TestMultipleClustersAndReplicaStateChanges(t *testing.T) {
	a := makePod("a", "rlark-a", "d", "local", "worker", "na", "192.168.0.1", rlark.PodPhaseRunning)
	b := makePod("b", "rlark-b", "d", "local", "worker", "nb", "192.168.0.2", rlark.PodPhaseRunning)
	pending := makePod("pending", "rlark-b", "d", "local", "worker-1", "", "", rlark.PodPhasePending)
	f := newPodChangeFixture(t, a, b, pending)
	f.pass(t)
	before := f.peer(t, "rlark-b")
	require.Len(t, before.Spec.Pods, 2)
	require.NotEqual(t, before.Spec.Pods[0].IP, before.Spec.Pods[1].IP)
	f.status(t, a, rlark.PodPhaseSucceeded, "na", "192.168.0.1")
	f.status(t, pending, rlark.PodPhaseRunning, "nb", "192.168.0.3")
	f.pass(t)
	active := f.peer(t, "rlark-b")
	require.Len(t, active.Spec.Pods, 2) // active b and its newly ready replica
	require.Equal(t, before.Spec.Pods, f.peer(t, "rlark-a").Spec.Pods)
	// The retained namespace also receives current denials while another expands.
	s := f.r.CredentialSigner.(*policySigner)
	s.policy.DeniedKeys = []string{"SHA256:test-policy"}
	f.pass(t)
	require.Equal(t, s.policy.DeniedKeys, f.peer(t, "rlark-a").Spec.DeniedPeerPublicKeyFingerprints)
	require.NoError(t, f.r.Delete(t.Context(), a))
	require.NoError(t, f.r.Delete(t.Context(), pending))
	f.pass(t)
	var peers rlark.DomainPeerList
	require.NoError(t, f.r.List(t.Context(), &peers))
	require.Len(t, peers.Items, 1)
	require.Len(t, peers.Items[0].Spec.Pods, 1)
	require.Equal(t, "b", peers.Items[0].Spec.Pods[0].UID)
}

func TestPodObservationChangesKeepAddressAndRefreshRoute(t *testing.T) {
	p := makePod("uid", "rlark-a", "d", "local", "worker", "node-a", "192.168.0.1", rlark.PodPhaseRunning)
	p.Spec.TaskNamespace, p.Spec.TaskName = "jobs", "deleted-task"
	f := newPodChangeFixture(t, p)
	f.pass(t) // Missing Task must not prevent a reported Pod from routing.
	ip := f.peer(t, "rlark-a").Spec.Pods[0].IP
	f.status(t, p, rlark.PodPhaseRunning, "node-b", "192.168.0.2")
	p.Spec.Aliases = []string{"new-alias"}
	require.NoError(t, f.r.Update(t.Context(), p))
	f.pass(t)
	peer := f.peer(t, "rlark-a")
	require.Equal(t, ip, peer.Spec.Pods[0].IP)
	require.Equal(t, "node-b", peer.Spec.Pods[0].Node)
	require.Equal(t, "192.168.0.2", peer.Spec.Pods[0].LocalIP)
	require.Equal(t, []string{"new-alias"}, peer.Spec.Pods[0].Aliases)
	// Leaving the Domain makes this namespace stale even though the Pod exists.
	p.Spec.Domain = "another-domain"
	require.NoError(t, f.r.Update(t.Context(), p))
	f.pass(t)
	var peers rlark.DomainPeerList
	require.NoError(t, f.r.List(t.Context(), &peers))
	require.Empty(t, peers.Items)
}
