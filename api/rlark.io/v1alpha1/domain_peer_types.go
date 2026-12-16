package v1alpha1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// +genclient
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:path=domainpeers,scope=Namespaced,shortName=rldpeer
// +kubebuilder:printcolumn:name="PrefixLen",type=integer,JSONPath=`.spec.prefixLen`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type DomainPeer struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              DomainPeerSpec   `json:"spec,omitempty"`
	Status            DomainPeerStatus `json:"status,omitempty"`
}

type DomainPodInfo struct {
	GlobalNamespace string   `json:"globalNamespace,omitempty"`
	Namespace       string   `json:"namespace,omitempty"`
	Name            string   `json:"name,omitempty"`
	UID             string   `json:"uid,omitempty"`
	Node            string   `json:"node,omitempty"`
	IP              string   `json:"ip,omitempty"`
	LocalIP         string   `json:"localIP,omitempty"`
	Aliases         []string `json:"aliases,omitempty"`
}

type DomainPeerSpec struct {
	PrefixLen int             `json:"prefixLen,omitempty"`
	Pods      []DomainPodInfo `json:"pods,omitempty"`
	Cert      string          `json:"cert,omitempty"`
	Key       string          `json:"key,omitempty"`
	// SSHCAPublicKeys contains trusted SSH CA public keys for validating this
	// Domain's peer certificates, in OpenSSH authorized-key format. It contains
	// no CA private keys. Multiple keys allow overlapping trust during rotation.
	// The SSH certificate's SignatureKey identifies its issuer; validators look
	// up that key in this trusted list and must also check the Domain identity.
	// An absent list is not permission to trust a key supplied by a remote peer.
	// +optional
	// +listType=set
	SSHCAPublicKeys []string `json:"sshCAPublicKeys,omitempty"`
	// DeniedPeerPublicKeyFingerprints is the controller-owned effective union
	// of Domain manual key denials and current leaf-key fingerprints of disabled
	// clusters. Values use ssh.FingerprintSHA256 and identify Certificate.Key,
	// not a CA key. Consumers must obtain this list through a trusted management
	// channel; an empty list does not establish peer trust. Historical keys and existing-connection
	// termination are not covered by this field alone.
	// +optional
	// +listType=set
	DeniedPeerPublicKeyFingerprints []string `json:"deniedPeerPublicKeyFingerprints,omitempty"`
}

type DomainPeerStatus struct {
}

// +kubebuilder:object:root=true
type DomainPeerList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DomainPeer `json:"items"`
}
