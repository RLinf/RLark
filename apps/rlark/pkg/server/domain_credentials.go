package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"golang.org/x/crypto/ssh"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DomainCredentialPolicy contains public verification data only. Disabled is
// scoped to the requested cluster; cluster policy itself is not distributed.
type DomainCredentialPolicy struct {
	PublicKeys []string `json:"publicKeys"`
	DeniedKeys []string `json:"deniedKeys"`
	Disabled   bool     `json:"disabled"`
}

type domainPolicyConfigurationError struct {
	reason string
	err    error
}

func (e *domainPolicyConfigurationError) Error() string { return e.err.Error() }
func (e *domainPolicyConfigurationError) Unwrap() error { return e.err }
func policyConfigurationError(reason string, err error) error {
	return &domainPolicyConfigurationError{reason: reason, err: err}
}

func (s *Server) domainCredentialPolicy(ctx context.Context, domainID, clientID string) (*cert.Data, DomainCredentialPolicy, error) {
	var policy DomainCredentialPolicy
	if s.rlarkClient == nil {
		return nil, policy, fmt.Errorf("domain policy client unavailable")
	}
	domain, err := s.rlarkClient.RlinfV1alpha1().Domains().Get(ctx, domainID, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, policy, policyConfigurationError(security.DomainPolicyDomainUnavailable, err)
		}
		return nil, policy, fmt.Errorf("read Domain: %w", err)
	}
	if domain.DeletionTimestamp != nil {
		return nil, policy, policyConfigurationError(security.DomainPolicyDomainUnavailable, fmt.Errorf("domain is deleting"))
	}
	ca, err := cert.LoadDomainCA(domain.Spec.SSHCACert, domain.Spec.SSHCAKey)
	if err != nil {
		return nil, policy, policyConfigurationError(security.DomainPolicyInvalidCA, err)
	}
	if ca == nil {
		if len(s.ca) == 0 {
			return nil, policy, fmt.Errorf("no shared client CA available")
		}
		ca = &s.ca[0]
	}
	if err := s.validateDomainCAIsolation(ctx, domain, ca); err != nil {
		return nil, policy, err
	}
	key, err := cert.SSHCAPublicKey(ca)
	if err != nil {
		return nil, policy, err
	}
	policy.PublicKeys = []string{key}
	policy.DeniedKeys = append([]string(nil), domain.Spec.DeniedPeerPublicKeyFingerprints...)
	for _, fingerprint := range policy.DeniedKeys {
		if !validSSHFingerprint(fingerprint) {
			return nil, policy, policyConfigurationError(security.DomainPolicyInvalidFingerprint, fmt.Errorf("invalid denied peer public key fingerprint"))
		}
	}
	if len(domain.Spec.DisabledClusterIDs) > 0 {
		clusters, err := s.rlarkClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, policy, fmt.Errorf("read Cluster membership: %w", err)
		}
		disabledNamespaces := make(map[string]bool)
		owners := make(map[string]string)
		for _, cluster := range clusters.Items {
			ns := cluster.Spec.AgentNamespace
			if other := owners[ns]; other != "" && other != cluster.Name {
				return nil, policy, policyConfigurationError(security.DomainPolicyClusterAmbiguous, fmt.Errorf("ambiguous Cluster namespace"))
			}
			owners[ns] = cluster.Name
			if slices.Contains(domain.Spec.DisabledClusterIDs, cluster.Name) {
				disabledNamespaces[ns] = true
			}
		}
		for _, id := range domain.Spec.DisabledClusterIDs {
			found := false
			for _, c := range clusters.Items {
				if c.Name == id {
					found = true
				}
			}
			if !found {
				return nil, policy, policyConfigurationError(security.DomainPolicyClusterUnresolved, fmt.Errorf("disabled Cluster is unresolved"))
			}
		}
		// Existing callers use either the management namespace or its Agent ID.
		if clientID != "" && owners[clientID] == "" && owners[apis.RLarkAgentNamespacePrefix+clientID] == "" {
			return nil, policy, policyConfigurationError(security.DomainPolicyClusterUnresolved, fmt.Errorf("requesting Cluster is unresolved"))
		}
		policy.Disabled = disabledNamespaces[clientID] || disabledNamespaces[apis.RLarkAgentNamespacePrefix+clientID]
		peers, err := s.rlarkClient.RlinfV1alpha1().DomainPeers("").List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, policy, fmt.Errorf("read Domain peer keys: %w", err)
		}
		for _, peer := range peers.Items {
			if peer.Name != domain.Name || !disabledNamespaces[peer.Namespace] {
				continue
			}
			owner := metav1.GetControllerOf(&peer)
			if owner == nil || owner.UID != domain.UID || owner.Kind != "Domain" || owner.APIVersion != rlark.GroupVersion.String() {
				return nil, policy, policyConfigurationError(security.DomainPolicyPeerOwnershipUnproven, fmt.Errorf("disabled peer ownership is unproven"))
			}
			if peer.Spec.Cert == "" {
				continue
			}
			leaf, err := cert.DecodeSSHCertificateFromPEM([]byte(peer.Spec.Cert))
			if err != nil {
				return nil, policy, policyConfigurationError(security.DomainPolicyInvalidPeerCredential, fmt.Errorf("invalid disabled peer certificate"))
			}
			policy.DeniedKeys = append(policy.DeniedKeys, ssh.FingerprintSHA256(leaf.Key))
		}
	}
	sort.Strings(policy.DeniedKeys)
	policy.DeniedKeys = slices.Compact(policy.DeniedKeys)
	return ca, policy, nil
}

