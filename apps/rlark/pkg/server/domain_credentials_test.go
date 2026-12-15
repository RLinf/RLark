package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/gin-gonic/gin"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"
)

func TestDomainPolicyHTTPFailureCategories(t *testing.T) {
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	for _, scenario := range []string{"invalid CA", "CA conflict", "invalid fingerprint", "unresolved cluster", "API outage"} {
		t.Run(scenario, func(t *testing.T) {
			domain := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d"}}
			reason := security.DomainPolicyUnavailable
			status := http.StatusUnprocessableEntity
			switch scenario {
			case "invalid CA":
				domain.Spec.SSHCACert = "sensitive-invalid-material"
				reason = security.DomainPolicyInvalidCA
			case "CA conflict":
				domain.Spec.SSHCACert, domain.Spec.SSHCAKey = string(ca.CertPEM), string(ca.KeyPEM)
				reason = security.DomainPolicyCAConflict
			case "invalid fingerprint":
				domain.Spec.DeniedPeerPublicKeyFingerprints = []string{"sensitive-invalid-fingerprint"}
				reason = security.DomainPolicyInvalidFingerprint
			case "unresolved cluster":
				domain.Spec.DisabledClusterIDs = []string{"missing"}
				reason = security.DomainPolicyClusterUnresolved
			case "API outage":
				status = http.StatusServiceUnavailable
			}
			client := fake.NewSimpleClientset(domain)
			if scenario == "API outage" {
				client.PrependReactor("get", "domains", func(k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, fmt.Errorf("sensitive-backend-detail")
				})
			}
			s := NewServer(DefaultConfig())
			s.ca, s.rlarkClient = []cert.Data{*ca}, client
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/core/v1/certificates/domain-policy", bytes.NewBufferString(`{"domainID":"d","clusterID":"rlark-a"}`))
			ctx.Request.Header.Set("Content-Type", "application/json")
			ctx.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAdmin: "true"})
			s.handleDomainCredentialPolicy(ctx)
			require.Equal(t, status, w.Code)
			var failure security.DomainPolicyFailure
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &failure))
			require.Equal(t, reason, failure.Reason)
			require.NotContains(t, w.Body.String(), "sensitive-")
			require.NotContains(t, w.Body.String(), string(ca.KeyPEM))
		})
	}
}

