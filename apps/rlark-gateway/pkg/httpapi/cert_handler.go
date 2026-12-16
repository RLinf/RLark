package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/proxy"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type signAgentCertRequest struct {
	ClusterID string `json:"cluster_id" binding:"required"`
}

type signAgentCertResponse struct {
	ClusterID  string `json:"cluster_id"`
	CACert     string `json:"ca_cert"`
	AgentCert  string `json:"agent_cert"`
	AgentKey   string `json:"agent_key"`
	ServerAddr string `json:"server_addr"`
}

func (g *Gateway) handleSignAgentCert(c *gin.Context) {
	logger := log.FromContext(c.Request.Context())

	var req signAgentCertRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "cluster_id is required")
		return
	}

	if err := apis.ValidateAgentID(req.ClusterID); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return
	}

	if g.config.ServerAddress == "" {
		respondError(c, http.StatusInternalServerError, CodeNotConfigured, "server-address is not configured")
		return
	}

	_, _, caCertPEM, err := g.getKCPAdminCerts()
	if err != nil {
		logger.Error(err, "failed to get KCP admin certificates")
		respondError(c, http.StatusInternalServerError, CodeInternalError, fmt.Sprintf("get admin cert: %v", err))
		return
	}

	agentCertPEM, agentKeyPEM, err := g.signCertViaServer(c.Request.Context(), req.ClusterID)
	if err != nil {
		logger.Error(err, "failed to sign agent certificate")
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, fmt.Sprintf("sign agent cert: %v", err))
		return
	}

	if err := g.storeAgentCertSecret(c.Request.Context(), req.ClusterID, caCertPEM, []byte(agentCertPEM), []byte(agentKeyPEM)); err != nil {
		logger.Error(err, "failed to store agent cert secret")
	} else {
		logger.Info("agent cert stored as secret", log.FieldCluster, req.ClusterID)
	}

	c.JSON(http.StatusOK, signAgentCertResponse{
		ClusterID:  req.ClusterID,
		CACert:     string(caCertPEM),
		AgentCert:  agentCertPEM,
		AgentKey:   agentKeyPEM,
		ServerAddr: g.config.ServerAddress,
	})
}

func (g *Gateway) storeAgentCertSecret(ctx context.Context, clusterID string, caCert, agentCert, agentKey []byte) error {
	if g.rawClient == nil {
		return fmt.Errorf("raw kubernetes client not initialized")
	}
	secretName := "rlark-agent-cert-" + clusterID
	namespace := g.managementNamespace()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: namespace,
			Labels: map[string]string{
				common.AgentCertLabelKey: common.AgentCertLabelValue,
			},
			Annotations: map[string]string{
				"rlark.io/cluster-id": clusterID,
			},
		},
		Data: map[string][]byte{
			"ca.crt":  caCert,
			"tls.crt": agentCert,
			"tls.key": agentKey,
		},
	}
	_, err := g.rawClient.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
	if err != nil {
		_, updateErr := g.rawClient.CoreV1().Secrets(namespace).Update(ctx, secret, metav1.UpdateOptions{})
		if updateErr != nil {
			return fmt.Errorf("create/update secret %s: %w", secretName, updateErr)
		}
		return nil
	}
	return nil
}

type agentCertListItem struct {
	ClusterID  string `json:"cluster_id"`
	CreatedAt  string `json:"created_at"`
	ServerAddr string `json:"server_addr"`
}

func (g *Gateway) handleListAgentCerts(c *gin.Context) {
	if g.rawClient == nil {
		respondError(c, http.StatusInternalServerError, CodeNotConfigured, "raw kubernetes client not initialized")
		return
	}
	ctx := c.Request.Context()
	secretList, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).List(ctx, metav1.ListOptions{
		LabelSelector: labels.FormatLabels(map[string]string{common.AgentCertLabelKey: common.AgentCertLabelValue}),
	})
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, fmt.Sprintf("list secrets: %v", err))
		return
	}
	items := make([]agentCertListItem, 0, len(secretList.Items))
	for _, s := range secretList.Items {
		clusterID := s.Annotations["rlark.io/cluster-id"]
		if clusterID == "" {
			clusterID = strings.TrimPrefix(s.Name, "rlark-agent-cert-")
		}
		items = append(items, agentCertListItem{
			ClusterID:  clusterID,
			CreatedAt:  s.CreationTimestamp.Format(time.RFC3339),
			ServerAddr: g.config.ServerAddress,
		})
	}
	c.JSON(http.StatusOK, items)
}

func (g *Gateway) handleGetAgentCert(c *gin.Context) {
	if g.rawClient == nil {
		respondError(c, http.StatusInternalServerError, CodeNotConfigured, "raw kubernetes client not initialized")
		return
	}
	clusterID := c.Param("cluster_id")
	if clusterID == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "cluster_id is required")
		return
	}
	ctx := c.Request.Context()
	secretName := "rlark-agent-cert-" + clusterID
	secret, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(ctx, secretName, metav1.GetOptions{})
	if err != nil {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, fmt.Sprintf("secret not found: %v", err))
		return
	}
	c.JSON(http.StatusOK, signAgentCertResponse{
		ClusterID:  clusterID,
		CACert:     string(secret.Data["ca.crt"]),
		AgentCert:  string(secret.Data["tls.crt"]),
		AgentKey:   string(secret.Data["tls.key"]),
		ServerAddr: g.config.ServerAddress,
	})
}

func (g *Gateway) getKCPAdminCerts() (certPEM, keyPEM, caPEM []byte, err error) {
	return proxy.AdminCertificates(g.rawClient, g.managementNamespace())
}

func (g *Gateway) signCertViaServer(ctx context.Context, clusterID string) (certPEM, keyPEM string, err error) {
	body, status, err := g.callCoreSecurity(ctx, http.MethodPost, "/api/core/v1/certificates/issue", nil, security.CertificateIssue{Profile: "agent", Agent: &security.AgentCertificate{ClusterID: clusterID}})
	if err != nil {
		return "", "", fmt.Errorf("call core certificate issuer: %w", err)
	}
	if status != http.StatusOK {
		return "", "", fmt.Errorf("core certificate issuance failed: HTTP %d", status)
	}
	var signResp security.CertificateResult
	if err := json.Unmarshal(body, &signResp); err != nil {
		return "", "", fmt.Errorf("unmarshal sign response: %w", err)
	}

	if signResp.CertificatePEM == "" || signResp.PrivateKeyPEM == "" {
		return "", "", fmt.Errorf("incomplete core certificate response")
	}
	return signResp.CertificatePEM, signResp.PrivateKeyPEM, nil
}

func (g *Gateway) handleRevokeCertificate(c *gin.Context) {
	var req struct {
		CertType     string `json:"cert_type"`
		SerialNumber string `json:"serial_number"`
		SubjectKeyID string `json:"subject_key_id"`
		Reason       string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "invalid request body")
		return
	}
	mode := "exact"
	if req.SubjectKeyID == "" {
		mode = "any"
	}
	g.forwardCoreSecurity(c, "/api/core/v1/certificates/revocations", security.CertificateRevocation{Certificate: security.CertificateRef{Type: req.CertType, SerialNumber: req.SerialNumber}, SubjectMatch: security.SubjectMatch{Mode: mode, SubjectKeyID: req.SubjectKeyID}, Reason: req.Reason})
}
