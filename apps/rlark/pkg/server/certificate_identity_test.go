package server

import (
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
)

func TestIssuancePurposeIdentityAndLegacyProjection(t *testing.T) {
	s := NewServer(DefaultConfig())
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	requests := []security.CertificateIssue{
		{Profile: security.ProfileAdmin},
		{Profile: security.ProfilePeer},
		{Profile: security.ProfileAgent, Agent: &security.AgentCertificate{ClusterID: "a"}},
		{Profile: security.ProfileNodeService, Node: &security.NodeCertificate{ClusterID: "a", NodeID: "n", Runtime: "Docker"}},
		{Profile: security.ProfileDomain, Domain: &security.DomainCertificate{ClusterID: "a", DomainID: "d"}},
		{Profile: security.ProfileSSHGuest, SSHGuest: &security.SSHGuestCertificate{Subject: "alice", KeyID: "k"}},
	}
	for _, req := range requests {
		t.Run(req.Profile, func(t *testing.T) {
			identity, err := s.issuanceIdentity(req)
			require.NoError(t, err)
			format, expected, err := s.certificateIdentity(req)
			require.NoError(t, err)
			leaf, err := cert.SignIdentity(ca, identity)
			require.NoError(t, err)
			var actual map[string]string
			var ok bool
			if format == "ssh" {
				actual, ok = cert.GetSSHCertMeta(leaf.SSHCert)
			} else {
				actual, ok = cert.GetX509CertMeta(leaf.Cert)
			}
			require.True(t, ok)
			require.Equal(t, expected, actual)
			if req.Node != nil {
				require.Empty(t, req.Node.TenantID)
				require.NotEmpty(t, identity.Node.TenantID)
			}
		})
	}
	_, err = s.issuanceIdentity(security.CertificateIssue{Profile: security.ProfileDomain, Agent: &security.AgentCertificate{ClusterID: "a"}})
	require.Error(t, err)
	_, err = s.issuanceIdentity(security.CertificateIssue{Profile: security.ProfileNodeService, Node: &security.NodeCertificate{ClusterID: "a", NodeID: "n", Runtime: "Unsupported"}})
	require.Error(t, err)
}

func TestAgentIDFormatValidationIsIssuanceOnly(t *testing.T) {
	s := NewServer(DefaultConfig())
	_, err := s.issuanceIdentity(security.CertificateIssue{Profile: security.ProfileAgent, Agent: &security.AgentCertificate{ClusterID: "GB300"}})
	require.ErrorContains(t, err, "agent ID")

	// Existing Agent identity decoding retains its original contract.
	identity := cert.Identity{
		Version: "v1", Profile: security.ProfileAgent,
		Agent:  &security.AgentCertificate{ClusterID: "GB300"},
		Grants: cert.Grants{Namespace: "rlark-GB300", RemoteDialerClientID: "GB300", KubernetesImpersonation: "system:serviceaccount:rlark-GB300:rlark-agent"},
	}
	meta, err := identity.Metadata()
	require.NoError(t, err)
	require.Equal(t, "GB300", meta["agent-id"])

	// Domain issuance and node-service identity keep their existing validation.
	_, err = s.issuanceIdentity(security.CertificateIssue{Profile: security.ProfileDomain, Domain: &security.DomainCertificate{ClusterID: "GB300", DomainID: "d"}})
	require.NoError(t, err)
	_, err = s.issuanceIdentity(security.CertificateIssue{Profile: security.ProfileNodeService, Node: &security.NodeCertificate{ClusterID: "-lab", NodeID: "n", Runtime: "Raw"}})
	require.NoError(t, err)
}