func TestDomainCredentialPolicyDedicatedCAAndDisableRecovery(t *testing.T) {
	shared, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	dedicated, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	domain := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "domain-uid"}}
	cluster := &rlark.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-business-id"}, Spec: rlark.ClusterSpec{AgentNamespace: "rlark-agent-a"}}
	client := fake.NewSimpleClientset(domain, cluster)
	s := NewServer(DefaultConfig())
	s.rlarkClient = client
	s.ca = []cert.Data{*shared}
	ca, policy, err := s.domainCredentialPolicy(t.Context(), "d", "agent-a")
	require.NoError(t, err)
	require.Equal(t, shared, ca)
	leaf, err := cert.Sign(ca, "ssh", map[string]string{apis.MetaCertRole: "domain", apis.MetaDomainID: "d", apis.MetaAgentID: "agent-a"})
	require.NoError(t, err)
	require.NoError(t, cert.VerifyDomainCertificate(leaf.SSHCert, "d", policy.PublicKeys, nil))
	peer := &rlark.DomainPeer{ObjectMeta: metav1.ObjectMeta{Name: "d", Namespace: cluster.Spec.AgentNamespace, OwnerReferences: []metav1.OwnerReference{{APIVersion: rlark.GroupVersion.String(), Kind: "Domain", Name: "d", UID: domain.UID, Controller: boolPointer(true)}}}, Spec: rlark.DomainPeerSpec{Cert: string(leaf.CertPEM)}}
	_, err = client.RlinfV1alpha1().DomainPeers(peer.Namespace).Create(t.Context(), peer, metav1.CreateOptions{})
	require.NoError(t, err)
	domain.Spec.SSHCACert = string(dedicated.CertPEM)
	domain.Spec.SSHCAKey = string(dedicated.KeyPEM)
	domain.Spec.DisabledClusterIDs = []string{cluster.Name}
	manual := ssh.FingerprintSHA256(leaf.SSHCert.Key)
	domain.Spec.DeniedPeerPublicKeyFingerprints = []string{manual}
	_, err = client.RlinfV1alpha1().Domains().Update(t.Context(), domain, metav1.UpdateOptions{})
	require.NoError(t, err)
	ca, policy, err = s.domainCredentialPolicy(t.Context(), "d", peer.Namespace)
	require.NoError(t, err)
	require.True(t, policy.Disabled)
	require.Equal(t, []string{manual}, policy.DeniedKeys)
	require.Equal(t, dedicated.CertPEM, ca.CertPEM)
	require.Error(t, cert.VerifyDomainCertificate(leaf.SSHCert, "d", policy.PublicKeys, nil))
	domain.Spec.DisabledClusterIDs = nil
	_, err = client.RlinfV1alpha1().Domains().Update(t.Context(), domain, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, policy, err = s.domainCredentialPolicy(t.Context(), "d", "agent-a")
	require.NoError(t, err)
	require.False(t, policy.Disabled)
	require.Equal(t, []string{manual}, policy.DeniedKeys)
	domain.Spec.SSHCAKey = ""
	_, err = client.RlinfV1alpha1().Domains().Update(context.Background(), domain, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, _, err = s.domainCredentialPolicy(t.Context(), "d", "agent-a")
	require.Error(t, err)
}

func boolPointer(value bool) *bool { return &value }

func TestDomainSSHAuthenticationIssuerScopeAndManualDenial(t *testing.T) {
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	shared, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "dedicated", UID: "d-uid"}, Spec: rlark.DomainSpec{SSHCACert: string(ca.CertPEM), SSHCAKey: string(ca.KeyPEM)}}
	other := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "other", UID: "other-uid"}}
	client := fake.NewSimpleClientset(d, other)
	s := NewServer(DefaultConfig())
	s.rlarkClient = client
	s.ca = []cert.Data{*shared}
	makeLeaf := func(domain string) *ssh.Certificate {
		leaf, err := cert.Sign(ca, "ssh", map[string]string{apis.MetaCertRole: "domain", apis.MetaDomainID: domain, apis.MetaAgentID: "agent-a"})
		require.NoError(t, err)
		leaf.SSHCert.ValidPrincipals = []string{"test"}
		encoded, err := ca.SignSSHCertificate(leaf.SSHCert)
		require.NoError(t, err)
		c, err := cert.DecodeSSHCertificateFromPEM(encoded)
		require.NoError(t, err)
		return c
	}
	leaf := makeLeaf("dedicated")
	require.True(t, s.sshPublicKeyAuth()(newAdmissionContext(), leaf))
	// An otherwise valid certificate from the dedicated CA cannot impersonate
	// a Domain whose authoritative trust selects another CA.
	require.False(t, s.sshPublicKeyAuth()(newAdmissionContext(), makeLeaf("other")))
	d.Spec.DeniedPeerPublicKeyFingerprints = []string{ssh.FingerprintSHA256(leaf.Key)}
	_, err = client.RlinfV1alpha1().Domains().Update(t.Context(), d, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.False(t, s.sshPublicKeyAuth()(newAdmissionContext(), leaf))
	d.Spec.DeniedPeerPublicKeyFingerprints = nil
	_, err = client.RlinfV1alpha1().Domains().Update(t.Context(), d, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.True(t, s.sshPublicKeyAuth()(newAdmissionContext(), leaf))
}

func TestDomainSignEndpointSelectsCAAndRejectsDisabledCluster(t *testing.T) {
	shared, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	dedicated, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "d", UID: "d-uid"}, Spec: rlark.DomainSpec{SSHCACert: string(dedicated.CertPEM), SSHCAKey: string(dedicated.KeyPEM)}}
	c := &rlark.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "business-id"}, Spec: rlark.ClusterSpec{AgentNamespace: "rlark-a"}}
	s := NewServer(DefaultConfig())
	s.ca = []cert.Data{*shared}
	s.rlarkClient = fake.NewSimpleClientset(d, c)
	call := func(admin bool) *httptest.ResponseRecorder {
		body, err := json.Marshal(security.CertificateIssue{Profile: "domain", Domain: &security.DomainCertificate{DomainID: "d", ClusterID: "rlark-a"}})
		require.NoError(t, err)
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/core/v1/certificates/issue", bytes.NewReader(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		if admin {
			ctx.Set(ContextKeyCertMeta, map[string]string{apis.MetaPermissionAdmin: "true"})
		}
		s.handleIssueCertificate(ctx)
		return w
	}
	require.Equal(t, http.StatusForbidden, call(false).Code)
	w := call(true)
	require.Equal(t, http.StatusOK, w.Code)
	var response security.CertificateResult
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	leaf, err := cert.DecodeSSHCertificateFromPEM([]byte(response.CertificatePEM))
	require.NoError(t, err)
	pub, err := cert.SSHCAPublicKey(dedicated)
	require.NoError(t, err)
	require.NoError(t, cert.VerifyDomainCertificate(leaf, "d", []string{pub}, nil))
	d.Spec.DisabledClusterIDs = []string{c.Name}
	_, err = s.rlarkClient.RlinfV1alpha1().Domains().Update(t.Context(), d, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, call(true).Code)
}

func TestDedicatedCARejectsRoleAndKeyReuse(t *testing.T) {
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	shared, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	d := &rlark.Domain{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "a-uid"}, Spec: rlark.DomainSpec{SSHCACert: string(ca.CertPEM), SSHCAKey: string(ca.KeyPEM)}}
	s := NewServer(DefaultConfig())
	s.ca = []cert.Data{*shared}
	s.rlarkClient = fake.NewSimpleClientset(d)
	for _, role := range []string{"ssh-guest", "admin", ""} {
		leaf, err := cert.Sign(ca, "ssh", map[string]string{apis.MetaCertRole: role, apis.MetaDomainID: "a"})
		require.NoError(t, err)
		leaf.SSHCert.ValidPrincipals = []string{"test"}
		encoded, err := ca.SignSSHCertificate(leaf.SSHCert)
		require.NoError(t, err)
		certificate, err := cert.DecodeSSHCertificateFromPEM(encoded)
		require.NoError(t, err)
		require.False(t, s.sshPublicKeyAuth()(newAdmissionContext(), certificate), role)
		// Also reject overlap with the generic trust store, not just unknown CA.
		s.ca = append(s.ca, *ca)
		require.False(t, s.sshPublicKeyAuth()(newAdmissionContext(), certificate), role)
		s.ca = s.ca[:1]
	}
	other := d.DeepCopy()
	other.Name = "b"
	other.UID = "b-uid"
	_, err = s.rlarkClient.RlinfV1alpha1().Domains().Create(t.Context(), other, metav1.CreateOptions{})
	require.NoError(t, err)
	_, _, err = s.domainCredentialPolicy(t.Context(), "a", "")
	require.Error(t, err)
	_, _, err = s.domainCredentialPolicy(t.Context(), "b", "")
	require.Error(t, err)
	err = s.rlarkClient.RlinfV1alpha1().Domains().Delete(t.Context(), "b", metav1.DeleteOptions{})
	require.NoError(t, err)
	s.ca = append(s.ca, *ca)
	_, _, err = s.domainCredentialPolicy(t.Context(), "a", "")
	require.Error(t, err)
}
