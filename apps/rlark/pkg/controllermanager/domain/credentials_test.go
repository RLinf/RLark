package domain

import (
	"context"
	"fmt"
	"testing"

	"github.com/go-logr/logr"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/server"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type policySigner struct {
	ca     *cert.Data
	policy server.DomainCredentialPolicy
	err    error
	calls  int
}

// signOnlySigner deliberately lacks Policy to exercise unsupported injection.
type signOnlySigner struct{ calls int }

func (s *signOnlySigner) Sign(context.Context, string, string) ([]byte, []byte, error) {
	s.calls++
	return nil, nil, fmt.Errorf("unexpected signing")
}

type fixedPolicySigner struct {
	recordingSigner
	policy server.DomainCredentialPolicy
}

type namespacePolicySigner struct {
	policySigner
	failures map[string]error
	requests []string
}

func (s *namespacePolicySigner) Policy(_ context.Context, _, namespace string) (server.DomainCredentialPolicy, error) {
	s.requests = append(s.requests, namespace)
	return s.policy, s.failures[namespace]
}

func TestPeerPassIsolatesNamespaceFailuresAndStopsOnSharedConfiguration(t *testing.T) {
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	pub, err := cert.SSHCAPublicKey(ca)
	require.NoError(t, err)
	for _, scenario := range []string{"namespace outage", "namespace configuration", "shared configuration", "invalid inline CA"} {
		t.Run(scenario, func(t *testing.T) {
			domain := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "domain-uid"}}
			cl := newTestClientBuilder(t).WithObjects(domain).Build()
			r := &Reconciler{Client: cl, Scheme: newTestScheme(t)}
			s := &namespacePolicySigner{
				policySigner: policySigner{ca: ca, policy: server.DomainCredentialPolicy{PublicKeys: []string{pub}}},
				failures:     map[string]error{},
			}
			switch scenario {
			case "namespace outage":
				s.failures["rlark-a"] = fmt.Errorf("API unavailable")
			case "namespace configuration":
				s.failures["rlark-a"] = &policyConfigurationFailure{reason: security.DomainPolicyClusterUnresolved}
			case "shared configuration":
				s.failures["rlark-a"] = &policyConfigurationFailure{reason: security.DomainPolicyCAConflict}
			case "invalid inline CA":
				domain.Spec.SSHCACert = "invalid"
			}
			pass := func() error {
				return r.reconcileDomainPeers(t.Context(), logr.Discard(), domain, []string{"rlark-b", "rlark-a", "rlark-b"}, nil, s, 24)
			}
			require.Error(t, pass())
			var peers rlark.DomainPeerList
			require.NoError(t, cl.List(t.Context(), &peers))
			switch scenario {
			case "namespace outage", "namespace configuration":
				require.Equal(t, []string{"rlark-a", "rlark-b"}, s.requests)
				require.Len(t, peers.Items, 1)
				require.Equal(t, "rlark-b", peers.Items[0].Namespace)
			case "shared configuration":
				require.Equal(t, []string{"rlark-a"}, s.requests)
				require.Empty(t, peers.Items)
			case "invalid inline CA":
				require.Empty(t, s.requests)
				require.Empty(t, peers.Items)
			}
			// No policy cache survives the pass; repaired inputs are read again.
			domain.Spec.SSHCACert = ""
			s.failures = nil
			s.requests = nil
			require.NoError(t, pass())
			require.Equal(t, []string{"rlark-a", "rlark-b"}, s.requests)
			require.NoError(t, cl.List(t.Context(), &peers))
			require.Len(t, peers.Items, 2)
		})
	}
}

func (s *fixedPolicySigner) Policy(context.Context, string, string) (server.DomainCredentialPolicy, error) {
	return s.policy, nil
}

