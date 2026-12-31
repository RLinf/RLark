package security

// Supported certificate purposes. Each purpose has exactly one identity
// payload (admin/peer identities are supplied by the signing Server).
const (
	ProfileAdmin       = "admin"
	ProfilePeer        = "peer"
	ProfileAgent       = "agent"
	ProfileNodeService = "node-service"
	ProfileDomain      = "domain"
	ProfileSSHGuest    = "ssh-guest"
)

// CertificateIssue is a synchronous issuance request. Exactly one profile
// payload is allowed. Server-generated private keys are returned, not stored.
type CertificateIssue struct {
	Scope    *AccessScope         `json:"scope,omitempty"`
	Profile  string               `json:"profile"`
	Agent    *AgentCertificate    `json:"agent,omitempty"`
	Node     *NodeCertificate     `json:"node,omitempty"`
	Domain   *DomainCertificate   `json:"domain,omitempty"`
	SSHGuest *SSHGuestCertificate `json:"sshGuest,omitempty"`
}
type AgentCertificate struct {
	ClusterID string `json:"clusterID"`
}
type NodeCertificate struct {
	TenantID  string `json:"tenantID,omitempty"`
	ClusterID string `json:"clusterID"`
	NodeID    string `json:"nodeID"`
	Runtime   string `json:"runtime"`
}
type DomainCertificate struct {
	ClusterID string `json:"clusterID"`
	DomainID  string `json:"domainID"`
}
type SSHGuestCertificate struct {
	Subject string `json:"subject"`
	KeyID   string `json:"keyID"`
}
type CertificateResult struct {
	Type           string `json:"type"`
	SerialNumber   string `json:"serialNumber"`
	SubjectKeyID   string `json:"subjectKeyID"`
	CertificatePEM string `json:"certificatePEM"`
	PrivateKeyPEM  string `json:"privateKeyPEM"`
}
type CertificateRef struct {
	Type         string `json:"type"`
	SerialNumber string `json:"serialNumber"`
}
type SubjectMatch struct {
	Mode         string `json:"mode"`
	SubjectKeyID string `json:"subjectKeyID,omitempty"`
}
type CertificateRevocation struct {
	Certificate  CertificateRef `json:"certificate"`
	SubjectMatch SubjectMatch   `json:"subjectMatch"`
	Reason       string         `json:"reason,omitempty"`
}

func (r CertificateIssue) Validate() error {
	if r.Scope != nil && (r.Scope.ClusterUID == "" || r.Scope.TenantID == "" || (r.Profile != ProfileAgent && r.Profile != ProfileNodeService)) {
		return ErrInvalid
	}
	n := 0
	if r.Agent != nil {
		n++
	}
	if r.Node != nil {
		n++
	}
	if r.Domain != nil {
		n++
	}
	if r.SSHGuest != nil {
		n++
	}
	switch r.Profile {
	case ProfileAdmin, ProfilePeer:
		if n != 0 {
			return ErrInvalid
		}
	case ProfileAgent:
		if n != 1 || r.Agent == nil || r.Agent.ClusterID == "" {
			return ErrInvalid
		}
	case ProfileNodeService:
		if n != 1 || r.Node == nil || r.Node.ClusterID == "" || r.Node.NodeID == "" || r.Node.Runtime == "" {
			return ErrInvalid
		}
	case ProfileDomain:
		if n != 1 || r.Domain == nil || r.Domain.ClusterID == "" || r.Domain.DomainID == "" {
			return ErrInvalid
		}
	case ProfileSSHGuest:
		if n != 1 || r.SSHGuest == nil || r.SSHGuest.Subject == "" || r.SSHGuest.KeyID == "" {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}
func (r CertificateRevocation) Validate() error {
	if r.Certificate.Type != "x509" && r.Certificate.Type != "ssh" {
		return ErrInvalid
	}
	if r.Certificate.SerialNumber == "" {
		return ErrInvalid
	}
	switch r.SubjectMatch.Mode {
	case "exact":
		if r.SubjectMatch.SubjectKeyID == "" {
			return ErrInvalid
		}
	case "any":
		if r.SubjectMatch.SubjectKeyID != "" {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	return nil
}
