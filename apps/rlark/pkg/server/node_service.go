package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const nodeSessionDuration int32 = 60

var errNodeScopeDenied = errors.New("node Cluster scope denied")
var errClusterManagementModeMismatch = errors.New("cluster management mode mismatch")

func (s *Server) nodeServiceTime() time.Time {
	if s.nodeServiceNow != nil {
		return s.nodeServiceNow()
	}
	return time.Now()
}

func nodeServiceName(id string) string {
	sum := sha256.Sum256([]byte(id))
	return "node-" + hex.EncodeToString(sum[:])
}
func nodeSessionDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
func validNodeSession(token string) bool {
	data, err := hex.DecodeString(token)
	return err == nil && len(data) == 32
}
func nodeServiceDesired(n *v1alpha1.Node) apis.NodeDesired {
	return apis.NodeDesired{Name: n.Name, UID: string(n.UID), Generation: n.Generation, NodeLabels: maps.Clone(n.Spec.NodeLabels), NodeAnnotations: maps.Clone(n.Spec.NodeAnnotations), Unschedulable: n.Spec.Unschedulable}
}
func nodeSessionActive(lease *coordinationv1.Lease, now time.Time) bool {
	return lease.Spec.HolderIdentity != nil && *lease.Spec.HolderIdentity != "" && lease.Spec.RenewTime != nil && !lease.Spec.RenewTime.After(now) && now.Sub(lease.Spec.RenewTime.Time) < time.Duration(nodeSessionDuration)*time.Second
}
func decodeNodeServiceBody(c *gin.Context, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("expected one JSON object")
	}
	return nil
}

// nodeServiceScope never installs the namespace-wide Agent role. The node
// certificate can access only these allowlisted service routes.
func (s *Server) nodeServiceScope(ctx context.Context, identity apis.NodeServiceIdentity, register bool) (*v1alpha1.Cluster, error) {
	namespace := apis.RLarkAgentNamespacePrefix + identity.ClusterID
	clusters, err := s.nodeScopeCandidates(ctx, namespace, register)
	if err != nil {
		return nil, err
	}
	var scope *v1alpha1.Cluster
	for index := range clusters {
		cluster := &clusters[index]
		if cluster.Spec.AgentNamespace == namespace {
			if scope != nil {
				return nil, fmt.Errorf("%w: ambiguous Cluster scope", errNodeScopeDenied)
			}
			scope = cluster
		}
	}
	if scope == nil {
		if !register {
			return nil, fmt.Errorf("%w: Cluster scope missing", errNodeScopeDenied)
		}
		next := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: namespace}, Spec: v1alpha1.ClusterSpec{AgentNamespace: namespace, ManagementMode: v1alpha1.ClusterManagementModeNodeOnly}}
		tenant.SetIdentity(next, identity.TenantID, "", "")
		_, err = s.rlarkClient.RlinfV1alpha1().Clusters().Create(ctx, next, metav1.CreateOptions{})
		if err != nil && !apierrors.IsAlreadyExists(err) {
			return nil, err
		}
		// Re-resolve after creation, including concurrent creators and duplicates.
		clusters, listErr := s.nodeScopeCandidates(ctx, namespace, true)
		if listErr != nil {
			return nil, listErr
		}
		if len(clusters) != 1 {
			return nil, fmt.Errorf("%w: missing or ambiguous Cluster scope", errNodeScopeDenied)
		}
		scope = &clusters[0]
	}
	if scope.UID == "" || tenant.IDOf(scope) != identity.TenantID || scope.Spec.Delisted || !scope.DeletionTimestamp.IsZero() {
		return nil, errNodeScopeDenied
	}
	if scope.Spec.EffectiveManagementMode() != v1alpha1.ClusterManagementModeNodeOnly {
		return nil, fmt.Errorf("%w: %w", errNodeScopeDenied, errClusterManagementModeMismatch)
	}
	if !register {
		return scope, nil
	}
	ns, err := s.kubeClient.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{})
	if err == nil && !ns.DeletionTimestamp.IsZero() {
		return nil, fmt.Errorf("cluster namespace terminating")
	}
	if apierrors.IsNotFound(err) {
		_, err = s.kubeClient.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			err = nil
		}
	}
	return scope, err
}