func TestPeerRequiresPolicyBeforeWritingOrSigning(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing=%t", existing), func(t *testing.T) {
			domain := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "test-domain", UID: "domain-uid"}}
			cl := newTestClientBuilder(t).WithObjects(domain).Build()
			r := &Reconciler{Client: cl, Scheme: newTestScheme(t)}
			var before *rlark.DomainPeer
			if existing {
				certPEM, keyPEM := validCertPEM(t)
				before = makeDomainPeer(domain.Name, "cluster-a", certPEM, keyPEM)
				adoptDomainPeer(t, domain, before)
				require.NoError(t, cl.Create(t.Context(), before))
			}
			missing := &signOnlySigner{}
			empty := &policySigner{}
			for _, signer := range []certSigner{missing, empty} {
				require.Error(t, r.createOrUpdateDomainPeer(t.Context(), logr.Discard(), domain, "cluster-a", nil, signer, 24))
				var peers rlark.DomainPeerList
				require.NoError(t, cl.List(t.Context(), &peers))
				if existing {
					require.Len(t, peers.Items, 1)
					require.Equal(t, before.Spec, peers.Items[0].Spec)
				} else {
					require.Empty(t, peers.Items)
				}
			}
			require.Zero(t, missing.calls)
			require.Zero(t, empty.calls)
		})
	}
}

func TestPeerNewAndExistingCredentialsShareValidation(t *testing.T) {
	trusted, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	other, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	pub, err := cert.SSHCAPublicKey(trusted)
	require.NoError(t, err)
	for _, scenario := range []string{"untrusted issuer", "wrong Domain", "mismatched private key", "denied key"} {
		for _, existing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/existing=%t", scenario, existing), func(t *testing.T) {
				ca, domainID := trusted, "d"
				if scenario == "untrusted issuer" {
					ca = other
				}
				if scenario == "wrong Domain" {
					domainID = "another-domain"
				}
				leaf, err := cert.Sign(ca, "ssh", map[string]string{apis.MetaCertRole: "domain", apis.MetaDomainID: domainID, apis.MetaAgentID: "cluster-a"})
				require.NoError(t, err)
				policy := server.DomainCredentialPolicy{PublicKeys: []string{pub}}
				if scenario == "mismatched private key" {
					leaf.KeyPEM = other.KeyPEM
				}
				if scenario == "denied key" {
					policy.DeniedKeys = []string{ssh.FingerprintSHA256(leaf.SSHCert.Key)}
				}
				domain := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "domain-uid"}}
				cl := newTestClientBuilder(t).WithObjects(domain).Build()
				r := &Reconciler{Client: cl, Scheme: newTestScheme(t)}
				before := makeDomainPeer("d", "cluster-a", string(leaf.CertPEM), string(leaf.KeyPEM))
				adoptDomainPeer(t, domain, before)
				if existing {
					require.NoError(t, cl.Create(t.Context(), before))
				}
				s := &fixedPolicySigner{recordingSigner: recordingSigner{cert: before.Spec.Cert, key: before.Spec.Key}, policy: policy}
				err = r.createOrUpdateDomainPeer(t.Context(), logr.Discard(), domain, "cluster-a", nil, s, 24)
				var peers rlark.DomainPeerList
				require.NoError(t, cl.List(t.Context(), &peers))
				if existing && scenario == "denied key" {
					// Denial blocks automatic replacement, even though validation fails.
					require.NoError(t, err)
					require.Zero(t, s.calls)
					require.Equal(t, policy.DeniedKeys, peers.Items[0].Spec.DeniedPeerPublicKeyFingerprints)
				} else {
					require.Error(t, err)
					require.Equal(t, 1, s.calls)
				}
				if existing {
					require.Len(t, peers.Items, 1)
					require.Equal(t, before.Spec.Cert, peers.Items[0].Spec.Cert)
					require.Equal(t, before.Spec.Key, peers.Items[0].Spec.Key)
				} else {
					require.Empty(t, peers.Items)
				}
			})
		}
	}
}

func (s *policySigner) Policy(context.Context, string, string) (server.DomainCredentialPolicy, error) {
	return s.policy, s.err
}
func (s *policySigner) Sign(_ context.Context, d, a string) ([]byte, []byte, error) {
	s.calls++
	leaf, err := cert.Sign(s.ca, "ssh", map[string]string{apis.MetaCertRole: "domain", apis.MetaDomainID: d, apis.MetaAgentID: a})
	if err != nil {
		return nil, nil, err
	}
	return leaf.CertPEM, leaf.KeyPEM, nil
}

