package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/server"
)

// certSigner issues the credentials a DomainPeer carries. The DomainPeer write
// path depends on it through this interface so it can be exercised without a
// reachable control-plane Server.
type certSigner interface {
	Sign(ctx context.Context, domainID, agentID string) ([]byte, []byte, error)
}

type credentialPolicyReader interface {
	Policy(context.Context, string, string) (server.DomainCredentialPolicy, error)
}

type policyConfigurationFailure struct {
	reason string
}

func (e *policyConfigurationFailure) Error() string {
	return fmt.Sprintf("domain credential policy configuration requires correction (reason: %s)", e.reason)
}

func (s *signer) Policy(ctx context.Context, domainID, agentID string) (server.DomainCredentialPolicy, error) {
	var policy server.DomainCredentialPolicy
	if err := s.initClient(ctx); err != nil {
		return policy, err
	}
	if s.client == nil {
		return policy, fmt.Errorf("server client is not initialized")
	}
	resp, err := s.client.DoRequestWithObject(ctx, http.MethodPost, s.client.BuildURL("api", "core", "v1", "certificates", "domain-policy"), security.DomainCertificate{DomainID: domainID, ClusterID: agentID})
	if err != nil {
		return policy, fmt.Errorf("read Domain credential policy: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusUnprocessableEntity {
			var failure security.DomainPolicyFailure
			if err := json.NewDecoder(resp.Body).Decode(&failure); err != nil {
				return policy, fmt.Errorf("domain credential policy configuration requires correction (invalid error response)")
			}
			switch failure.Reason {
			case security.DomainPolicyInvalidCA, security.DomainPolicyCAConflict,
				security.DomainPolicyInvalidFingerprint, security.DomainPolicyClusterAmbiguous,
				security.DomainPolicyClusterUnresolved, security.DomainPolicyPeerOwnershipUnproven,
				security.DomainPolicyInvalidPeerCredential, security.DomainPolicyDomainUnavailable:
			default:
				failure.Reason = "UnknownConfigurationError"
			}
			return policy, &policyConfigurationFailure{reason: failure.Reason}
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			return policy, fmt.Errorf("domain credential policy temporarily unavailable; retry later")
		}
		return policy, fmt.Errorf("domain credential policy returned %s", resp.Status)
	}
	err = json.NewDecoder(resp.Body).Decode(&policy)
	return policy, err
}

type signer struct {
	r      *Reconciler
	client *server.Client
}

func newSigner(r *Reconciler) *signer {
	return &signer{
		r: r,
	}
}

func (s *signer) initClient(ctx context.Context) error {
	if s.client != nil {
		return nil
	}
	client, err := server.NewClientFromKubernetes(ctx, s.r.ServerAddress, s.r.KubeClientConfig)
	if err != nil {
		return err
	}
	s.client = client
	return nil
}

// Sign signs the input.
func (s *signer) Sign(ctx context.Context, domainID, agentID string) ([]byte, []byte, error) {
	if err := s.initClient(ctx); err != nil {
		return nil, nil, err
	}
	if s.client == nil {
		return nil, nil, fmt.Errorf("server client is not initialized")
	}
	target := s.client.BuildURL("api", "core", "v1", "certificates", "issue")
	resp, err := s.client.DoRequestWithObject(ctx, http.MethodPost, target, security.CertificateIssue{Profile: "domain", Domain: &security.DomainCertificate{ClusterID: agentID, DomainID: domainID}})
	if err != nil {
		return nil, nil, fmt.Errorf("send sign request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != 200 {
		return nil, nil, fmt.Errorf("sign certificate failed with status: %s", resp.Status)
	}
	var respData security.CertificateResult
	if err := json.NewDecoder(resp.Body).Decode(&respData); err != nil {
		return nil, nil, fmt.Errorf("failed to decode response: %w", err)
	}
	return []byte(respData.CertificatePEM), []byte(respData.PrivateKeyPEM), nil
}
