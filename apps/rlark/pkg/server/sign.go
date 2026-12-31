package server

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	gocache "github.com/patrickmn/go-cache"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// Constants used by the package.
const (
	ContextKeyCertMeta = "certMeta"
)

// GetCertMetaFromContext returns the certMetaFromContext.
func GetCertMetaFromContext(ctx *gin.Context) map[string]string {
	if meta, exists := ctx.Get(ContextKeyCertMeta); exists {
		if certMeta, ok := meta.(map[string]string); ok {
			return certMeta
		}
	}
	return map[string]string{}
}

// certificateIdentity projects the validated, profile-specific contract into
// signed metadata. HTTP and local bootstrap use the same input and validation.
func (s *Server) certificateIdentity(req security.CertificateIssue) (string, map[string]string, error) {
	identity, err := s.issuanceIdentity(req)
	if err != nil {
		return "", nil, err
	}
	meta, err := identity.Metadata()
	format := "x509"
	if req.Profile == "domain" || req.Profile == "ssh-guest" {
		format = "ssh"
	}
	return format, meta, err
}

func (s *Server) issuanceIdentity(req security.CertificateIssue) (cert.Identity, error) {
	identity := cert.Identity{Version: "v1", Profile: req.Profile, Agent: req.Agent, Domain: req.Domain, SSHGuest: req.SSHGuest}
	if err := req.Validate(); err != nil {
		return identity, err
	}
	switch req.Profile {
	case security.ProfileAdmin:
		identity.Admin = &cert.AdminIdentity{}
		identity.Grants = cert.Grants{Administrator: true, KubernetesImpersonation: "-"}
	case security.ProfilePeer:
		identity.Peer = &cert.PeerIdentity{PeerID: s.dialerFactory.GetPeerID()}
		identity.Grants = cert.Grants{RemoteDialerPeerToken: s.dialerFactory.GetPeerToken()}
	case security.ProfileAgent:
		if err := apis.ValidateAgentID(req.Agent.ClusterID); err != nil {
			return identity, err
		}
		ns := apis.RLarkAgentNamespacePrefix + req.Agent.ClusterID
		identity.Grants = cert.Grants{Namespace: ns, RemoteDialerClientID: req.Agent.ClusterID, KubernetesImpersonation: "system:serviceaccount:" + ns + ":" + apis.RLarkAgentServiceAccountName}
	case apis.NodeServiceRole:
		node := *req.Node
		if node.TenantID == "" {
			node.TenantID = tenant.DefaultID
		}
		identity.Node = &node
	}
	return identity, identity.Validate()
}

func (s *Server) handleIssueCertificate(ctx *gin.Context) {
	if !auth.PermissionChecker.IsAdmin(GetCertMetaFromContext(ctx)) {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "admin permission required"})
		return
	}

	if len(s.ca) == 0 {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "no CA available"})
		return
	}

	var input security.CertificateIssue
	if err := archiveapi.DecodeRequest(ctx.Writer, ctx.Request, &input); err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	identity, err := s.issuanceIdentity(input)
	if err != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	ca := &s.ca[0]
	if input.Profile == "domain" {
		selected, policy, err := s.domainCredentialPolicy(ctx.Request.Context(), input.Domain.DomainID, input.Domain.ClusterID)
		if err != nil {
			ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "Domain credential policy unavailable"})
			return
		}
		if policy.Disabled {
			ctx.JSON(http.StatusForbidden, gin.H{"error": "cluster is disabled for Domain"})
			return
		}
		ca = selected
	}
	var record *security.AccessCredential
	if input.Scope != nil {
		input.Node = identity.Node // Register the same defaulted identity that is signed.
		record, err = s.prepareAccess(ctx.Request.Context(), input)
		if err != nil {
			ctx.JSON(http.StatusConflict, gin.H{"error": "access scope changed or unavailable"})
			return
		}
	}
	cert, err := cert.SignIdentity(ca, identity)
	if err != nil {
		ctx.JSON(http.StatusInternalServerError, gin.H{"error": "sign certificate failed"})
		return
	}
	resp := security.CertificateResult{
		Type:           "x509",
		CertificatePEM: string(cert.CertPEM),
		PrivateKeyPEM:  string(cert.KeyPEM),
	}
	if cert.Cert != nil {
		resp.SerialNumber = cert.Cert.SerialNumber.String()
		resp.SubjectKeyID = fmt.Sprintf("%x", cert.Cert.SubjectKeyId)
	} else if cert.SSHCert != nil {
		resp.Type = "ssh"
		resp.SerialNumber = fmt.Sprint(cert.SSHCert.Serial)
		resp.SubjectKeyID = cert.SSHCert.KeyId
	}
	if record != nil && s.recordAccess(ctx.Request.Context(), record, cert.Cert) != nil {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "credential registration unavailable"})
		return
	}
	ctx.Header("Cache-Control", "no-store")
	ctx.JSON(http.StatusOK, resp)
}

