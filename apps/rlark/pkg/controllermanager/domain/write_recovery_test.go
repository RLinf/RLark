package domain

import (
	"context"
	"fmt"
	"testing"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type renewalWriteClient struct {
	client.Client
	fail    bool
	oldCert string
}

func (c *renewalWriteClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if peer, ok := obj.(*rlark.DomainPeer); ok && c.fail && peer.Spec.Cert != c.oldCert {
		return apierrors.NewConflict(schema.GroupResource{Resource: "domainpeers"}, peer.Name, fmt.Errorf("renewal version conflict"))
	}
	return c.Client.Update(ctx, obj, opts...)
}

func TestRenewalWriteConflictKeepsPublishedPolicyAndRecovers(t *testing.T) {
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "uid"}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/29"}}
	pod := makePod("p", "rlark-a", "d", "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
	old := boundarySigner(t)
	leaf, key, err := old.Sign(t.Context(), "d", "rlark-a")
	require.NoError(t, err)
	peer := makeDomainPeer("d", "rlark-a", string(leaf), string(key))
	adoptDomainPeer(t, d, peer)
	base := newTestClientBuilder(t).WithObjects(d, pod, peer).WithStatusSubresource(&rlark.Domain{}).Build()
	cl := &renewalWriteClient{Client: base, fail: true, oldCert: string(leaf)}
	s := boundarySigner(t)
	r := &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}}
	_, err = r.Reconcile(t.Context(), req)
	require.True(t, apierrors.IsConflict(err))
	var stored rlark.DomainPeer
	require.NoError(t, base.Get(t.Context(), client.ObjectKeyFromObject(peer), &stored))
	require.Equal(t, s.policy.PublicKeys, stored.Spec.SSHCAPublicKeys)
	require.Equal(t, string(leaf), stored.Spec.Cert)
	cl.fail = false
	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	require.NoError(t, base.Get(t.Context(), client.ObjectKeyFromObject(peer), &stored))
	require.NotEqual(t, string(leaf), stored.Spec.Cert)
	require.NoError(t, validateSignedCredential([]byte(stored.Spec.Cert), []byte(stored.Spec.Key), "d", s.policy))
}

type failedDomainStatusClient struct {
	client.Client
	fail          bool
	conditionOnly bool
}
type failedDomainStatusWriter struct {
	client.SubResourceWriter
	parent *failedDomainStatusClient
}

func (c *failedDomainStatusClient) Status() client.SubResourceWriter {
	return &failedDomainStatusWriter{SubResourceWriter: c.Client.Status(), parent: c}
}
func (w *failedDomainStatusWriter) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
	shouldFail := w.parent.fail
	if w.parent.conditionOnly {
		shouldFail = false
		if domain, ok := obj.(*rlark.Domain); ok {
			for _, condition := range domain.Status.Conditions {
				if condition.Type == rlark.ConditionTypeCredentialPolicyReady {
					shouldFail = w.parent.fail
				}
			}
		}
	}
	if shouldFail {
		return apierrors.NewConflict(schema.GroupResource{Resource: "domains"}, obj.GetName(), fmt.Errorf("status conflict"))
	}
	return w.SubResourceWriter.Patch(ctx, obj, patch, opts...)
}