// A dedicated signing key must not overlap another Domain or a shared user CA.
// Otherwise its holder could issue identities in that other trust scope.
func (s *Server) validateDomainCAIsolation(ctx context.Context, domain *rlark.Domain, selected *cert.Data) error {
	selectedKey, err := cert.SSHCAPublicKey(selected)
	if err != nil {
		return err
	}
	dedicated := domain.Spec.SSHCACert != ""
	if dedicated {
		for i := range s.ca {
			sharedKey, err := cert.SSHCAPublicKey(&s.ca[i])
			if err != nil {
				return err
			}
			if sharedKey == selectedKey {
				return policyConfigurationError(security.DomainPolicyCAConflict, fmt.Errorf("dedicated domain CA overlaps a shared client CA"))
			}
		}
	}
	domains, err := s.rlarkClient.RlinfV1alpha1().Domains().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("read domain CA bindings: %w", err)
	}
	for _, other := range domains.Items {
		if other.Name == domain.Name || other.Spec.SSHCACert == "" {
			continue
		}
		certificate, err := cert.DecodeCertificateFromPEM([]byte(other.Spec.SSHCACert))
		if err != nil {
			return policyConfigurationError(security.DomainPolicyInvalidCA, fmt.Errorf("invalid domain CA binding"))
		}
		otherKey, err := cert.SSHCAPublicKey(&cert.Data{Cert: certificate})
		if err != nil {
			return policyConfigurationError(security.DomainPolicyInvalidCA, err)
		}
		if otherKey == selectedKey {
			return policyConfigurationError(security.DomainPolicyCAConflict, fmt.Errorf("domain CA key is bound to another domain"))
		}
	}
	return nil
}

func validSSHFingerprint(value string) bool {
	// OpenSSH SHA256 fingerprints use unpadded base64 of a 32-byte digest.
	if !strings.HasPrefix(value, "SHA256:") {
		return false
	}
	data, err := base64.RawStdEncoding.DecodeString(value[7:])
	return err == nil && len(data) == 32
}

func (s *Server) rejectDedicatedIssuerForOtherRole(ctx context.Context, certificate *ssh.Certificate) error {
	if certificate.SignatureKey == nil {
		return fmt.Errorf("missing SSH issuer")
	}
	domains, err := s.rlarkClient.RlinfV1alpha1().Domains().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("read domain CA bindings: %w", err)
	}
	for _, domain := range domains.Items {
		if domain.Spec.SSHCACert == "" {
			continue
		}
		ca, err := cert.DecodeCertificateFromPEM([]byte(domain.Spec.SSHCACert))
		if err != nil {
			return fmt.Errorf("invalid domain CA binding")
		}
		key, err := ssh.NewPublicKey(ca.PublicKey)
		if err != nil {
			return err
		}
		if ssh.FingerprintSHA256(key) == ssh.FingerprintSHA256(certificate.SignatureKey) {
			return fmt.Errorf("dedicated domain CA cannot issue other roles")
		}
	}
	return nil
}

func (s *Server) handleDomainCredentialPolicy(ctx *gin.Context) {
	if !auth.PermissionChecker.IsAdmin(GetCertMetaFromContext(ctx)) {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "admin permission required"})
		return
	}
	var req security.DomainCertificate
	if err := archiveapi.DecodeRequest(ctx.Writer, ctx.Request, &req); err != nil || req.DomainID == "" || req.ClusterID == "" {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "domainID and clusterID are required"})
		return
	}
	_, policy, err := s.domainCredentialPolicy(ctx.Request.Context(), req.DomainID, req.ClusterID)
	if err != nil {
		var configuration *domainPolicyConfigurationError
		if errors.As(err, &configuration) {
			ctx.JSON(http.StatusUnprocessableEntity, security.DomainPolicyFailure{Error: "Domain credential policy configuration requires correction", Reason: configuration.reason})
		} else {
			ctx.JSON(http.StatusServiceUnavailable, security.DomainPolicyFailure{Error: "Domain credential policy unavailable", Reason: security.DomainPolicyUnavailable})
		}
		return
	}
	ctx.JSON(http.StatusOK, policy)
}
