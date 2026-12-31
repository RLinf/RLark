package server

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"
	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/archiveapi"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/security"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const accessLabel = "rlark.io/access-cluster-uid"

func (s *Server) accessCluster(ctx context.Context, q security.AccessQuery) (*v1.Cluster, error) {
	if s.rlarkClient == nil || s.kubeClient == nil || q.ClusterUID == "" || len(validation.IsValidLabelValue(q.ClusterUID)) != 0 || apis.ValidateAgentID(q.ClusterID) != nil {
		return nil, security.ErrInvalid
	}
	list, err := s.rlarkClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	c, err := nodemetadata.ClusterForNamespace(list.Items, apis.RLarkAgentNamespacePrefix+q.ClusterID)
	if err != nil || string(c.UID) != q.ClusterUID || tenant.IDOf(c) != q.TenantID {
		return nil, security.ErrInvalid
	}
	return c, nil
}

func (s *Server) prepareAccess(ctx context.Context, in security.CertificateIssue) (*security.AccessCredential, error) {
	r := &security.AccessCredential{Profile: in.Profile, AccessQuery: security.AccessQuery{AccessScope: *in.Scope}}
	mode := v1.ClusterManagementModeClusterAgent
	if in.Node != nil {
		mode = v1.ClusterManagementModeNodeOnly
		if in.Node.TenantID != r.TenantID {
			return nil, security.ErrInvalid
		}
		r.ClusterID, r.NodeID, r.Runtime = in.Node.ClusterID, in.Node.NodeID, in.Node.Runtime
	} else {
		r.ClusterID = in.Agent.ClusterID
	}
	c, err := s.accessCluster(ctx, r.AccessQuery)
	if err != nil || c.Spec.Delisted || !c.DeletionTimestamp.IsZero() || c.Spec.EffectiveManagementMode() != mode {
		return nil, security.ErrInvalid
	}
	return r, nil
}

// Store one immutable public record before releasing key material. A lost
// response leaves a manageable credential, not a second copy of the key.
func (s *Server) recordAccess(ctx context.Context, r *security.AccessCredential, leaf *x509.Certificate) error {
	if leaf == nil || len(leaf.SubjectKeyId) == 0 {
		return security.ErrInvalid
	}
	r.ID = fmt.Sprintf("%x", sha256.Sum256(leaf.Raw))
	r.Serial, r.SubjectKeyID = leaf.SerialNumber.String(), hex.EncodeToString(leaf.SubjectKeyId)
	r.IssuedAt, r.NotBefore, r.ExpiresAt = time.Now().UTC(), leaf.NotBefore, leaf.NotAfter
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	immutable := true
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "rlark-access-" + r.ID, Labels: map[string]string{accessLabel: r.ClusterUID}}, Immutable: &immutable, Data: map[string]string{"record": string(data)}}
	_, err = s.kubeClient.CoreV1().ConfigMaps(s.config.KubeClientConfig.DefaultNamespace()).Create(ctx, cm, metav1.CreateOptions{})
	return err
}

func accessRecord(cm *corev1.ConfigMap, q security.AccessQuery) (security.AccessCredential, error) {
	var r security.AccessCredential
	if json.Unmarshal([]byte(cm.Data["record"]), &r) != nil || cm.Immutable == nil || !*cm.Immutable || r.AccessQuery != q || cm.Labels[accessLabel] != q.ClusterUID || cm.Name != "rlark-access-"+r.ID || len(r.ID) != 64 || r.Serial == "" || r.SubjectKeyID == "" {
		return r, security.ErrInvalid
	}
	return r, nil
}

func (s *Server) accessStatuses(ctx context.Context, items []security.AccessCredential) {
	now := time.Now()
	var serials []string
	for i := range items {
		r := &items[i]
		r.Status = "expired"
		if now.Before(r.ExpiresAt) {
			r.Status = "unknown"
			serials = append(serials, r.Serial)
		}
	}
	if len(serials) == 0 || s.rcStore == nil {
		return
	}
	revoked, err := s.rcStore.RevokedSubjects(ctx, "x509", serials)
	if err != nil {
		return
	}
	for i := range items {
		r := &items[i]
		switch {
		case r.Status == "expired":
			continue
		case revoked[[2]string{r.Serial, r.SubjectKeyID}] || revoked[[2]string{r.Serial, ""}]:
			r.Status = "revoked"
		case now.Before(r.NotBefore):
			r.Status = "pending"
		default:
			r.Status = "valid"
		}
	}
}