func TestConditionStatusConflictPreservesPeerAndRecovers(t *testing.T) {
	p := makePod("p", "rlark-a", "d", "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
	f := newPodChangeFixture(t, p)
	cl := &failedDomainStatusClient{Client: f.r.Client, fail: true, conditionOnly: true}
	f.r.Client = cl
	_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
	require.True(t, apierrors.IsConflict(err))
	before := f.peer(t, "rlark-a")
	require.NotEmpty(t, before.Spec.Cert)
	cl.fail = false
	f.pass(t)
	require.Equal(t, before.Spec, f.peer(t, "rlark-a").Spec)
	var d rlark.Domain
	require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d"}, &d))
	found := false
	for _, condition := range d.Status.Conditions {
		if condition.Type == rlark.ConditionTypeCredentialPolicyReady {
			found = true
			require.Equal(t, metav1.ConditionTrue, condition.Status)
			require.Equal(t, d.Generation, condition.ObservedGeneration)
		}
	}
	require.True(t, found)
}

func TestPodConflictStatusWriteFailurePreservesErrorsAndRecovers(t *testing.T) {
	old := makePod("old", "rlark-a", "d", "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
	f := newPodChangeFixture(t, old)
	f.pass(t)
	before := f.peer(t, "rlark-a")
	replacement := makePod("new", "rlark-a", "d", "local", "p", "n", "192.168.0.2", rlark.PodPhaseRunning)
	require.NoError(t, f.r.Create(t.Context(), replacement))
	cl := &failedDomainStatusClient{Client: f.r.Client, fail: true, conditionOnly: true}
	f.r.Client = cl
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}}
	_, err := f.r.Reconcile(t.Context(), req)
	require.ErrorContains(t, err, "ambiguous active Pod reports")
	require.True(t, apierrors.IsConflict(err))
	require.Equal(t, before.Spec.Pods, f.peer(t, "rlark-a").Spec.Pods)
	cl.fail = false
	_, err = f.r.Reconcile(t.Context(), req)
	require.ErrorContains(t, err, "ambiguous active Pod reports")
	var d rlark.Domain
	require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d"}, &d))
	for _, condition := range d.Status.Conditions {
		if condition.Type == rlark.ConditionTypeCredentialPolicyReady {
			require.Equal(t, metav1.ConditionFalse, condition.Status)
			require.Equal(t, rlark.ConditionReasonPodIdentityConflict, condition.Reason)
			return
		}
	}
	t.Fatal("missing credential-policy condition")
}

type failedReadClient struct {
	client.Client
	resource string
	fail     bool
}

func (c *failedReadClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*rlark.PodList); ok && c.resource == "pods" && c.fail {
		return fmt.Errorf("Pod list unavailable")
	}
	return c.Client.List(ctx, list, opts...)
}
func (c *failedReadClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*rlark.Task); ok && c.resource == "tasks" && c.fail {
		return fmt.Errorf("Task read unavailable")
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

func TestPodAndTaskReadFailureDoesNotCommitAllocations(t *testing.T) {
	for _, resource := range []string{"pods", "tasks"} {
		t.Run(resource, func(t *testing.T) {
			p := makePod("p", "rlark-a", "d", "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
			p.Spec.TaskNamespace, p.Spec.TaskName = "jobs", "task"
			f := newPodChangeFixture(t, p, ownedTask("jobs", "task", "job"))
			cl := &failedReadClient{Client: f.r.Client, resource: resource, fail: true}
			f.r.Client = cl
			_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
			require.Error(t, err)
			var d rlark.Domain
			require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d"}, &d))
			require.Empty(t, d.Status.IPAllocations)
			var peers rlark.DomainPeerList
			require.NoError(t, cl.List(t.Context(), &peers))
			require.Empty(t, peers.Items)
			cl.fail = false
			f.pass(t)
			require.Len(t, f.peer(t, "rlark-a").Spec.Pods, 1)
		})
	}
}

func TestAllocationStatusConflictPreventsPeerWriteAndRecovers(t *testing.T) {
	p := makePod("p", "rlark-a", "d", "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
	f := newPodChangeFixture(t, p)
	cl := &failedDomainStatusClient{Client: f.r.Client, fail: true}
	f.r.Client = cl
	_, err := f.r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
	require.True(t, apierrors.IsConflict(err))
	var d rlark.Domain
	require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d"}, &d))
	require.Empty(t, d.Status.IPAllocations)
	var peers rlark.DomainPeerList
	require.NoError(t, cl.List(t.Context(), &peers))
	require.Empty(t, peers.Items)
	cl.fail = false
	f.pass(t)
	require.Len(t, f.peer(t, "rlark-a").Spec.Pods, 1)
}
