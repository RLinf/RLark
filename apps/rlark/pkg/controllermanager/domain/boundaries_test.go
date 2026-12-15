package domain

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/server"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func boundarySigner(t *testing.T) *policySigner {
	t.Helper()
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	pub, err := cert.SSHCAPublicKey(ca)
	require.NoError(t, err)
	return &policySigner{ca: ca, policy: server.DomainCredentialPolicy{PublicKeys: []string{pub}}}
}

type renewalFailureSigner struct {
	*policySigner
	fail    bool
	invalid bool
}

func (s *renewalFailureSigner) Sign(ctx context.Context, domain, namespace string) ([]byte, []byte, error) {
	if s.fail {
		return nil, nil, fmt.Errorf("signing unavailable")
	}
	if s.invalid {
		return []byte("invalid"), []byte("invalid"), nil
	}
	return s.policySigner.Sign(ctx, domain, namespace)
}

func TestPolicyPublishedBeforeCredentialRenewalFailure(t *testing.T) {
	for _, retained := range []bool{false, true} {
		for _, invalid := range []bool{false, true} {
			t.Run(fmt.Sprintf("retained=%t/invalid=%t", retained, invalid), func(t *testing.T) {
				d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "uid"}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/29"}}
				old := boundarySigner(t)
				leaf, key, err := old.Sign(t.Context(), "d", "rlark-a")
				require.NoError(t, err)
				peer := makeDomainPeer("d", "rlark-a", string(leaf), string(key))
				peer.Spec.SSHCAPublicKeys = old.policy.PublicKeys
				peer.Spec.Pods = []rlark.DomainPodInfo{{Name: "old-route", IP: "10.0.0.1"}}
				adoptDomainPeer(t, d, peer)
				phase, node, ip := rlark.PodPhaseRunning, "node", "192.168.0.1"
				if retained {
					phase, node, ip = rlark.PodPhaseSucceeded, "", ""
				}
				pod := makePod("uid", "rlark-a", "d", "local", "p", node, ip, phase)
				cl := newTestClientBuilder(t).WithObjects(d, peer, pod).WithStatusSubresource(&rlark.Domain{}).Build()
				s := &renewalFailureSigner{policySigner: boundarySigner(t), fail: !invalid, invalid: invalid}
				// Deny another key: denying this peer's key must prevent renewal,
				// so it cannot exercise the signing-failure path.
				other, _, err := s.policySigner.Sign(t.Context(), "d", "rlark-other")
				require.NoError(t, err)
				otherLeaf, err := cert.DecodeSSHCertificateFromPEM(other)
				require.NoError(t, err)
				s.policy.DeniedKeys = []string{ssh.FingerprintSHA256(otherLeaf.Key)}
				r := &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
				req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}}
				for range 2 {
					_, err = r.Reconcile(t.Context(), req)
					require.Error(t, err)
				}
				var stored rlark.DomainPeer
				require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(peer), &stored))
				require.Equal(t, s.policy.PublicKeys, stored.Spec.SSHCAPublicKeys)
				require.Equal(t, s.policy.DeniedKeys, stored.Spec.DeniedPeerPublicKeyFingerprints)
				require.Equal(t, peer.Spec.Cert, stored.Spec.Cert)
				require.Equal(t, peer.Spec.Key, stored.Spec.Key)
				if retained {
					require.Equal(t, peer.Spec.Pods, stored.Spec.Pods)
				}
				s.fail, s.invalid = false, false
				_, err = r.Reconcile(t.Context(), req)
				require.NoError(t, err)
				require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(peer), &stored))
				require.NotEqual(t, peer.Spec.Cert, stored.Spec.Cert)
				require.NoError(t, validateSignedCredential([]byte(stored.Spec.Cert), []byte(stored.Spec.Key), "d", s.policy))
			})
		}
	}
}

