package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark-gateway/pkg/proxy"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type signAgentCertRequest struct {
	security.AccessQuery
}

func (g *Gateway) handleAccessCredentials(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	q := security.AccessPage{AccessQuery: security.AccessQuery{ClusterID: c.Query("cluster_id"), AccessScope: security.AccessScope{ClusterUID: c.Query("cluster_uid"), TenantID: c.Query("tenant_id")}}, Continue: c.Query("continue")}
	path := "/api/core/v1/certificates/access"
	if id := c.Param("id"); id != "" {
		if _, err := hex.DecodeString(id); err != nil || len(id) != 64 {
			respondError(c, 400, CodeInvalidRequest, "invalid credential ID")
			return
		}
		path += "/" + id + "/revoke"
	}
	if q.ClusterUID == "" || q.TenantID == "" || apis.ValidateAgentID(q.ClusterID) != nil {
		respondError(c, 400, CodeInvalidRequest, "invalid access scope")
		return
	}
	data, status, err := g.callCoreSecurity(c.Request.Context(), http.MethodPost, path, nil, q)
	if err != nil {
		respondError(c, 503, CodeUpstreamUnavailable, "credential service unavailable")
		return
	}
	if status == 409 {
		respondError(c, 409, CodeResourceAlreadyExists, "credential scope conflict")
		return
	}
	if status != 200 {
		g.coreSecurityError(c, status)
		return
	}
	c.Data(200, "application/json", data)
}

// Permit pre-Cluster bootstrap only for legacy requests without a UID.
func (g *Gateway) agentScope(ctx context.Context, q security.AccessQuery) (*security.AccessScope, error) {
	if g.kubeClient == nil {
		return nil, security.ErrInvalid
	}
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	return resolveAgentScope(clusters.Items, q)
}

func resolveAgentScope(clusters []v1.Cluster, q security.AccessQuery) (*security.AccessScope, error) {
	ns := apis.RLarkAgentNamespacePrefix + q.ClusterID
	scope, err := nodemetadata.ClusterForNamespace(clusters, ns)
	if err != nil {
		for _, c := range clusters {
			if c.Spec.AgentNamespace == ns {
				return nil, security.ErrInvalid
			}
		}
		if q.ClusterUID == "" && q.TenantID == "" {
			return nil, nil
		}
		return nil, security.ErrInvalid
	}
	actual := security.AccessScope{ClusterUID: string(scope.UID), TenantID: tenant.IDOf(scope)}
	if scope.UID == "" || scope.Spec.EffectiveManagementMode() != v1.ClusterManagementModeClusterAgent || scope.Spec.Delisted || !scope.DeletionTimestamp.IsZero() || (q.AccessScope != (security.AccessScope{}) && q.AccessScope != actual) {
		return nil, security.ErrInvalid
	}
	return &actual, nil
}

type signAgentCertResponse struct {
	ClusterID  string `json:"cluster_id"`
	CACert     string `json:"ca_cert"`
	AgentCert  string `json:"agent_cert"`
	AgentKey   string `json:"agent_key"`
	ServerAddr string `json:"server_addr"`
}

func (g *Gateway) handleSignAgentCert(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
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

	scope, err := g.agentScope(c.Request.Context(), req.AccessQuery)
	if err != nil {
		respondError(c, 409, CodeResourceAlreadyExists, "ClusterAgent scope unavailable")
		return
	}
	agentCertPEM, agentKeyPEM, err := g.signCertViaServer(c.Request.Context(), req.ClusterID, scope)
	if err != nil {
		logger.Error(err, "failed to sign agent certificate")
		respondError(c, http.StatusInternalServerError, CodeUpstreamUnavailable, fmt.Sprintf("sign agent cert: %v", err))
		return
	}

	if scope != nil {
		req.AccessScope = *scope
	}
	current, err := g.agentScope(c.Request.Context(), req.AccessQuery)
	if err != nil || (scope == nil && current != nil) {
		status, code := 409, CodeResourceAlreadyExists
		if err != nil && !errors.Is(err, security.ErrInvalid) {
			status, code = 503, CodeUpstreamUnavailable
		}
		respondErrorWithDetails(c, status, code, "Cluster could not be revalidated after signing; check issuance records before retrying", map[string]any{"signingResult": "Unconfirmed"})
		return
	}
	if err := g.storeAgentCertSecret(c.Request.Context(), req.AccessQuery, caCertPEM, []byte(agentCertPEM), []byte(agentKeyPEM)); err != nil {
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

func (g *Gateway) storeAgentCertSecret(ctx context.Context, q security.AccessQuery, caCert, agentCert, agentKey []byte) error {
	clusterID := q.ClusterID
	if g.rawClient == nil {
		return fmt.Errorf("raw kubernetes client not initialized")
	}
	secretName := q.AgentMaterialName()
	namespace := g.managementNamespace()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: namespace,
			Labels: map[string]string{
				common.AgentCertLabelKey: common.AgentCertLabelValue,
			},
			Annotations: map[string]string{
				"rlark.io/cluster-id":  clusterID,
				"rlark.io/cluster-uid": q.ClusterUID,
				"rlark.io/tenant-id":   q.TenantID,
			},
		},
		Data: map[string][]byte{
			"ca.crt":  caCert,
			"tls.crt": agentCert,
			"tls.key": agentKey,
		},
	}
	_, err := g.rawClient.CoreV1().Secrets(namespace).Create(ctx, secret, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		old, getErr := g.rawClient.CoreV1().Secrets(namespace).Get(ctx, secretName, metav1.GetOptions{})
		if getErr != nil {
			return getErr
		}
		if old.Labels[common.AgentCertLabelKey] != common.AgentCertLabelValue || old.Annotations["rlark.io/cluster-id"] != clusterID || old.Annotations["rlark.io/cluster-uid"] != q.ClusterUID || old.Annotations["rlark.io/tenant-id"] != q.TenantID {
			return security.ErrInvalid
		}
		old.Data = secret.Data
		_, updateErr := g.rawClient.CoreV1().Secrets(namespace).Update(ctx, old, metav1.UpdateOptions{})
		if updateErr != nil {
			return fmt.Errorf("create/update secret %s: %w", secretName, updateErr)
		}
		return nil
	}
	return err
}

