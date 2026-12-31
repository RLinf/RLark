package httpapi

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"k8s.io/apimachinery/pkg/types"
)

const (
	nodeServiceSignTimeout  = 20 * time.Second
	nodeServiceCASecretName = common.TLSCASecretName
)

// NodeServiceCredential is a single signing response, never persisted by Gateway.
// Its PEM fields are secrets and must not be logged or included in errors.
type NodeServiceCredential struct {
	CertPEM      string `json:"cert_pem"`
	KeyPEM       string `json:"key_pem"`
	SerialNumber string `json:"serial_number"`
}

// NodeServiceSigner performs one scoped signing attempt. A correlation ID is
// not an idempotency key: callers must not automatically retry uncertain results.
type NodeServiceSigner interface {
	Sign(context.Context, apis.NodeServiceIdentity, string, string) (NodeServiceCredential, error)
}

type httpNodeServiceSigner struct {
	address string
	client  *http.Client
}

func newHTTPNodeServiceSigner(address string, transport http.RoundTripper) *httpNodeServiceSigner {
	return &httpNodeServiceSigner{address: address, client: &http.Client{
		Transport: transport, Timeout: nodeServiceSignTimeout,
		// Never send an administrator credential or private response to a redirect target.
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

var errNodeSigningRejected = errors.New("server rejected node-service signing")

func nodeServiceSigningOrigin(address string) (*url.URL, error) {
	endpoint, err := url.Parse(address)
	if err != nil || endpoint.Scheme != "https" || endpoint.Host == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.Fragment != "" || (endpoint.Path != "" && endpoint.Path != "/") {
		return nil, fmt.Errorf("node-service signing requires a configured HTTPS Server origin")
	}
	return endpoint, nil
}

func (s *httpNodeServiceSigner) Sign(ctx context.Context, identity apis.NodeServiceIdentity, requestID, uid string) (NodeServiceCredential, error) {
	endpoint, err := nodeServiceSigningOrigin(s.address)
	if err != nil {
		return NodeServiceCredential{}, err
	}
	endpoint.Path = "/api/core/v1/certificates/issue"
	data, err := json.Marshal(security.CertificateIssue{
		Scope:   &security.AccessScope{ClusterUID: uid, TenantID: identity.TenantID},
		Profile: apis.NodeServiceRole, Node: &security.NodeCertificate{
			ClusterID: identity.ClusterID, NodeID: identity.NodeID, Runtime: string(identity.Runtime), TenantID: identity.TenantID,
		},
	})
	if err != nil {
		return NodeServiceCredential{}, fmt.Errorf("encode signing identity: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return NodeServiceCredential{}, fmt.Errorf("create signing request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(log.RequestIDHeader, requestID)
	resp, err := s.client.Do(req)
	if err != nil {
		return NodeServiceCredential{}, fmt.Errorf("call scoped signer: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// No upstream body is retained; it may contain PEM or other secrets.
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			return NodeServiceCredential{}, fmt.Errorf("%w: HTTP %d", errNodeSigningRejected, resp.StatusCode)
		}
		return NodeServiceCredential{}, fmt.Errorf("unconfirmed signing response: HTTP %d", resp.StatusCode)
	}
	data, err = io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil {
		return NodeServiceCredential{}, fmt.Errorf("read signing result: %w", err)
	}
	if len(data) > 1<<20 {
		return NodeServiceCredential{}, fmt.Errorf("signing result exceeds size limit")
	}
	var result security.CertificateResult
	if err := json.Unmarshal(data, &result); err != nil {
		return NodeServiceCredential{}, fmt.Errorf("decode signing result: %w", err)
	}
	if result.Type != "x509" {
		return NodeServiceCredential{}, fmt.Errorf("unexpected node-service certificate type")
	}
	return NodeServiceCredential{CertPEM: result.CertificatePEM, KeyPEM: result.PrivateKeyPEM, SerialNumber: result.SerialNumber}, nil
}

func validateNodeServiceCredential(result *NodeServiceCredential, caPEM []byte, identity apis.NodeServiceIdentity) error {
	pair, err := tls.X509KeyPair([]byte(result.CertPEM), []byte(result.KeyPEM))
	if err != nil || len(pair.Certificate) == 0 {
		return fmt.Errorf("invalid node-service certificate or private key")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.IsCA {
		return fmt.Errorf("invalid node-service leaf certificate")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(caPEM) {
		return fmt.Errorf("invalid signing CA")
	}
	intermediates := x509.NewCertPool()
	for _, data := range pair.Certificate[1:] {
		intermediate, err := x509.ParseCertificate(data)
		if err != nil {
			return fmt.Errorf("invalid signing chain")
		}
		intermediates.AddCert(intermediate)
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err != nil {
		return fmt.Errorf("node-service certificate is not valid for this signing CA")
	}
	meta, ok := cert.GetX509CertMeta(leaf)
	returned, err := apis.NodeIdentityFromMetadata(meta)
	if !ok || err != nil || returned != identity || len(meta) != 5 {
		return fmt.Errorf("node-service certificate identity or permissions mismatch")
	}
	serial := leaf.SerialNumber.String()
	if result.SerialNumber != "" && result.SerialNumber != serial {
		return fmt.Errorf("node-service certificate serial mismatch")
	}
	result.SerialNumber = serial
	return nil
}

type signNodeServiceCertResponse struct {
	ClusterID    string             `json:"cluster_id"`
	ClusterUID   types.UID          `json:"cluster_uid"`
	TenantID     string             `json:"tenant_id"`
	NodeID       string             `json:"node_id"`
	Runtime      v1alpha1.AgentType `json:"runtime"`
	CACert       string             `json:"ca_cert"`
	NodeCert     string             `json:"node_cert"`
	NodeKey      string             `json:"node_key"`
	ServerAddr   string             `json:"server_addr"`
	SerialNumber string             `json:"serial_number"`
}