func (s *Server) checkCertRevoked(ctx context.Context, certType, serialNumber, subjectKeyID string) bool {
	cacheKey := fmt.Sprintf("%s:%s:%s", certType, serialNumber, subjectKeyID)
	if cached, found := s.rcCache.Get(cacheKey); found {
		ret, _ := cached.(bool)
		if ret || s.rcStore == nil {
			return ret
		}
	}
	if s.rcStore == nil {
		return false
	}
	revoked, err := s.rcStore.IsCertificateRevoked(ctx, certType, serialNumber, subjectKeyID)
	if err != nil {
		return true
	} // Store failures deny authentication and are never cached.
	if revoked {
		s.rcCache.Set(cacheKey, true, gocache.DefaultExpiration)
	}
	return revoked
}

func (s *Server) handleCertCheck(ctx *gin.Context) {
	var meta map[string]string
	if len(ctx.Request.TLS.PeerCertificates) > 0 {
		clientCert := ctx.Request.TLS.PeerCertificates[0]
		meta, _ = cert.GetX509CertMeta(clientCert)
		subjectKeyID := fmt.Sprintf("%x", clientCert.SubjectKeyId)
		if s.rcStore != nil {
			revoked, err := s.rcStore.IsCertificateRevoked(ctx.Request.Context(), "x509", clientCert.SerialNumber.String(), subjectKeyID)
			if err != nil {
				ctx.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "CredentialCheckUnavailable"})
				return
			}
			if revoked {
				ctx.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "client certificate revoked"})
				return
			}
		}
		if meta[apis.MetaCertRole] == apis.NodeServiceRole {
			now := time.Now()
			if now.Before(clientCert.NotBefore) || !now.Before(clientCert.NotAfter) {
				ctx.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "NodeCredentialExpired"})
				return
			}
			// A negative cache entry must not extend node authorization after a
			// durable revocation on another Server. Fail closed on store failures.
		}
		if s.rcStore == nil && s.checkCertRevoked(ctx, "x509", clientCert.SerialNumber.String(), subjectKeyID) {
			ctx.JSON(http.StatusUnauthorized, gin.H{"error": "client certificate revoked"})
			ctx.Abort()
			return
		}
	} else {
		ctx.JSON(http.StatusUnauthorized, gin.H{"error": "client certificate required"})
		ctx.Abort()
		return
	}

	if meta != nil {
		ctx.Set(ContextKeyCertMeta, meta)
	}
	ctx.Next()
}

func (s *Server) handleCertificateRevocation(ctx *gin.Context) {
	if !auth.PermissionChecker.IsAdmin(GetCertMetaFromContext(ctx)) {
		ctx.JSON(http.StatusForbidden, gin.H{"error": "admin permission required"})
		return
	}

	var input security.CertificateRevocation
	if err := archiveapi.DecodeRequest(ctx.Writer, ctx.Request, &input); err != nil || input.Validate() != nil {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	serial, valid := new(big.Int).SetString(input.Certificate.SerialNumber, 10)
	if !valid || serial.Sign() < 0 || (input.Certificate.Type == "ssh" && !serial.IsUint64()) {
		ctx.JSON(http.StatusBadRequest, gin.H{"error": "invalid certificate serial number"})
		return
	}
	input.Certificate.SerialNumber = serial.String()
	s.revokeCertificate(ctx, input)
}

func (s *Server) revokeCertificate(ctx *gin.Context, input security.CertificateRevocation) {
	if s.rcStore == nil {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "core revocation storage unavailable"})
		return
	}
	model := &db.RevokedCertificateModel{
		CertType:         input.Certificate.Type,
		SerialNumber:     input.Certificate.SerialNumber,
		SubjectKeyID:     input.SubjectMatch.SubjectKeyID,
		RevocationReason: input.Reason,
		RevokedAt:        time.Now(),
	}
	if err := s.rcStore.AddRevokedCertificate(ctx.Request.Context(), model); err != nil {
		ctx.JSON(http.StatusServiceUnavailable, gin.H{"error": "failed to revoke certificate"})
		return
	}
	key := fmt.Sprintf("%s:%s:%s", input.Certificate.Type, input.Certificate.SerialNumber, input.SubjectMatch.SubjectKeyID)
	s.rcCache.Set(key, true, gocache.DefaultExpiration)
	ctx.JSON(http.StatusOK, gin.H{"ok": true})
}