func TestRetainedPeerReceivesDenialsWithoutActivePods(t *testing.T) {
	for _, phase := range []rlark.PodPhase{rlark.PodPhaseSucceeded, rlark.PodPhasePending} {
		t.Run(string(phase), func(t *testing.T) {
			d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "uid"}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/29"}}
			s := boundarySigner(t)
			certPEM, keyPEM, err := s.Sign(t.Context(), "d", "rlark-a")
			require.NoError(t, err)
			p := makeDomainPeer("d", "rlark-a", string(certPEM), string(keyPEM))
			p.Spec.Pods = []rlark.DomainPodInfo{{Name: "old-route", IP: "10.0.0.1"}}
			adoptDomainPeer(t, d, p)
			pod := makePod("pod-uid", "rlark-a", "d", "local", "p", "", "", phase)
			cl := newTestClientBuilder(t).WithObjects(d, p, pod).WithStatusSubresource(&rlark.Domain{}).Build()
			r := &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
			leaf, err := cert.DecodeSSHCertificateFromPEM(certPEM)
			require.NoError(t, err)
			s.policy.DeniedKeys = []string{ssh.FingerprintSHA256(leaf.Key)}
			s.policy.Disabled = true
			for range 2 {
				_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
				require.NoError(t, err)
			}
			var updated rlark.DomainPeer
			require.NoError(t, cl.Get(t.Context(), client.ObjectKeyFromObject(p), &updated))
			require.Equal(t, p.Spec.Pods, updated.Spec.Pods)
			require.Equal(t, p.Spec.Cert, updated.Spec.Cert)
			require.Equal(t, s.policy.DeniedKeys, updated.Spec.DeniedPeerPublicKeyFingerprints)
			require.Equal(t, 1, s.calls)
		})
	}
}

type failingPeerClient struct {
	client.Client
	failCreate, failUpdate bool
}

func (c *failingPeerClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	if _, ok := obj.(*rlark.DomainPeer); ok && c.failCreate {
		return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "domainpeers"}, obj.GetName())
	}
	return c.Client.Create(ctx, obj, opts...)
}

func (c *failingPeerClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if _, ok := obj.(*rlark.DomainPeer); ok && c.failUpdate {
		return apierrors.NewConflict(schema.GroupResource{Resource: "domainpeers"}, obj.GetName(), fmt.Errorf("stale version"))
	}
	return c.Client.Update(ctx, obj, opts...)
}

func TestReconcileRecoversAfterStatusCommitAndPeerWriteFailure(t *testing.T) {
	for _, update := range []bool{false, true} {
		t.Run(fmt.Sprintf("update=%t", update), func(t *testing.T) {
			d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "uid"}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/29"}}
			pod := makePod("pod-uid", "rlark-a", "d", "local", "p", "node", "192.168.0.1", rlark.PodPhaseRunning)
			s := boundarySigner(t)
			cl := &failingPeerClient{Client: newTestClientBuilder(t).WithObjects(d, pod).WithStatusSubresource(&rlark.Domain{}).Build()}
			if update {
				leaf, key, err := s.Sign(t.Context(), "d", "rlark-a")
				require.NoError(t, err)
				peer := makeDomainPeer("d", "rlark-a", string(leaf), string(key))
				adoptDomainPeer(t, d, peer)
				require.NoError(t, cl.Create(t.Context(), peer))
				cl.failUpdate = true
			} else {
				cl.failCreate = true
			}
			r := &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
			req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}}
			_, err := r.Reconcile(t.Context(), req)
			require.Error(t, err)
			var stored rlark.Domain
			require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d"}, &stored))
			require.Len(t, stored.Status.IPAllocations, 1)
			ip := stored.Status.IPAllocations[0].IP
			cl.failCreate, cl.failUpdate = false, false
			// Reconstruct the reconciler as after restart; allocations come from API state.
			r = &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
			_, err = r.Reconcile(t.Context(), req)
			require.NoError(t, err)
			require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d"}, &stored))
			require.Equal(t, ip, stored.Status.IPAllocations[0].IP)
			var peer rlark.DomainPeer
			require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d", Namespace: "rlark-a"}, &peer))
			require.Equal(t, ip, peer.Spec.Pods[0].IP)
			require.True(t, apimeta.IsStatusConditionTrue(stored.Status.Conditions, rlark.ConditionTypeCredentialPolicyReady))
		})
	}
}

func TestCIDRChangeDropsOutOfRangeAllocations(t *testing.T) {
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "test-domain"}, Spec: rlark.DomainSpec{CIDR: "10.1.0.0/29"}, Status: rlark.DomainStatus{IPAllocations: []rlark.DomainIPAllocation{
		{Pod: "cluster-a/local/p", IP: "10.0.0.1"}, {Pod: "old/local/gone", IP: "10.0.0.2"},
	}}}
	leaf, key := validCertPEM(t)
	peer := makeDomainPeer(d.Name, "cluster-a", leaf, key)
	pod := makePod("uid", "cluster-a", d.Name, "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
	stored, peers := doReconcile(t, d, peer, pod)
	require.Len(t, stored.Status.IPAllocations, 1)
	require.Equal(t, "10.1.0.1", stored.Status.IPAllocations[0].IP)
	require.Equal(t, "10.1.0.1", peers["cluster-a"][0].Spec.Pods[0].IP)
}

