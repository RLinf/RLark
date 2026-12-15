package security

// Domain policy failures expose bounded reasons, never internal error details.
const (
	DomainPolicyInvalidCA             = "InvalidCA"
	DomainPolicyCAConflict            = "CAConflict"
	DomainPolicyInvalidFingerprint    = "InvalidFingerprint"
	DomainPolicyClusterAmbiguous      = "ClusterAmbiguous"
	DomainPolicyClusterUnresolved     = "ClusterUnresolved"
	DomainPolicyPeerOwnershipUnproven = "PeerOwnershipUnproven"
	DomainPolicyInvalidPeerCredential = "InvalidPeerCredential"
	DomainPolicyDomainUnavailable     = "DomainUnavailable"
	DomainPolicyUnavailable           = "PolicyUnavailable"
)

type DomainPolicyFailure struct {
	Error  string `json:"error"`
	Reason string `json:"reason"`
}