func nodeServiceOwnedBy(node *v1alpha1.Node, scope *v1alpha1.Cluster, identity apis.NodeServiceIdentity) bool {
	if node.UID == "" || len(node.OwnerReferences) != 1 || node.Spec.Identity.ID != identity.NodeID || (node.Spec.Identity.Tenant != "" && node.Spec.Identity.Tenant != identity.TenantID) || node.Spec.Runtime.Type != identity.Runtime || tenant.IDOf(node) != identity.TenantID || !node.DeletionTimestamp.IsZero() {
		return false
	}
	for _, owner := range node.OwnerReferences {
		if owner.APIVersion == v1alpha1.GroupVersion.String() && owner.Kind == "Cluster" && owner.Name == scope.Name && owner.UID == scope.UID {
			return true
		}
	}
	return false
}

func nodeSessionOwnedBy(lease *coordinationv1.Lease, node *v1alpha1.Node) bool {
	if !lease.DeletionTimestamp.IsZero() || len(lease.OwnerReferences) != 1 {
		return false
	}
	owner := lease.OwnerReferences[0]
	return owner.APIVersion == v1alpha1.GroupVersion.String() && owner.Kind == "Node" && owner.Name == node.Name && owner.UID == node.UID
}

func (s *Server) nodeServiceIdentity(c *gin.Context) (apis.NodeServiceIdentity, bool) {
	i, err := apis.NodeIdentityFromMetadata(GetCertMetaFromContext(c))
	if err != nil {
		c.JSON(http.StatusForbidden, gin.H{"error": "NodeIdentityDenied"})
		return i, false
	}
	return i, true
}

