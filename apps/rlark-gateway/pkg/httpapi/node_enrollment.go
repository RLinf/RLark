package httpapi

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

type createNodeServiceClusterRequest struct {
	ClusterID string `json:"cluster_id"`
	TenantID  string `json:"tenant_id"`
}

type createClusterRequest struct {
	ClusterID      string                         `json:"cluster_id"`
	TenantID       string                         `json:"tenant_id"`
	ManagementMode v1alpha1.ClusterManagementMode `json:"management_mode"`
}

// createCluster declares a scope only; credential issuance is a separate action.
func (g *Gateway) createCluster(c *gin.Context) {
	var request createClusterRequest
	if err := decodeNodeEnrollmentRequest(c, &request); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "expected cluster_id, tenant_id and management_mode only")
		return
	}
	if request.ManagementMode != v1alpha1.ClusterManagementModeNodeOnly && request.ManagementMode != v1alpha1.ClusterManagementModeClusterAgent {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "management_mode must be ClusterAgent or NodeOnly")
		return
	}
	g.createClusterScope(c, request.ClusterID, request.TenantID, request.ManagementMode)
}

type signNodeServiceCertRequest struct {
	ClusterID  string             `json:"cluster_id"`
	ClusterUID types.UID          `json:"cluster_uid"`
	TenantID   string             `json:"tenant_id"`
	NodeID     string             `json:"node_id"`
	Runtime    v1alpha1.AgentType `json:"runtime"`
}

func decodeNodeEnrollmentRequest(c *gin.Context, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected one JSON object")
	}
	return nil
}

func enrollmentIdentity(clusterID, tenantID, nodeID string, runtime v1alpha1.AgentType) (apis.NodeServiceIdentity, error) {
	if len(validation.IsDNS1123Label(clusterID)) != 0 {
		return apis.NodeServiceIdentity{}, fmt.Errorf("cluster_id must be a DNS label")
	}
	return apis.NodeIdentityFromMetadata(map[string]string{
		apis.MetaCertRole: apis.NodeServiceRole, apis.MetaAgentID: clusterID,
		apis.MetaNodeTenantID: tenantID, apis.MetaNodeID: nodeID, apis.MetaNodeRuntime: string(runtime),
	})
}

func nodeEnrollmentConflict(message string) error {
	return apierrors.NewConflict(v1alpha1.Resource("clusters"), "", fmt.Errorf("%s", message))
}

// enrollmentScope reads the authoritative API rather than a stale aggregate or
// a namespace label. Duplicate namespace claims are rejected, never selected.
func (g *Gateway) enrollmentScope(ctx context.Context, identity apis.NodeServiceIdentity, uid types.UID) (*v1alpha1.Cluster, error) {
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	namespace := apis.RLarkAgentNamespacePrefix + identity.ClusterID
	scope, err := nodemetadata.ClusterForNamespace(clusters.Items, namespace)
	if err != nil {
		return nil, nodeEnrollmentConflict("missing or ambiguous NodeOnly scope")
	}
	if uid == "" || scope.UID != uid || tenant.IDOf(scope) != identity.TenantID ||
		scope.Spec.EffectiveManagementMode() != v1alpha1.ClusterManagementModeNodeOnly ||
		scope.Spec.Delisted || !scope.DeletionTimestamp.IsZero() {
		return nil, nodeEnrollmentConflict("NodeOnly scope identity, mode or lifecycle changed")
	}
	return scope, nil
}

func (g *Gateway) createNodeServiceCluster(c *gin.Context) {
	if g.kubeClient == nil {
		respondError(c, http.StatusServiceUnavailable, CodeNotConfigured, "management API is not configured")
		return
	}
	var request createNodeServiceClusterRequest
	if err := decodeNodeEnrollmentRequest(c, &request); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "expected cluster_id and tenant_id only")
		return
	}
	g.createClusterScope(c, request.ClusterID, request.TenantID, v1alpha1.ClusterManagementModeNodeOnly)
}