// The original Agent Secret predates UID ownership. Expose it only as a
// logical identity, never backfill an instance or infer an issuance time.
func (s *Server) legacyAccess(ctx context.Context, q security.AccessQuery) (*security.AccessCredential, error) {
	if q.TenantID != tenant.DefaultID {
		return nil, nil
	}
	secret, err := s.kubeClient.CoreV1().Secrets(s.config.KubeClientConfig.DefaultNamespace()).Get(ctx, common.AgentCertSecretPrefix+q.ClusterID, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if secret.Labels[common.AgentCertLabelKey] != common.AgentCertLabelValue || secret.Annotations["rlark.io/cluster-id"] != q.ClusterID || secret.Annotations["rlark.io/cluster-uid"] != "" || secret.Annotations["rlark.io/tenant-id"] != "" {
		return nil, nil
	}
	pair, err := tls.X509KeyPair(secret.Data["tls.crt"], secret.Data["tls.key"])
	if err != nil {
		return nil, nil
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.IsCA || len(leaf.SubjectKeyId) == 0 {
		return nil, nil
	}
	meta, ok := cert.GetX509CertMeta(leaf)
	if !ok || meta[apis.MetaCertRole] != security.ProfileAgent || meta[apis.MetaAgentID] != q.ClusterID {
		return nil, nil
	}
	for _, ca := range s.ca {
		if ca.Cert != nil && leaf.CheckSignatureFrom(ca.Cert) == nil {
			return &security.AccessCredential{AccessQuery: security.AccessQuery{ClusterID: q.ClusterID}, Profile: security.ProfileAgent, Legacy: true, Material: true, ID: fmt.Sprintf("%x", sha256.Sum256(leaf.Raw)), Serial: leaf.SerialNumber.String(), SubjectKeyID: hex.EncodeToString(leaf.SubjectKeyId), NotBefore: leaf.NotBefore, ExpiresAt: leaf.NotAfter}, nil
		}
	}
	return nil, nil
}

func (s *Server) handleAccessCredentials(c *gin.Context) {
	if !auth.PermissionChecker.IsAdmin(GetCertMetaFromContext(c)) {
		c.JSON(403, gin.H{"error": "administrator required"})
		return
	}
	var q security.AccessPage
	if archiveapi.DecodeRequest(c.Writer, c.Request, &q) != nil {
		c.JSON(400, gin.H{"error": "invalid query"})
		return
	}
	ctx := c.Request.Context()
	scope, err := s.accessCluster(ctx, q.AccessQuery)
	if err != nil {
		c.JSON(409, gin.H{"error": "scope unavailable"})
		return
	}
	maps := s.kubeClient.CoreV1().ConfigMaps(s.config.KubeClientConfig.DefaultNamespace())
	var legacy *security.AccessCredential
	if scope.Spec.EffectiveManagementMode() == v1.ClusterManagementModeClusterAgent && q.Continue == "" {
		legacy, err = s.legacyAccess(ctx, q.AccessQuery)
		if err != nil {
			c.JSON(503, gin.H{"error": "legacy material unavailable"})
			return
		}
	}
	if id := c.Param("id"); id != "" {
		if _, err := hex.DecodeString(id); err != nil || len(id) != 64 {
			c.JSON(400, gin.H{"error": "invalid id"})
			return
		}
		if legacy != nil && legacy.ID == id {
			s.revokeAccess(c, *legacy)
			return
		}
		cm, err := maps.Get(ctx, "rlark-access-"+id, metav1.GetOptions{})
		if err != nil {
			c.JSON(503, gin.H{"error": "record unavailable"})
			return
		}
		r, err := accessRecord(cm, q.AccessQuery)
		if err != nil {
			c.JSON(409, gin.H{"error": "record conflict"})
			return
		}
		s.revokeAccess(c, r)
		return
	}
	list, err := maps.List(ctx, metav1.ListOptions{LabelSelector: accessLabel + "=" + q.ClusterUID, Limit: 100, Continue: q.Continue})
	if err != nil {
		c.JSON(503, gin.H{"error": "access list unavailable"})
		return
	}
	items := make([]security.AccessCredential, 0, len(list.Items))
	var materialID string
	if scope.Spec.EffectiveManagementMode() == v1.ClusterManagementModeClusterAgent {
		bundle, e := s.kubeClient.CoreV1().Secrets(s.config.KubeClientConfig.DefaultNamespace()).Get(ctx, q.AgentMaterialName(), metav1.GetOptions{})
		if e != nil && !apierrors.IsNotFound(e) {
			c.JSON(503, gin.H{"error": "deployment material unavailable"})
			return
		}
		if e == nil {
			block, _ := pem.Decode(bundle.Data["tls.crt"])
			if block == nil || bundle.Labels[common.AgentCertLabelKey] != common.AgentCertLabelValue || bundle.Annotations["rlark.io/cluster-uid"] != q.ClusterUID || bundle.Annotations["rlark.io/tenant-id"] != q.TenantID || bundle.Annotations["rlark.io/cluster-id"] != q.ClusterID {
				c.JSON(409, gin.H{"error": "deployment material conflict"})
				return
			}
			materialID = fmt.Sprintf("%x", sha256.Sum256(block.Bytes))
		}
	}
	if legacy != nil {
		items = append(items, *legacy)
	}
	for i := range list.Items {
		r, err := accessRecord(&list.Items[i], q.AccessQuery)
		if err != nil {
			c.JSON(409, gin.H{"error": "record conflict"})
			return
		}
		r.Material = r.Profile == security.ProfileAgent && r.ID == materialID
		items = append(items, r)
	}
	s.accessStatuses(ctx, items)
	c.JSON(200, gin.H{"items": items, "continue": list.Continue, "can_revoke": s.rcStore != nil})
}

func (s *Server) revokeAccess(c *gin.Context, r security.AccessCredential) {
	s.revokeCertificate(c, security.CertificateRevocation{Certificate: security.CertificateRef{Type: "x509", SerialNumber: r.Serial}, SubjectMatch: security.SubjectMatch{Mode: "exact", SubjectKeyID: r.SubjectKeyID}, Reason: "access credential retired"})
}