type agentCertListItem struct {
	ClusterID  string `json:"cluster_id"`
	CreatedAt  string `json:"created_at"`
	ServerAddr string `json:"server_addr"`
}

func (g *Gateway) handleListAgentCerts(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if g.rawClient == nil || g.kubeClient == nil {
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
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		respondError(c, 503, CodeUpstreamUnavailable, "cluster list unavailable")
		return
	}
	byNamespace := make(map[string][]v1.Cluster)
	for _, cluster := range clusters.Items {
		ns := cluster.Spec.AgentNamespace
		byNamespace[ns] = append(byNamespace[ns], cluster)
	}
	byName := make(map[string]*corev1.Secret)
	for i := range secretList.Items {
		s := &secretList.Items[i]
		byName[s.Name] = s
	}
	items := make([]agentCertListItem, 0, len(secretList.Items))
	seen := make(map[string]bool)
	for i := range secretList.Items {
		clusterID := secretList.Items[i].Annotations["rlark.io/cluster-id"]
		if clusterID == "" || seen[clusterID] {
			continue
		}
		seen[clusterID] = true
		q := security.AccessQuery{ClusterID: clusterID}
		current, err := resolveAgentScope(byNamespace[apis.RLarkAgentNamespacePrefix+clusterID], q)
		if err != nil {
			continue
		}
		if current != nil {
			q.AccessScope = *current
		}
		s, err := g.agentMaterial(ctx, q, true, byName)
		if apierrors.IsNotFound(err) || errors.Is(err, security.ErrInvalid) {
			continue
		}
		if err != nil {
			respondError(c, 503, CodeUpstreamUnavailable, "deployment material unavailable")
			return
		}
		items = append(items, agentCertListItem{
			ClusterID:  clusterID,
			CreatedAt:  s.CreationTimestamp.Format(time.RFC3339),
			ServerAddr: g.config.ServerAddress,
		})
	}
	c.JSON(http.StatusOK, items)
}

// A label-filtered list cannot prove absence: an unlabelled current bundle
// must block legacy fallback just as it does for a direct read.
func (g *Gateway) agentMaterial(ctx context.Context, q security.AccessQuery, implicit bool, listed map[string]*corev1.Secret) (*corev1.Secret, error) {
	get := func(name string) (*corev1.Secret, error) {
		if s := listed[name]; s != nil {
			return s, nil
		}
		return g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(ctx, name, metav1.GetOptions{})
	}
	s, err := get(q.AgentMaterialName())
	if implicit && apierrors.IsNotFound(err) && q.TenantID == tenant.DefaultID {
		q.AccessScope = security.AccessScope{}
		s, err = get(q.AgentMaterialName())
	}
	if err != nil {
		return nil, err
	}
	if s.Labels[common.AgentCertLabelKey] != common.AgentCertLabelValue || s.Annotations["rlark.io/cluster-id"] != q.ClusterID || s.Annotations["rlark.io/cluster-uid"] != q.ClusterUID || s.Annotations["rlark.io/tenant-id"] != q.TenantID {
		return nil, security.ErrInvalid
	}
	return s, nil
}

func (g *Gateway) handleGetAgentCert(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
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
	q := security.AccessQuery{ClusterID: clusterID, AccessScope: security.AccessScope{ClusterUID: c.Query("cluster_uid"), TenantID: c.Query("tenant_id")}}
	implicit := q.AccessScope == (security.AccessScope{}) && c.Query("credential_id") == ""
	if implicit || q.AccessScope != (security.AccessScope{}) {
		current, err := g.agentScope(ctx, q)
		if err != nil {
			respondError(c, 409, CodeResourceAlreadyExists, "ClusterAgent scope conflict")
			return
		}
		if current != nil {
			q.AccessScope = *current
		}
	}
	secret, err := g.agentMaterial(ctx, q, implicit, nil)
	if errors.Is(err, security.ErrInvalid) {
		respondError(c, 409, CodeResourceAlreadyExists, "stored material scope conflict")
		return
	}
	if apierrors.IsNotFound(err) {
		respondError(c, 404, CodeResourceNotFound, "deployment material not found")
		return
	}
	if err != nil {
		respondError(c, 503, CodeUpstreamUnavailable, "deployment material unavailable")
		return
	}
	if id := c.Query("credential_id"); id != "" {
		block, _ := pem.Decode(secret.Data["tls.crt"])
		if block == nil || fmt.Sprintf("%x", sha256.Sum256(block.Bytes)) != id {
			respondError(c, 409, CodeResourceAlreadyExists, "stored material does not match this issuance")
			return
		}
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

func (g *Gateway) signCertViaServer(ctx context.Context, clusterID string, scope *security.AccessScope) (certPEM, keyPEM string, err error) {
	body, status, err := g.callCoreSecurity(ctx, http.MethodPost, "/api/core/v1/certificates/issue", nil, security.CertificateIssue{Scope: scope, Profile: "agent", Agent: &security.AgentCertificate{ClusterID: clusterID}})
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