func TestPeerCredentialRotationDisableAndRecovery(t *testing.T) {
	scheme := newTestScheme(t)
	domain := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "domain-uid"}}
	cl := newTestClientBuilder(t).WithObjects(domain).Build()
	r := &Reconciler{Client: cl, Scheme: scheme}
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	pub, err := cert.SSHCAPublicKey(ca)
	require.NoError(t, err)
	s := &policySigner{ca: ca, policy: server.DomainCredentialPolicy{PublicKeys: []string{pub}}}
	pass := func() {
		require.NoError(t, r.createOrUpdateDomainPeer(t.Context(), logr.Discard(), domain, "rlark-a", nil, s, 24))
	}
	read := func() *rlark.DomainPeer {
		p := &rlark.DomainPeer{}
		require.NoError(t, cl.Get(t.Context(), client.ObjectKey{Namespace: "rlark-a", Name: "d"}, p))
		return p
	}
	pass()
	first := read()
	require.Equal(t, []string{pub}, first.Spec.SSHCAPublicKeys)
	pass()
	require.Equal(t, 1, s.calls)
	leaf, err := cert.DecodeSSHCertificateFromPEM([]byte(first.Spec.Cert))
	require.NoError(t, err)
	s.policy.Disabled = true
	s.policy.DeniedKeys = []string{ssh.FingerprintSHA256(leaf.Key)}
	pass()
	require.Equal(t, 1, s.calls)
	require.Equal(t, first.Spec.Cert, read().Spec.Cert)
	require.Equal(t, s.policy.DeniedKeys, read().Spec.DeniedPeerPublicKeyFingerprints)
	other, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	otherPub, err := cert.SSHCAPublicKey(other)
	require.NoError(t, err)
	s.ca = other
	s.policy.PublicKeys = []string{otherPub}
	pass()
	require.Equal(t, 1, s.calls)
	s.policy.Disabled = false
	s.policy.DeniedKeys = nil
	pass()
	require.Equal(t, 2, s.calls)
	current := read()
	require.NotEqual(t, first.Spec.Cert, current.Spec.Cert)
	require.Equal(t, s.policy.DeniedKeys, current.Spec.DeniedPeerPublicKeyFingerprints)
	pass()
	require.Equal(t, 2, s.calls)
	// A policy outage preserves the last published credentials and public data.
	before := read()
	s.err = fmt.Errorf("policy unavailable")
	require.Error(t, r.createOrUpdateDomainPeer(t.Context(), logr.Discard(), domain, "rlark-a", nil, s, 24))
	require.Equal(t, before.Spec, read().Spec)
	s.err = nil
	pass()
	require.Equal(t, 2, s.calls)
}

func TestDisabledClusterDefersPeerCreationUntilEnabled(t *testing.T) {
	domain := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "domain-uid"}}
	cl := newTestClientBuilder(t).WithObjects(domain).Build()
	r := &Reconciler{Client: cl, Scheme: newTestScheme(t)}
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	pub, err := cert.SSHCAPublicKey(ca)
	require.NoError(t, err)
	s := &policySigner{ca: ca, policy: server.DomainCredentialPolicy{PublicKeys: []string{pub}, Disabled: true}}
	for range 2 {
		require.NoError(t, r.createOrUpdateDomainPeer(t.Context(), logr.Discard(), domain, "rlark-a", nil, s, 24))
	}
	var peers rlark.DomainPeerList
	require.NoError(t, cl.List(t.Context(), &peers))
	require.Empty(t, peers.Items)
	require.Zero(t, s.calls)
	s.policy.Disabled = false
	require.NoError(t, r.createOrUpdateDomainPeer(t.Context(), logr.Discard(), domain, "rlark-a", nil, s, 24))
	require.NoError(t, cl.List(t.Context(), &peers))
	require.Len(t, peers.Items, 1)
	require.NotEmpty(t, peers.Items[0].Spec.Cert)
	require.NotEmpty(t, peers.Items[0].Spec.Key)
	require.Equal(t, 1, s.calls)
}
