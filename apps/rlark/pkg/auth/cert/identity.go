package cert

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
)

// Identity is the v1 signed identity envelope. Exactly one purpose payload is
// present. Grants are separate from identity and are issued by trusted Server
// policy, never copied from a certificate-issuance request.
type Identity struct {
	Version  string                        `json:"version"`
	Profile  string                        `json:"profile"`
	Admin    *AdminIdentity                `json:"admin,omitempty"`
	Peer     *PeerIdentity                 `json:"peer,omitempty"`
	Agent    *security.AgentCertificate    `json:"agent,omitempty"`
	Node     *security.NodeCertificate     `json:"node,omitempty"`
	Domain   *security.DomainCertificate   `json:"domain,omitempty"`
	SSHGuest *security.SSHGuestCertificate `json:"sshGuest,omitempty"`
	Grants   Grants                        `json:"grants"`
}

type AdminIdentity struct{}
type PeerIdentity struct {
	PeerID string `json:"peerID"`
}
type Grants struct {
	Administrator           bool   `json:"administrator,omitempty"`
	KubernetesImpersonation string `json:"kubernetesImpersonation,omitempty"`
	Namespace               string `json:"namespace,omitempty"`
	RemoteDialerClientID    string `json:"remoteDialerClientID,omitempty"`
	RemoteDialerPeerToken   string `json:"remoteDialerPeerToken,omitempty"`
}

func (i Identity) Validate() error {
	if i.Version != "v1" {
		return fmt.Errorf("unsupported certificate identity version")
	}
	n := 0
	for _, present := range []bool{i.Admin != nil, i.Peer != nil, i.Agent != nil, i.Node != nil, i.Domain != nil, i.SSHGuest != nil} {
		if present {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("certificate identity requires one purpose payload")
	}
	request := security.CertificateIssue{Profile: i.Profile, Agent: i.Agent, Node: i.Node, Domain: i.Domain, SSHGuest: i.SSHGuest}
	if err := request.Validate(); err != nil {
		return fmt.Errorf("invalid certificate purpose identity: %w", err)
	}
	switch i.Profile {
	case security.ProfileAdmin:
		if i.Admin == nil || i.Grants != (Grants{Administrator: true, KubernetesImpersonation: "-"}) {
			return fmt.Errorf("invalid admin identity or grants")
		}
	case security.ProfilePeer:
		if i.Peer == nil || i.Peer.PeerID == "" || i.Grants.RemoteDialerPeerToken == "" || i.Grants != (Grants{RemoteDialerPeerToken: i.Grants.RemoteDialerPeerToken}) {
			return fmt.Errorf("invalid peer identity or grants")
		}
	case security.ProfileAgent:
		ns := apis.RLarkAgentNamespacePrefix + i.Agent.ClusterID
		if i.Grants != (Grants{Namespace: ns, RemoteDialerClientID: i.Agent.ClusterID, KubernetesImpersonation: "system:serviceaccount:" + ns + ":" + apis.RLarkAgentServiceAccountName}) {
			return fmt.Errorf("invalid agent grants")
		}
	case security.ProfileNodeService:
		if _, err := apis.NodeIdentityFromMetadata(i.metadata()); err != nil {
			return err
		}
		fallthrough
	case security.ProfileDomain, security.ProfileSSHGuest:
		if i.Grants != (Grants{}) {
			return fmt.Errorf("certificate purpose does not allow grants")
		}
	}
	return nil
}

// Metadata is the compatibility projection for existing consumers. No caller
// receives privileges from an invalid envelope.
func (i Identity) Metadata() (map[string]string, error) {
	if err := i.Validate(); err != nil {
		return nil, err
	}
	return i.metadata(), nil
}
func (i Identity) metadata() map[string]string {
	m := map[string]string{apis.MetaCertRole: i.Profile}
	switch i.Profile {
	case security.ProfileAdmin:
		m[apis.MetaPermissionAdmin] = "true"
		m[apis.MetaKubernetesImpersonation] = i.Grants.KubernetesImpersonation
	case security.ProfilePeer:
		if i.Peer != nil {
			m[apis.MetaRemoteDialerPeerID] = i.Peer.PeerID
		}
		m[apis.MetaRemoteDialerPeerToken] = i.Grants.RemoteDialerPeerToken
	case security.ProfileAgent:
		if i.Agent != nil {
			m[apis.MetaAgentID] = i.Agent.ClusterID
		}
		m[apis.MetaNamespace] = i.Grants.Namespace
		m[apis.MetaRemoteDialerClientID] = i.Grants.RemoteDialerClientID
		m[apis.MetaKubernetesImpersonation] = i.Grants.KubernetesImpersonation
	case security.ProfileNodeService:
		if i.Node != nil {
			m[apis.MetaAgentID] = i.Node.ClusterID
			m[apis.MetaNodeID] = i.Node.NodeID
			m[apis.MetaNodeRuntime] = i.Node.Runtime
			m[apis.MetaNodeTenantID] = i.Node.TenantID
		}
	case security.ProfileDomain:
		if i.Domain != nil {
			m[apis.MetaAgentID] = i.Domain.ClusterID
			m[apis.MetaDomainID] = i.Domain.DomainID
		}
	case security.ProfileSSHGuest:
		if i.SSHGuest != nil {
			m[apis.MetaUserID] = i.SSHGuest.Subject
			m[apis.MetaUserKeyID] = i.SSHGuest.KeyID
		}
	}
	return m
}

func decodeIdentity(data []byte) (map[string]string, bool) {
	var identity Identity
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if d.Decode(&identity) != nil || d.Decode(new(any)) != io.EOF {
		return nil, false
	}
	m, err := identity.Metadata()
	return m, err == nil
}
