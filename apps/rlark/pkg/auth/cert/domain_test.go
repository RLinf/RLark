package cert

import (
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"testing"
)

func TestDomainCertificateTrustIdentityAndDenial(t *testing.T) {
	ca, err := GenerateCA(GenerateTemplateCA())
	require.NoError(t, err)
	other, err := GenerateCA(GenerateTemplateCA())
	require.NoError(t, err)
	for _, material := range [][2]string{{string(ca.CertPEM), ""}, {"", string(ca.KeyPEM)}} {
		_, err := LoadDomainCA(material[0], material[1])
		require.Error(t, err)
	}
	defaultCA, err := LoadDomainCA("", "")
	require.NoError(t, err)
	require.Nil(t, defaultCA)
	_, err = LoadDomainCA(string(ca.CertPEM), string(other.KeyPEM))
	require.Error(t, err)
	loaded, err := LoadDomainCA(string(ca.CertPEM), string(ca.KeyPEM))
	require.NoError(t, err)
	require.NotNil(t, loaded)
	pub, err := SSHCAPublicKey(ca)
	require.NoError(t, err)
	leaf, err := Sign(ca, "ssh", map[string]string{apis.MetaCertRole: "domain", apis.MetaDomainID: "a"})
	require.NoError(t, err)
	require.NoError(t, VerifyDomainCertificate(leaf.SSHCert, "a", []string{pub}, nil))
	require.Error(t, VerifyDomainCertificate(leaf.SSHCert, "b", []string{pub}, nil))
	require.Error(t, VerifyDomainCertificate(leaf.SSHCert, "a", nil, nil))
	require.Error(t, VerifyDomainCertificate(leaf.SSHCert, "a", []string{pub}, []string{ssh.FingerprintSHA256(leaf.SSHCert.Key)}))
	leaf.SSHCert.ValidBefore = 1
	require.Error(t, VerifyDomainCertificate(leaf.SSHCert, "a", []string{pub}, nil))
}