func (g *Gateway) createClusterScope(c *gin.Context, clusterID, tenantID string, mode v1alpha1.ClusterManagementMode) {
	if g.kubeClient == nil {
		respondError(c, http.StatusServiceUnavailable, CodeNotConfigured, "management API is not configured")
		return
	}
	identity, err := enrollmentIdentity(clusterID, tenantID, "scope-validation", v1alpha1.AgentTypeRaw)
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid cluster_id or tenant_id")
		return
	}
	ctx := c.Request.Context()
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "read Cluster scopes", err)
		return
	}
	namespace := apis.RLarkAgentNamespacePrefix + identity.ClusterID
	for _, cluster := range clusters.Items {
		if cluster.Name == namespace || cluster.Spec.AgentNamespace == namespace {
			respondError(c, http.StatusConflict, CodeResourceAlreadyExists, "Cluster name or scope already exists; select an existing scope instead")
			return
		}
	}
	next := &v1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: namespace},
		Spec:       v1alpha1.ClusterSpec{AgentNamespace: namespace, ManagementMode: mode},
	}
	tenant.SetIdentity(next, identity.TenantID, c.GetString(authSubjectKey), c.GetString(authUsernameKey))
	created, err := g.kubeClient.RlinfV1alpha1().Clusters().Create(ctx, next, metav1.CreateOptions{})
	if err != nil {
		respondKubeError(c, "create Cluster; re-read current scopes before retrying an uncertain response", err)
		return
	}
	currentScopes, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		// Creation may have succeeded. Never roll it back or adopt a concurrent scope.
		respondKubeError(c, "Cluster may have been created; re-read current scopes before continuing", err)
		return
	}
	current, err := nodemetadata.ClusterForNamespace(currentScopes.Items, namespace)
	if err != nil || current == nil || created.UID == "" || current.UID != created.UID || tenant.IDOf(current) != identity.TenantID || current.Spec.EffectiveManagementMode() != mode || !current.DeletionTimestamp.IsZero() || current.Spec.Delisted {
		respondError(c, http.StatusConflict, CodeResourceAlreadyExists, "Cluster may have been created; current scope identity or lifecycle is ambiguous, re-read before continuing")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"success": true, "data": buildClusterInfo(*current, nil, 0)})
}

// enrollmentNode accepts absence for first contact, or the exact existing
// node-service object instance for credential replacement. It never creates Nodes.
func (g *Gateway) enrollmentNode(ctx context.Context, scope *v1alpha1.Cluster, identity apis.NodeServiceIdentity) (*v1alpha1.Node, error) {
	digest := sha256.Sum256([]byte(identity.NodeID))
	name := "node-" + hex.EncodeToString(digest[:]) // Existing Server node-service naming contract.
	node, err := g.kubeClient.RlinfV1alpha1().Nodes(scope.Spec.AgentNamespace).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if node.UID == "" || node.Spec.Identity.ID != identity.NodeID || node.Spec.Runtime.Type != identity.Runtime ||
		tenant.IDOf(node) != identity.TenantID || !node.DeletionTimestamp.IsZero() || len(node.OwnerReferences) != 1 {
		return nil, nodeEnrollmentConflict("existing Node identity or ownership conflict")
	}
	owner := node.OwnerReferences[0]
	if owner.APIVersion != v1alpha1.GroupVersion.String() || owner.Kind != "Cluster" || owner.Name != scope.Name || owner.UID != scope.UID {
		return nil, nodeEnrollmentConflict("existing Node belongs to another Cluster instance")
	}
	return node, nil
}

