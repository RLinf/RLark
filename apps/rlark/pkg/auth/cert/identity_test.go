package cert

import (
	"encoding/json"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestPurposeIdentityRoundTrip(t *testing.T) {
	ca, err := GenerateCA(GenerateTemplateCA())
	require.NoError(t, err)
	identities := []Identity{
		{Version: "v1", Profile: "admin", Admin: &AdminIdentity{}, Grants: Grants{Administrator: true, KubernetesImpersonation: "-"}},
		{Version: "v1", Profile: "peer", Peer: &PeerIdentity{PeerID: "server-a"}, Grants: Grants{RemoteDialerPeerToken: "token"}},
		{Version: "v1", Profile: "agent", Agent: &security.AgentCertificate{ClusterID: "a"}, Grants: Grants{Namespace: "rlark-a", RemoteDialerClientID: "a", KubernetesImpersonation: "system:serviceaccount:rlark-a:rlark-agent"}},
		{Version: "v1", Profile: "node-service", Node: &security.NodeCertificate{TenantID: "tenant", ClusterID: "a", NodeID: "n", Runtime: "Docker"}},
		{Version: "v1", Profile: "domain", Domain: &security.DomainCertificate{ClusterID: "a", DomainID: "d"}},
		{Version: "v1", Profile: "ssh-guest", SSHGuest: &security.SSHGuestCertificate{Subject: "alice", KeyID: "key-a"}},
	}
	for _, identity := range identities {
		t.Run(identity.Profile, func(t *testing.T) {
			data, err := SignIdentity(ca, identity)
			require.NoError(t, err)
			expected, err := identity.Metadata()
			require.NoError(t, err)
			var actual map[string]string
			var ok bool
			if data.SSHCert != nil {
				actual, ok = GetSSHCertMeta(data.SSHCert)
				// Server channel authorization decodes authenticated Permissions,
				// not the full SSH certificate (whose type is checked at handshake).
				projected, valid := GetSSHCertMeta(&ssh.Certificate{Permissions: data.SSHCert.Permissions})
				require.True(t, valid)
				require.Equal(t, actual, projected)
				require.Contains(t, data.SSHCert.Extensions, identitySSHExtKey)
				require.NotContains(t, data.SSHCert.Extensions, metaSSHExtKey)
			} else {
				actual, ok = GetX509CertMeta(data.Cert)
				found := false
				for _, ext := range data.Cert.Extensions {
					if ext.Id.Equal(identityX509OID) {
						found = true
					}
					require.False(t, ext.Id.Equal(metaX509OID))
				}
				require.True(t, found)
			}
			require.True(t, ok)
			require.Equal(t, expected, actual)
		})
	}
}

func TestInvalidPurposeIdentityCannotFallBackToLegacy(t *testing.T) {
	identity := Identity{Version: "v1", Profile: "domain", Domain: &security.DomainCertificate{ClusterID: "a", DomainID: "d"}}
	data, err := json.Marshal(identity)
	require.NoError(t, err)
	meta, ok := decodeIdentity(data)
	require.True(t, ok)
	require.Equal(t, "domain", meta[apis.MetaCertRole])
	for _, invalid := range []Identity{
		{Version: "v2", Profile: "domain", Domain: identity.Domain},
		{Version: "v1", Profile: "domain"},
		{Version: "v1", Profile: "domain", Domain: identity.Domain, Admin: &AdminIdentity{}},
		{Version: "v1", Profile: "domain", Domain: identity.Domain, Grants: Grants{Administrator: true}},
		{Version: "v1", Profile: "agent", Agent: &security.AgentCertificate{ClusterID: "a"}, Grants: Grants{Administrator: true}},
	} {
		encoded, err := json.Marshal(invalid)
		require.NoError(t, err)
		_, ok := decodeIdentity(encoded)
		require.False(t, ok)
	}
	_, ok = decodeIdentity([]byte(`{"version":"v1","profile":"domain","domain":{"clusterID":"a","domainID":"d","unexpected":true},"grants":{}}`))
	require.False(t, ok)
	ca, err := GenerateCA(GenerateTemplateCA())
	require.NoError(t, err)
	legacy, err := Sign(ca, "ssh", map[string]string{apis.MetaCertRole: "domain", apis.MetaDomainID: "d"})
	require.NoError(t, err)
	_, ok = GetSSHCertMeta(legacy.SSHCert)
	require.True(t, ok)
	legacy.SSHCert.Extensions[identitySSHExtKey] = `{"version":"v2"}`
	_, ok = GetSSHCertMeta(legacy.SSHCert)
	require.False(t, ok)
	x509, err := Sign(ca, "x509", map[string]string{apis.MetaCertRole: "admin"})
	require.NoError(t, err)
	_, ok = GetX509CertMeta(x509.Cert)
	require.True(t, ok)
	for idx := range x509.Cert.Extensions {
		if x509.Cert.Extensions[idx].Id.Equal(metaX509OID) {
			x509.Cert.Extensions[idx].Id = identityX509OID
		}
	}
	_, ok = GetX509CertMeta(x509.Cert)
	require.False(t, ok)
}
