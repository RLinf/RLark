package domain

import (
	"context"
	"slices"
	"testing"

	"github.com/go-logr/logr"
	gossh "golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/server"
	rlarkenvtest "github.com/rlinf/rlark/apps/rlark/pkg/testutil/envtest"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

// recordingSigner stands in for the control-plane Server. The DomainPeer create
// path signs credentials before it writes, so the write cannot be reached at all
// without a signer; the credentials themselves are not under test, they only
// must satisfy the same trust and identity checks as production credentials.
type recordingSigner struct {
	cert, key string
	calls     int
}

func (s *recordingSigner) Policy(context.Context, string, string) (server.DomainCredentialPolicy, error) {
	leaf, err := cert.DecodeSSHCertificateFromPEM([]byte(s.cert))
	if err != nil {
		return server.DomainCredentialPolicy{}, err
	}
	return server.DomainCredentialPolicy{PublicKeys: []string{string(gossh.MarshalAuthorizedKey(leaf.SignatureKey))}}, nil
}

func (s *recordingSigner) Sign(_ context.Context, _, _ string) ([]byte, []byte, error) {
	s.calls++
	return []byte(s.cert), []byte(s.key), nil
}

// TestCreateDomainPeerAgainstAPIServer is the acceptance case for the fix: the
// DomainPeer create path run against an API server that actually enforces label
// validation.
//
// The fake client accepts any label value, so no unit test can show that a
// Domain whose name exceeds the 63-byte label limit ends up with a peer at all.
// Without a peer the node agent cannot resolve credentials and every Pod in the
// Domain stays stuck in its network init container. The short name is covered in
// the same pass to show the stored value is still the name verbatim, so peers
// written before the fix keep matching.
func TestCreateDomainPeerAgainstAPIServer(t *testing.T) {
	cfg := rlarkenvtest.Start(t)
	scheme := rlarkenvtest.Scheme(t)

	ctx := context.Background()
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatalf("build client: %v", err)
	}
	r := &Reconciler{Client: c, Scheme: scheme}

	for _, tc := range []struct {
		kind       string
		domainName string
	}{
		{kind: "short", domainName: "domain-a"},
		{kind: "long", domainName: longDomainName()},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			namespace := "rlark-agent-" + tc.kind
			if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}); err != nil {
				t.Fatalf("create agent namespace: %v", err)
			}
			domain := &rlarkv1alpha1.Domain{
				ObjectMeta: metav1.ObjectMeta{Name: tc.domainName},
				Spec:       rlarkv1alpha1.DomainSpec{CIDR: "10.244.0.0/29"},
			}
			if err := c.Create(ctx, domain); err != nil {
				t.Fatalf("create Domain: %v", err)
			}
			pods := []rlarkv1alpha1.DomainPodInfo{{
				GlobalNamespace: namespace,
				Namespace:       "rlark-system",
				Name:            "pod-a",
				Node:            "node-a",
				IP:              "10.244.0.1",
				LocalIP:         "10.0.0.1",
			}}
			certPEM, keyPEM := validCertPEM(t, tc.domainName)
			signer := &recordingSigner{cert: certPEM, key: keyPEM}

			if err := r.createOrUpdateDomainPeer(ctx, logr.Discard(), domain, namespace, pods, signer, 29); err != nil {
				t.Fatalf("create DomainPeer for a %s Domain name: %v", tc.kind, err)
			}

			key := types.NamespacedName{Name: tc.domainName, Namespace: namespace}
			var peer rlarkv1alpha1.DomainPeer
			if err := c.Get(ctx, key, &peer); err != nil {
				t.Fatalf("get DomainPeer: %v", err)
			}

			// The API server accepted the write, so whatever is stored here is a
			// legal label value by construction. What still has to hold is that
			// it is the same value every reader derives from the Domain name.
			want := utils.ParentLabelValue(tc.domainName)
			if got := peer.Labels[domainPeerLabel]; got != want {
				t.Fatalf("DomainPeer label = %q, want %q", got, want)
			}
			if peer.Labels[domainPeerLabel] == tc.domainName {
				t.Fatalf("DomainPeer label holds the Domain name verbatim, which does not fit every name")
			}
			// The label is a digest, so the real name has to stay recoverable
			// from the ownership metadata.
			if got := utils.ParentName(&peer, rlarkv1alpha1.GroupVersion.String(), "Domain", domainPeerLabel); got != tc.domainName {
				t.Fatalf("utils.ParentName() = %q, want the Domain name %q", got, tc.domainName)
			}
			owner := metav1.GetControllerOf(&peer)
			if owner == nil || owner.Name != tc.domainName || owner.UID != domain.UID {
				t.Fatalf("DomainPeer controller reference = %#v, want Domain %q uid %q", owner, tc.domainName, domain.UID)
			}
			if got := peer.Annotations[utils.ParentUIDAnnotation]; got != string(domain.UID) {
				t.Fatalf("DomainPeer %s = %q, want %q", utils.ParentUIDAnnotation, got, domain.UID)
			}
			if !slices.Contains(indexDomainPeerByDomain(&peer), tc.domainName) {
				t.Fatalf("index keys %v do not include the Domain %q, so the Domain could not find its own peer",
					indexDomainPeerByDomain(&peer), tc.domainName)
			}
			if peer.Spec.Cert != certPEM || peer.Spec.Key != keyPEM {
				t.Fatal("DomainPeer was created without the signed credentials")
			}

			// A label selector built from the same helper has to select the peer
			// back out of a real API server, which is what the Gateway and the
			// sweeper depend on.
			var peers rlarkv1alpha1.DomainPeerList
			if err := c.List(ctx, &peers, client.InNamespace(namespace), client.MatchingLabels{domainPeerLabel: want}); err != nil {
				t.Fatalf("list DomainPeers by label: %v", err)
			}
			if len(peers.Items) != 1 || peers.Items[0].Name != tc.domainName {
				t.Fatalf("label selector %s=%s returned %d peers, want only %q", domainPeerLabel, want, len(peers.Items), tc.domainName)
			}

			// The second pass sees a converged peer: it must not re-sign and must
			// not write again, or every reconcile would churn the credentials the
			// node agent is using.
			if err := r.createOrUpdateDomainPeer(ctx, logr.Discard(), domain, namespace, pods, signer, 29); err != nil {
				t.Fatalf("second pass over a converged DomainPeer: %v", err)
			}
			if signer.calls != 1 {
				t.Fatalf("signer called %d times, want 1", signer.calls)
			}
			var settled rlarkv1alpha1.DomainPeer
			if err := c.Get(ctx, key, &settled); err != nil {
				t.Fatalf("get DomainPeer after the second pass: %v", err)
			}
			if settled.ResourceVersion != peer.ResourceVersion {
				t.Fatalf("second pass rewrote the DomainPeer: resourceVersion %s -> %s",
					peer.ResourceVersion, settled.ResourceVersion)
			}
		})
	}
}