func (g *Gateway) handleSignNodeServiceCert(c *gin.Context) {
	// Do not cache credential delivery or handler errors.
	c.Header("Cache-Control", "no-store")
	c.Header("Pragma", "no-cache")
	if g.kubeClient == nil || g.rawClient == nil || g.nodeSigner == nil {
		respondError(c, http.StatusServiceUnavailable, CodeNotConfigured, "node-service signing dependencies are not configured")
		return
	}
	if _, err := nodeServiceSigningOrigin(g.config.ServerAddress); err != nil {
		respondError(c, http.StatusServiceUnavailable, CodeNotConfigured, "a Server HTTPS origin is required for node-service signing")
		return
	}
	var request signNodeServiceCertRequest
	if err := decodeNodeEnrollmentRequest(c, &request); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "expected node-service identity and cluster_uid only")
		return
	}
	identity, err := enrollmentIdentity(request.ClusterID, request.TenantID, request.NodeID, request.Runtime)
	if err != nil || request.ClusterUID == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "valid node-service identity and cluster_uid are required")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), nodeServiceSignTimeout)
	defer cancel()
	scope, err := g.enrollmentScope(ctx, identity, request.ClusterUID)
	if err != nil {
		respondKubeError(c, "validate NodeOnly scope before signing", err)
		return
	}
	node, err := g.enrollmentNode(ctx, scope, identity)
	if err != nil {
		respondKubeError(c, "validate node-service identity before signing", err)
		return
	}
	ca, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(ctx, nodeServiceCASecretName, metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, "read signing CA", err)
		return
	}
	caPEM := ca.Data["ca.crt"]
	if len(caPEM) == 0 || !x509.NewCertPool().AppendCertsFromPEM(caPEM) {
		respondError(c, http.StatusServiceUnavailable, CodeNotConfigured, "signing CA is not configured")
		return
	}
	clientCA, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(ctx, common.ClientCASecretName, metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, "read client signing CA", err)
		return
	}
	clientCAPEM := clientCA.Data["ca.crt"]
	if len(clientCAPEM) == 0 || !x509.NewCertPool().AppendCertsFromPEM(clientCAPEM) {
		respondError(c, http.StatusServiceUnavailable, CodeNotConfigured, "client signing CA is not configured")
		return
	}
	credential, err := g.nodeSigner.Sign(ctx, identity, requestIDOf(c), string(scope.UID))
	if err == nil {
		err = validateNodeServiceCredential(&credential, clientCAPEM, identity)
	}
	if err != nil {
		// Never expose PEM, upstream response bodies or transport error strings.
		if errors.Is(err, errNodeSigningRejected) {
			respondErrorWithDetails(c, http.StatusBadGateway, CodeUpstreamUnavailable,
				"Server rejected node-service signing", map[string]any{"signingResult": "Rejected"})
			return
		}
		respondErrorWithDetails(c, http.StatusBadGateway, CodeUpstreamUnavailable,
			"signing result is unconfirmed; do not retry automatically", map[string]any{"signingResult": "Unconfirmed"})
		return
	}
	current, err := g.enrollmentScope(ctx, identity, scope.UID)
	if err == nil {
		var latest *v1alpha1.Node
		latest, err = g.enrollmentNode(ctx, current, identity)
		if err == nil && ((node == nil) != (latest == nil) || (node != nil && latest.UID != node.UID)) {
			err = nodeEnrollmentConflict("Node instance changed during signing")
		}
	}
	if ctx.Err() != nil {
		err = apierrors.NewServiceUnavailable("signing context ended before credential delivery")
	}
	if err != nil {
		status, code := kubeErrorStatus(err)
		respondErrorWithDetails(c, status, code,
			"scope or Node could not be revalidated; signing may have occurred", map[string]any{"signingResult": "Unconfirmed"})
		return
	}
	c.JSON(http.StatusOK, signNodeServiceCertResponse{
		ClusterID: identity.ClusterID, ClusterUID: scope.UID, TenantID: identity.TenantID,
		NodeID: identity.NodeID, Runtime: identity.Runtime, CACert: string(caPEM),
		NodeCert: credential.CertPEM, NodeKey: credential.KeyPEM, ServerAddr: g.config.ServerAddress,
		SerialNumber: credential.SerialNumber,
	})
}