func (s *Server) handleNodeSession(c *gin.Context) {
	i, ok := s.nodeServiceIdentity(c)
	if !ok {
		return
	}
	var request apis.NodeSessionRequest
	if err := decodeNodeServiceBody(c, &request); err != nil || !validNodeSession(request.InstanceID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidInstanceID"})
		return
	}
	ctx := c.Request.Context()
	scope, err := s.nodeServiceScope(ctx, i, true)
	if err != nil {
		if errors.Is(err, errClusterManagementModeMismatch) {
			c.JSON(http.StatusForbidden, gin.H{"error": "ClusterManagementModeMismatch"})
			return
		}
		c.JSON(http.StatusConflict, gin.H{"error": "ClusterScopeUnavailable"})
		return
	}
	namespace := scope.Spec.AgentNamespace
	name := nodeServiceName(i.NodeID)
	nodes := s.rlarkClient.RlinfV1alpha1().Nodes(namespace)
	node, err := nodes.Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		next := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Cluster", Name: scope.Name, UID: scope.UID}}}, Spec: v1alpha1.NodeSpec{Identity: v1alpha1.NodeIdentity{ID: i.NodeID, Tenant: i.TenantID}, Runtime: v1alpha1.NodeRuntimeReference{Type: i.Runtime}}}
		tenant.Inherit(scope, next)
		node, err = nodes.Create(ctx, next, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			node, err = nodes.Get(ctx, name, metav1.GetOptions{})
		}
	}
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "NodeRegistrationUnavailable"})
		return
	}
	if !nodeServiceOwnedBy(node, scope, i) {
		c.JSON(http.StatusConflict, gin.H{"error": "NodeIdentityConflict"})
		return
	}
	if node.Spec.Identity.Tenant != "" && node.Spec.Identity.Tenant != i.TenantID {
		c.JSON(http.StatusConflict, gin.H{"error": "NodeIdentityConflict"})
		return
	}
	if node.Spec.Identity.Tenant == "" {
		// Legacy registration is normalized only after current ownership and
		// tenant metadata have been proven against the authenticated scope.
		next := node.DeepCopy()
		next.Spec.Identity.Tenant = i.TenantID
		node, err = nodes.Update(ctx, next, metav1.UpdateOptions{})
		if err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "NodeIdentityUnavailable"})
			return
		}
	}
	if node.UID == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "NodeIdentityUnavailable"})
		return
	}
	leases := s.kubeClient.CoordinationV1().Leases(namespace)
	leaseName := "node-heartbeat-" + name
	lease, err := leases.Get(ctx, leaseName, metav1.GetOptions{})
	now := s.nodeServiceTime()
	holder := nodeSessionDigest(request.InstanceID)
	stamp := metav1.NewMicroTime(now)
	if apierrors.IsNotFound(err) {
		lease = &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: leaseName, Namespace: namespace, OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Node", Name: name, UID: node.UID}}}, Spec: coordinationv1.LeaseSpec{HolderIdentity: &holder, LeaseDurationSeconds: ptrNode(nodeSessionDuration), RenewTime: &stamp}}
		_, err = leases.Create(ctx, lease, metav1.CreateOptions{})
	} else if err == nil {
		if !nodeSessionOwnedBy(lease, node) {
			c.JSON(http.StatusConflict, gin.H{"error": "NodeInstanceConflict"})
			return
		}
		// A future renewal can reflect Server clock skew. It must not give a
		// second instance permission to take over a possibly active session.
		held := nodeSessionActive(lease, now) || (lease.Spec.RenewTime != nil && lease.Spec.RenewTime.After(now))
		if held && lease.Spec.HolderIdentity != nil && *lease.Spec.HolderIdentity != "" && *lease.Spec.HolderIdentity != holder {
			c.JSON(http.StatusConflict, gin.H{"error": "NodeSessionConflict"})
			return
		}
		lease.Spec.HolderIdentity = &holder
		lease.Spec.RenewTime = &stamp
		lease.Spec.LeaseDurationSeconds = ptrNode(nodeSessionDuration)
		_, err = leases.Update(ctx, lease, metav1.UpdateOptions{})
	}
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "NodeSessionConflict"})
		return
	}
	// Lease and Node are not a transaction. Bump the Node resourceVersion
	// before admitting reports in a new session: an old writer's Node CAS can
	// no longer succeed, and retrying a lost registration response is harmless.
	if node.Status.NodeServiceSessionID != holder {
		data, marshalErr := json.Marshal(map[string]any{"metadata": map[string]any{"uid": node.UID, "resourceVersion": node.ResourceVersion}, "status": map[string]any{"nodeServiceSessionID": holder, "agentService": nil, "backendObservation": nil, "nodeLabelsStatus": nil, "nodeAnnotationsStatus": nil}})
		if marshalErr == nil {
			node, err = nodes.Patch(ctx, name, types.MergePatchType, data, metav1.PatchOptions{}, "status")
		} else {
			err = marshalErr
		}
		if err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "NodePublicationConflict"})
			return
		}
	}
	c.JSON(http.StatusOK, apis.NodeSessionResponse{Session: request.InstanceID, Desired: nodeServiceDesired(node)})
}
func ptrNode[T any](v T) *T { return &v }

