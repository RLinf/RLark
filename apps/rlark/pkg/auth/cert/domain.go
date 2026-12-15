package cert

import (
	"bytes"
	"crypto/x509"
	"fmt"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"golang.org/x/crypto/ssh"
)

// LoadDomainCA validates optional inline CA material. Only a completely absent
// pair selects the shared CA; malformed dedicated configuration fails closed.
func LoadDomainCA(certPEM, keyPEM string) (*Data, error) {
	if certPEM == "" && keyPEM == "" {
		return nil, nil
	}
	if certPEM == "" || keyPEM == "" {
		return nil, fmt.Errorf("both sshCACert and sshCAKey are required")
	}
	d, err := LoadData([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, fmt.Errorf("invalid Domain CA material")
	}
	if d.Cert == nil || !d.Cert.IsCA || !d.Cert.BasicConstraintsValid || d.Cert.KeyUsage&x509.KeyUsageCertSign == 0 || !d.IsValid() {
		return nil, fmt.Errorf("domain CA must be a currently valid X.509 signing CA")
	}
	pub, err := ssh.NewPublicKey(d.Cert.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("unsupported Domain CA public key")
	}
	keyPub, err := ssh.NewPublicKey(d.Key.Public())
	if err != nil || !bytes.Equal(pub.Marshal(), keyPub.Marshal()) {
		return nil, fmt.Errorf("domain CA certificate and private key do not match")
	}
	return d, nil
}

// SSHCAPublicKey exports only the CA public key, in authorized-key format.
func SSHCAPublicKey(d *Data) (string, error) {
	if d == nil || d.Cert == nil {
		return "", fmt.Errorf("CA certificate is required")
	}
	key, err := ssh.NewPublicKey(d.Cert.PublicKey)
	if err != nil {
		return "", fmt.Errorf("unsupported CA public key: %w", err)
	}
	return string(ssh.MarshalAuthorizedKey(key)), nil
}

// DomainCertificateAuthority resolves the certificate's SignatureKey through a
// trusted, Domain-scoped fingerprint index. This checks identity and denials;
// callers must still verify signature, validity and proof of key possession.
func DomainCertificateAuthority(c *ssh.Certificate, domain string, publicKeys, denied []string) (ssh.PublicKey, error) {
	if c == nil || c.Key == nil {
		return nil, fmt.Errorf("missing domain peer certificate or public key")
	}
	meta, ok := GetSSHCertMeta(c)
	if !ok || meta[apis.MetaCertRole] != "domain" || meta[apis.MetaDomainID] != domain || domain == "" || c.CertType != ssh.UserCert {
		return nil, fmt.Errorf("domain certificate identity mismatch")
	}
	if slices.Contains(denied, ssh.FingerprintSHA256(c.Key)) {
		return nil, fmt.Errorf("domain peer key is denied")
	}
	index := make(map[string]ssh.PublicKey, len(publicKeys))
	for _, encoded := range publicKeys {
		key, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(encoded))
		if err != nil || len(bytes.TrimSpace(rest)) != 0 {
			return nil, fmt.Errorf("invalid trusted Domain CA public key")
		}
		if _, isCert := key.(*ssh.Certificate); isCert {
			return nil, fmt.Errorf("trusted Domain CA must be a public key, not a certificate")
		}
		index[ssh.FingerprintSHA256(key)] = key
	}
	if c.SignatureKey == nil {
		return nil, fmt.Errorf("domain certificate has no issuer")
	}
	key := index[ssh.FingerprintSHA256(c.SignatureKey)]
	if key == nil || !bytes.Equal(key.Marshal(), c.SignatureKey.Marshal()) {
		return nil, fmt.Errorf("untrusted Domain certificate issuer")
	}
	return key, nil
}

// SSHCredentialKeyMatches rejects persisted credentials with mismatched leaf
// private material; validity alone does not establish key agreement.
func SSHCredentialKeyMatches(d *Data) bool {
	if d == nil || d.SSHCert == nil || d.SSHCert.Key == nil || d.Key == nil {
		return false
	}
	pub, err := ssh.NewPublicKey(d.Key.Public())
	return err == nil && bytes.Equal(pub.Marshal(), d.SSHCert.Key.Marshal())
}

// VerifyDomainCertificate validates a DomainPeer certificate against trusted
// management-plane policy. It does not prove that a remote caller holds the
// private key; SSH authentication supplies that proof.
func VerifyDomainCertificate(c *ssh.Certificate, domain string, publicKeys, denied []string) error {
	authority, err := DomainCertificateAuthority(c, domain, publicKeys, denied)
	if err != nil {
		return err
	}
	checker := ssh.CertChecker{Clock: time.Now, IsUserAuthority: func(key ssh.PublicKey) bool {
		return bytes.Equal(key.Marshal(), authority.Marshal())
	}}
	return checker.CheckCert("client", c)
}