func TestPolicyFailureClassificationAndRecovery(t *testing.T) {
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "uid"}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/29"}}
	pod := makePod("uid", "rlark-a", "d", "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
	cl := newTestClientBuilder(t).WithObjects(d, pod).WithStatusSubresource(&rlark.Domain{}).Build()
	s := boundarySigner(t)
	s.err = &policyConfigurationFailure{reason: security.DomainPolicyCAConflict}
	r := &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}}
	result, err := r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	require.Equal(t, time.Minute, result.RequeueAfter)
	s.err = fmt.Errorf("API outage")
	_, err = r.Reconcile(t.Context(), req)
	require.Error(t, err)
	s.err = nil
	_, err = r.Reconcile(t.Context(), req)
	require.NoError(t, err)
	var stored rlark.Domain
	require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d"}, &stored))
	require.True(t, apimeta.IsStatusConditionTrue(stored.Status.Conditions, rlark.ConditionTypeCredentialPolicyReady))
	require.False(t, onlyPolicyConfigurationFailures(fmt.Errorf("mixed: %w", fmt.Errorf("API outage"))))
	require.False(t, onlyPolicyConfigurationFailures(errors.Join(&policyConfigurationFailure{reason: security.DomainPolicyCAConflict}, fmt.Errorf("API outage"))))
}

func TestPeerFailureDoesNotBlockStaleCleanup(t *testing.T) {
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "uid"}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/29"}}
	pod := makePod("uid", "rlark-a", "d", "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
	stale := makeDomainPeer("d", "rlark-old", "", "")
	adoptDomainPeer(t, d, stale)
	cl := newTestClientBuilder(t).WithObjects(d, pod, stale).WithStatusSubresource(&rlark.Domain{}).Build()
	s := boundarySigner(t)
	s.err = fmt.Errorf("policy outage")
	r := &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
	require.Error(t, err)
	require.True(t, apierrors.IsNotFound(cl.Get(t.Context(), client.ObjectKeyFromObject(stale), &rlark.DomainPeer{})))
}

func TestRetainedNamespaceDoesNotCreatePeer(t *testing.T) {
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "uid"}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/29"}}
	pod := makePod("uid", "rlark-a", "d", "local", "p", "", "", rlark.PodPhasePending)
	cl := newTestClientBuilder(t).WithObjects(d, pod).WithStatusSubresource(&rlark.Domain{}).Build()
	s := boundarySigner(t)
	r := &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
	_, err := r.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
	require.NoError(t, err)
	require.Zero(t, s.calls)
	var peers rlark.DomainPeerList
	require.NoError(t, cl.List(t.Context(), &peers))
	require.Empty(t, peers.Items)
}

func TestCancelledReconcilePreservesStoredState(t *testing.T) {
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "uid", Finalizers: []string{CleanupFinalizer}}, Spec: rlark.DomainSpec{CIDR: "10.0.0.0/29"}}
	pod := makePod("uid", "rlark-a", "d", "local", "p", "n", "192.168.0.1", rlark.PodPhaseRunning)
	cl := newTestClientBuilder(t).WithObjects(d, pod).WithStatusSubresource(&rlark.Domain{}).Build()
	s := boundarySigner(t)
	r := &Reconciler{Client: cl, Scheme: newTestScheme(t), CredentialSigner: s}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "d"}})
	require.ErrorIs(t, err, context.Canceled)
	require.Zero(t, s.calls)
	var stored rlark.Domain
	require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Name: "d"}, &stored))
	require.Equal(t, d.Status, stored.Status)
}

func TestIPPoolPersistedAddressValidity(t *testing.T) {
	p, err := NewIPPool("10.0.0.0/24")
	require.NoError(t, err)
	for _, ip := range []string{"bad", "10.1.0.1", "10.0.0.0", "10.0.0.255"} {
		require.False(t, p.ContainsUsable(ip), ip)
	}
	require.True(t, p.ContainsUsable("10.0.0.1"))
	v6, err := NewIPPool("fd00::/127")
	require.NoError(t, err)
	require.True(t, v6.ContainsUsable("fd00::"))
	require.True(t, v6.ContainsUsable("fd00::1"))
	require.False(t, v6.ContainsUsable("fd00::2"))
}