// Requests are bound to both the authenticated identity and the current Lease.
// Reports carry the Lease holder digest so consumers can reject an old report
// even across the non-atomic Lease/Node status boundary.
func (s *Server) currentNodeSession(c *gin.Context) (*v1alpha1.Node, *coordinationv1.Lease, bool) {
	i, ok := s.nodeServiceIdentity(c)
	if !ok {
		return nil, nil, false
	}
	token := c.GetHeader(apis.NodeSessionHeader)
	if !validNodeSession(token) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "NodeSessionInvalid"})
		return nil, nil, false
	}
	scope, err := s.nodeServiceScope(c.Request.Context(), i, false)
	if err != nil {
		if errors.Is(err, errNodeScopeDenied) {
			c.JSON(http.StatusForbidden, gin.H{"error": "ClusterScopeDenied"})
		} else {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ClusterScopeUnavailable"})
		}
		return nil, nil, false
	}
	namespace := scope.Spec.AgentNamespace
	name := nodeServiceName(i.NodeID)
	node, err := s.rlarkClient.RlinfV1alpha1().Nodes(namespace).Get(c.Request.Context(), name, metav1.GetOptions{})
	ns, namespaceErr := s.kubeClient.CoreV1().Namespaces().Get(c.Request.Context(), namespace, metav1.GetOptions{})
	if namespaceErr != nil || !ns.DeletionTimestamp.IsZero() {
		if namespaceErr != nil && !apierrors.IsNotFound(namespaceErr) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ClusterScopeUnavailable"})
		} else {
			c.JSON(http.StatusForbidden, gin.H{"error": "ClusterScopeDenied"})
		}
		return nil, nil, false
	}
	if err != nil && !apierrors.IsNotFound(err) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "NodeRegistrationUnavailable"})
		return nil, nil, false
	}
	if err != nil || !nodeServiceOwnedBy(node, scope, i) {
		c.JSON(http.StatusForbidden, gin.H{"error": "NodeIdentityDenied"})
		return nil, nil, false
	}
	lease, err := s.kubeClient.CoordinationV1().Leases(namespace).Get(c.Request.Context(), "node-heartbeat-"+name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "NodeSessionUnavailable"})
		return nil, nil, false
	}
	if err != nil || !nodeSessionActive(lease, s.nodeServiceTime()) || *lease.Spec.HolderIdentity != nodeSessionDigest(token) || !nodeSessionOwnedBy(lease, node) {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "NodeSessionExpired"})
		return nil, nil, false
	}
	if node.Status.NodeServiceSessionID != *lease.Spec.HolderIdentity {
		c.JSON(http.StatusConflict, gin.H{"error": "NodePublicationConflict"})
		return nil, nil, false
	}
	return node, lease, true
}
func (s *Server) handleNodeDesired(c *gin.Context) {
	node, _, ok := s.currentNodeSession(c)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, nodeServiceDesired(node))
}
func (s *Server) handleNodeHeartbeat(c *gin.Context) {
	_, lease, ok := s.currentNodeSession(c)
	if !ok {
		return
	}
	stamp := metav1.NewMicroTime(s.nodeServiceTime())
	lease.Spec.RenewTime = &stamp
	if _, err := s.kubeClient.CoordinationV1().Leases(lease.Namespace).Update(c.Request.Context(), lease, metav1.UpdateOptions{}); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "NodeSessionConflict"})
		return
	}
	c.Status(http.StatusNoContent)
}
func (s *Server) handleNodeSessionEnd(c *gin.Context) {
	node, lease, ok := s.currentNodeSession(c)
	if !ok {
		return
	}
	// Fence in-flight reports before releasing the lease. A delayed shutdown
	// must never revoke a replacement node or a successor's capability.
	data, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": node.UID},
		{"op": "test", "path": "/status/nodeServiceSessionID", "value": *lease.Spec.HolderIdentity},
		{"op": "remove", "path": "/status/nodeServiceSessionID"},
		{"op": "add", "path": "/status/agentService", "value": nil},
	})
	if err == nil {
		_, err = s.rlarkClient.RlinfV1alpha1().Nodes(node.Namespace).Patch(c.Request.Context(), node.Name, types.JSONPatchType, data, metav1.PatchOptions{}, "status")
	}
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "NodeSessionConflict"})
		return
	}
	lease.Spec.HolderIdentity = ptrNode("")
	if _, err := s.kubeClient.CoordinationV1().Leases(lease.Namespace).Update(c.Request.Context(), lease, metav1.UpdateOptions{}); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "NodeSessionConflict"})
		return
	}
	c.Status(http.StatusNoContent)
}
func (s *Server) handleNodeObservation(c *gin.Context) {
	node, lease, ok := s.currentNodeSession(c)
	if !ok {
		return
	}
	var report apis.NodeObservation
	if err := decodeNodeServiceBody(c, &report); err != nil || report.UID != string(node.UID) || report.Sequence <= 0 || report.Generation != node.Generation || v1alpha1.ValidateNodeLabels(report.Labels) != nil || v1alpha1.ValidateNodeAnnotations(report.Annotations) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidNodeObservation"})
		return
	}
	if report.Backend.Type != node.Spec.Runtime.Type || (report.Backend.State != "Available" && report.Backend.State != "Unavailable" && report.Backend.State != "NotConfigured") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidBackendObservation"})
		return
	}
	if report.Service.ExecutionSupported && (node.Spec.Runtime.Type != v1alpha1.AgentTypeDocker || report.Service.ExecutionReason != "UniversalPodDockerPreview") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ExecutionObservationUnsupported"})
		return
	}
	if len(report.Service.Reason) > 128 || len(report.Service.ExecutionReason) > 128 || len(report.Service.Version) > 128 || len(report.Backend.Version) > 128 || len(report.Backend.Reason) > 128 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidNodeObservation"})
		return
	}
	if report.LabelsStatus != nil {
		switch report.LabelsStatus.State {
		case v1alpha1.NodeLabelsPending, v1alpha1.NodeLabelsApplied, v1alpha1.NodeLabelsConflict, v1alpha1.NodeLabelsFailed:
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidLabelObservation"})
			return
		}
		if len(report.LabelsStatus.Message) > 1024 || len(report.LabelsStatus.Reason) > 128 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidLabelObservation"})
			return
		}
	}
	if report.LabelsStatus != nil && report.LabelsStatus.State == v1alpha1.NodeLabelsApplied && (report.Labels == nil || report.LabelsStatus.AppliedRevision != report.LabelsStatus.DesiredRevision || !maps.Equal(report.Labels, node.Spec.NodeLabels)) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidLabelObservation"})
		return
	}
	if status := report.AnnotationsStatus; status != nil {
		switch status.State {
		case v1alpha1.NodeAnnotationsPending, v1alpha1.NodeAnnotationsApplied, v1alpha1.NodeAnnotationsConflict, v1alpha1.NodeAnnotationsFailed:
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidAnnotationObservation"})
			return
		}
		if len(status.Message) > 1024 || len(status.Reason) > 128 || status.ObservedGeneration != node.Generation || status.DesiredRevision != v1alpha1.NodeAnnotationsRevision(node.Spec.NodeAnnotations) ||
			(status.State == v1alpha1.NodeAnnotationsApplied && (report.Annotations == nil || status.AppliedRevision != status.DesiredRevision || !maps.Equal(report.Annotations, node.Spec.NodeAnnotations))) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidAnnotationObservation"})
			return
		}
	}
	holder := *lease.Spec.HolderIdentity
	if old := node.Status.AgentService; old != nil && old.SessionID == holder && report.Sequence <= old.Sequence {
		c.Status(http.StatusNoContent)
		return
	}
	now := metav1.NewTime(s.nodeServiceTime())
	report.Service.SessionID = holder
	report.Service.Sequence = report.Sequence
	report.Service.ReceivedAt = now
	if report.LabelsStatus != nil {
		if report.LabelsStatus.DesiredRevision != v1alpha1.NodeLabelsRevision(node.Spec.NodeLabels) || report.LabelsStatus.ObservedGeneration != node.Generation {
			c.JSON(http.StatusBadRequest, gin.H{"error": "InvalidLabelObservation"})
			return
		}
		report.LabelsStatus.ObservedAt = now
	}
	if report.AnnotationsStatus != nil {
		report.AnnotationsStatus.ObservedAt = now
	}
	// Replace owned observation subtrees, not a merge of omitted fields: an
	// empty version/message must not retain an earlier successful report's value.
	patch := []map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": node.UID},
		{"op": "test", "path": "/metadata/resourceVersion", "value": node.ResourceVersion},
		{"op": "test", "path": "/status/nodeServiceSessionID", "value": holder},
		{"op": "add", "path": "/status/agentService", "value": report.Service},
		{"op": "add", "path": "/status/backendObservation", "value": report.Backend},
		{"op": "add", "path": "/status/nodeLabelsStatus", "value": report.LabelsStatus},
		{"op": "add", "path": "/status/nodeAnnotationsStatus", "value": report.AnnotationsStatus},
	}
	// Nil means the local state could not be observed, not an observed empty map.
	// Preserve the last observation while the application status reports failure.
	if report.Labels != nil {
		patch = append(patch, map[string]any{"op": "add", "path": "/status/observedNodeLabels", "value": report.Labels})
	}
	if report.Annotations != nil {
		patch = append(patch, map[string]any{"op": "add", "path": "/status/observedNodeAnnotations", "value": report.Annotations})
	}
	data, err := json.Marshal(patch)
	if err == nil {
		_, err = s.rlarkClient.RlinfV1alpha1().Nodes(node.Namespace).Patch(c.Request.Context(), node.Name, types.JSONPatchType, data, metav1.PatchOptions{}, "status")
	}
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "NodeObservationConflict"})
		return
	}
	c.Status(http.StatusNoContent)
}
