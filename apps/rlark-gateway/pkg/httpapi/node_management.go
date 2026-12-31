package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"

	"github.com/gin-gonic/gin"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// enabledLabel is the Kubernetes Node label that marks a node as managed by RLark.
const enabledLabel = "rlark.io/enabled"

// dataPlaneNodeSummary represents a Kubernetes Node from a data-plane cluster.
type dataPlaneNodeSummary struct {
	UID       types.UID            `json:"uid"`
	Name      string               `json:"name"`
	Labels    map[string]string    `json:"labels,omitempty"`
	Addresses []corev1.NodeAddress `json:"addresses,omitempty"`
	Ready     bool                 `json:"ready"`
	Managed   bool                 `json:"managed"` // true if labels[enabledLabel] == "true"
}

// clusterDataPlaneNodes holds the result of listing nodes from one cluster.
type clusterDataPlaneNodes struct {
	Cluster   string                 `json:"cluster"`
	Namespace string                 `json:"namespace"`
	Error     string                 `json:"error,omitempty"`
	Nodes     []dataPlaneNodeSummary `json:"nodes,omitempty"`
}

// listDataPlaneNodes lists Kubernetes Nodes from all visible data-plane clusters
// through the agent proxy. It returns both managed and unmanaged nodes so that
// the admin UI can display and manage unmanaged nodes.
func (g *Gateway) listDataPlaneNodes(c *gin.Context) {
	ctx := c.Request.Context()

	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "list Clusters", err)
		return
	}

	// Filter to clusters visible to the caller (skip delisted for non-admin;
	// admin sees everything for management purposes).
	isAdmin := c.GetString(authRoleKey) == "admin"
	visibleClusters := visibleClusterNamespaces(clusters.Items, isAdmin)

	results := make([]clusterDataPlaneNodes, 0, len(visibleClusters))
	for _, cluster := range visibleClusters {
		agentNamespace := cluster.Spec.AgentNamespace
		agentID := strings.TrimPrefix(agentNamespace, "rlark-")
		if agentID == agentNamespace || agentID == "" {
			// Not a valid agent namespace; skip.
			continue
		}
		result := clusterDataPlaneNodes{
			Cluster:   cluster.Name,
			Namespace: agentNamespace,
		}
		nodes, err := g.fetchDataPlaneNodes(ctx, agentID)
		if err != nil {
			result.Error = inventoryUnavailable(c)
		} else {
			result.Nodes = nodes
		}
		results = append(results, result)
	}

	c.JSON(http.StatusOK, gin.H{"clusters": results})
}

func inventoryUnavailable(c *gin.Context) string {
	return localizedMessage(requestLanguage(c),
		"暂时无法获取节点，请检查集群 Agent 连接和权限后重试。",
		"Node list unavailable. Check the cluster Agent connection and permissions, then retry.")
}

// fetchDataPlaneNodes GET /api/v1/nodes from one data-plane cluster.
func (g *Gateway) fetchDataPlaneNodes(ctx context.Context, agentID string) ([]dataPlaneNodeSummary, error) {
	kubePath := "/api/v1/nodes"
	resp, err := g.proxyKubeRequest(ctx, http.MethodGet, agentID, kubePath, nil)
	if err != nil {
		return nil, fmt.Errorf("proxy request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("agent returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}

	var nodeList corev1.NodeList
	if err := json.Unmarshal(body, &nodeList); err != nil {
		return nil, fmt.Errorf("decode node list: %w", err)
	}

	summary := make([]dataPlaneNodeSummary, 0, len(nodeList.Items))
	for _, node := range nodeList.Items {
		ready := false
		for _, cond := range node.Status.Conditions {
			if cond.Type == corev1.NodeReady {
				ready = cond.Status == corev1.ConditionTrue
				break
			}
		}
		managed := node.Labels[enabledLabel] == "true"
		summary = append(summary, dataPlaneNodeSummary{
			Name:      node.Name,
			UID:       node.UID,
			Labels:    node.Labels,
			Addresses: node.Status.Addresses,
			Ready:     ready,
			Managed:   managed,
		})
	}
	return summary, nil
}

// manageDataPlaneNode adds rlark.io/enabled=true to a Kubernetes Node in a data-plane cluster.
// agent_id identifies the cluster agent; node_name is the Kubernetes Node name.
func (g *Gateway) manageDataPlaneNode(c *gin.Context) {
	g.setDataPlaneNodeLabel(c, true)
}

// unmanageDataPlaneNode removes rlark.io/enabled label from a Kubernetes Node in a data-plane cluster.
func (g *Gateway) unmanageDataPlaneNode(c *gin.Context) {
	g.setDataPlaneNodeLabel(c, false)
}

// setDataPlaneNodeLabel is the shared implementation for manage/unmanage.
// enable=true adds the label via strategic merge patch;
// enable=false removes it via JSON merge patch where null is the standard delete marker (RFC 7396).
func (g *Gateway) setDataPlaneNodeLabel(c *gin.Context, enable bool) {
	ctx := c.Request.Context()

	agentID := c.Param("agent_id")
	nodeName := c.Param("node_name")
	if agentID == "" || nodeName == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "agent_id and node_name are required")
		return
	}
	if g.kubeClient == nil || g.serverTransport == nil {
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "management or backend API unavailable")
		return
	}
	namespace := "rlark-" + agentID
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "resolve Cluster", err)
		return
	}
	cluster, err := nodemetadata.ClusterForNamespace(clusters.Items, namespace)
	if err != nil {
		respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
		return
	}
	if cluster.Spec.EffectiveManagementMode() != v1alpha1.ClusterManagementModeClusterAgent || cluster.Spec.Delisted || !cluster.DeletionTimestamp.IsZero() {
		respondError(c, http.StatusConflict, CodeResourceConflict, "Cluster does not permit Kubernetes enrollment changes")
		return
	}
	node, err := g.kubeClient.RlinfV1alpha1().Nodes(namespace).Get(ctx, nodeName, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		respondKubeError(c, "read management Node", err)
		return
	}
	if apierrors.IsNotFound(err) {
		node = nil
	}
	if node != nil {
		if err := nodemetadata.ValidateKubernetesScope(node, cluster); err != nil {
			respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
			return
		}
	}

	if !enable {
		// 取消纳管前置校验:管理面 Node CR 与 K8s Node 同名,位于 agent 命名空间。
		if g.kubeClient == nil {
			respondError(c, http.StatusNotFound, CodeInvalidRequest, "kube client not configured")
			return
		}

		// 校验 1: 节点必须已 cordon,避免取消纳管过程中有新任务被调度上来。
		if err := ensureNodeCordoned(ctx, g.kubeClient, namespace, nodeName); err != nil {
			if errors.Is(err, errNodeNotCordoned) {
				rejectNodeUnmanageNotCordoned(c, namespace, nodeName)
				return
			}
			respondError(c, http.StatusInternalServerError, CodeInternalError, fmt.Sprintf("check node cordon state: %v", err))
			return
		}

		// 校验 2: 节点上仍观测到任务时拒绝取消纳管,避免工作负载失去状态上报而被遗弃;
		// 运维需先排空节点并等待任务全部迁离。
		tasks, err := tasksObservedOnNode(ctx, g.kubeClient, namespace, nodeName)
		if err != nil {
			respondError(c, http.StatusInternalServerError, CodeInternalError, fmt.Sprintf("list tasks on node: %v", err))
			return
		}
		if len(tasks) > 0 {
			rejectNodeUnmanage(c, namespace, nodeName, tasks)
			return
		}
	}
	kubePath := "/api/v1/nodes/" + url.PathEscape(nodeName)
	native, err := g.readRelayNode(ctx, agentID, kubePath)
	if err != nil {
		respondKubeError(c, "read backend Node", err)
		return
	}
	if native.Name != nodeName || native.UID == "" || native.ResourceVersion == "" || !native.DeletionTimestamp.IsZero() || (node != nil && (node.Status.KubernetesNodeUID == "" || node.Status.KubernetesNodeUID != native.UID)) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "backend Node instance is not verified")
		return
	}
	// Enrollment may not bypass a foreign or unreleased business-key owner.
	if node == nil {
		if _, exists := native.Annotations[nodemetadata.LabelsOwner]; exists {
			respondError(c, http.StatusConflict, CodeResourceConflict, "backend has an orphan label ownership record")
			return
		}
		if _, exists := native.Annotations[nodemetadata.AnnotationsOwner]; exists {
			respondError(c, http.StatusConflict, CodeResourceConflict, "backend has an orphan annotation ownership record")
			return
		}
	} else {
		if err := nodemetadata.ValidateBackendOwners(node, native, nil); err != nil {
			respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
			return
		}
	}
	current, readErr := g.kubeClient.RlinfV1alpha1().Nodes(namespace).Get(ctx, nodeName, metav1.GetOptions{})
	if (node == nil && !apierrors.IsNotFound(readErr)) || (node != nil && (readErr != nil || current.UID != node.UID || current.ResourceVersion != node.ResourceVersion)) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "management Node changed during enrollment check")
		return
	}
	if !enable && node != nil {
		if !current.Spec.Unschedulable {
			rejectNodeUnmanageNotCordoned(c, namespace, nodeName)
			return
		}
		tasks, err := tasksObservedOnNode(ctx, g.kubeClient, namespace, nodeName)
		if err != nil {
			respondKubeError(c, "recheck tasks", err)
			return
		}
		if len(tasks) > 0 {
			rejectNodeUnmanage(c, namespace, nodeName, tasks)
			return
		}
	}
	latest, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, "recheck Cluster", err)
		return
	}
	latestScope, err := nodemetadata.ClusterForNamespace(latest.Items, namespace)
	if err != nil || latestScope.UID != cluster.UID || latestScope.ResourceVersion != cluster.ResourceVersion || !reflect.DeepEqual(latestScope.Spec, cluster.Spec) {
		respondError(c, http.StatusConflict, CodeResourceConflict, "Cluster scope changed during enrollment check")
		return
	}

	var (
		patchBody   []byte
		contentType string
	)
	if enable {
		// Strategic merge patch safely adds/overwrites the single label without
		// touching other metadata fields.
		patchBody, err = json.Marshal(map[string]any{
			"metadata": map[string]any{
				"uid": native.UID, "resourceVersion": native.ResourceVersion,
				"labels": map[string]string{
					enabledLabel: "true",
				},
			},
		})
		contentType = string(types.StrategicMergePatchType)
	} else {
		// JSON merge patch (RFC 7396) uses null as the canonical delete marker;
		// this is unambiguous for Kubernetes map fields unlike strategic merge patch.
		patchBody, err = json.Marshal(map[string]any{
			"metadata": map[string]any{
				"uid": native.UID, "resourceVersion": native.ResourceVersion,
				"labels": map[string]any{
					enabledLabel: nil,
				},
			},
		})
		contentType = string(types.MergePatchType)
	}
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, fmt.Sprintf("build patch: %v", err))
		return
	}

	headers := map[string]string{
		"Content-Type": contentType,
	}
	resp, err := g.proxyKubeRequestWithHeaders(ctx, http.MethodPatch, agentID, kubePath, patchBody, headers)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "node enrollment request failed; reread before retrying")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "read enrollment response failed; reread before retrying")
		return
	}
	if resp.StatusCode >= 300 {
		// Native Status messages can contain the Agent identity and internal
		// cluster details. Preserve common retry and authorization semantics.
		switch resp.StatusCode {
		case http.StatusForbidden:
			respondError(c, http.StatusForbidden, CodeForbidden, localizedMessage(requestLanguage(c),
				"节点标签变更被拒绝，请检查集群 Agent 权限。", "Node label change denied. Check cluster Agent permissions."))
		case http.StatusConflict:
			respondError(c, http.StatusConflict, CodeResourceConflict, localizedMessage(requestLanguage(c),
				"节点状态冲突，请刷新并检查调度状态和任务。", "Node conflict. Refresh and check scheduling and tasks."))
		default:
			respondError(c, resp.StatusCode, CodeUpstreamUnavailable, localizedMessage(requestLanguage(c),
				"无法确认节点标签变更结果，请刷新核对。", "Node label change unconfirmed. Refresh to verify."))
		}
		return
	}

	// Return a minimal confirmation.
	c.JSON(http.StatusOK, gin.H{
		"agentId":  agentID,
		"nodeName": nodeName,
		"enabled":  enable,
	})
}

// listDataPlaneNodesForCluster lists nodes for a single data-plane cluster.
func (g *Gateway) listDataPlaneNodesForCluster(c *gin.Context) {
	ctx := c.Request.Context()
	agentID := c.Param("agent_id")
	if agentID == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "agent_id is required")
		return
	}

	nodes, err := g.fetchDataPlaneNodes(ctx, agentID)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, inventoryUnavailable(c))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"cluster": agentID,
		"nodes":   nodes,
	})
}

// patchNodeLabelsRelay performs a one-shot native label edit, not a Spec write.
func (g *Gateway) patchNodeLabelsRelay(c *gin.Context) {
	g.patchNodeMetadataRelay(c, "labels")
}

func (g *Gateway) patchNodeAnnotationsRelay(c *gin.Context) {
	g.patchNodeMetadataRelay(c, "annotations")
}

// patchNodeMetadataRelay validates scope, instance and ownership before relaying
// a single metadata map with native UID/resourceVersion preconditions.
func (g *Gateway) patchNodeMetadataRelay(c *gin.Context, field string) {
	if g.kubeClient == nil || g.serverTransport == nil {
		respondError(c, http.StatusNotFound, CodeInvalidRequest, "kube client or server transport not configured")
		return
	}

	name := c.Param("name")
	namespace := c.Query("namespace")
	if name == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "name is required")
		return
	}
	if namespace == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "namespace query parameter is required")
		return
	}
	if !g.authorizeTenantObjectByName(c, "nodes", namespace, name) {
		return
	}

	// Parse body early; malformed JSON is a client error before we do any IO.
	bodyBytes, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	if err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
		return
	}
	var body map[string]json.RawMessage
	if len(bodyBytes) > 0 {
		if err := json.Unmarshal(bodyBytes, &body); err != nil {
			respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, err.Error())
			return
		}
	}

	var entries map[string]any
	if len(body) != 1 || json.Unmarshal(body[field], &entries) != nil || len(entries) == 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, field+" must be the only field and contain a nonempty map")
		return
	}
	validate := nodemetadata.ValidateRelayLabels
	if field == "annotations" {
		validate = nodemetadata.ValidateRelayAnnotations
	}
	if err := validate(entries); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	}
	node, err := g.kubeClient.RlinfV1alpha1().Nodes(namespace).Get(c.Request.Context(), name, metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, "get management Node", err)
		return
	}
	desired := node.Spec.NodeLabels
	if field == "annotations" {
		desired = node.Spec.NodeAnnotations
	}
	for key := range entries {
		if _, managed := desired[key]; managed {
			respondError(c, http.StatusConflict, CodeResourceConflict, "key is managed through Spec; edit the desired metadata instead")
			return
		}
	}

	ctx := c.Request.Context()
	cluster, err := g.nodeRelayCluster(ctx, node)
	if err != nil {
		respondKubeError(c, "resolve Node cluster", err)
		return
	}
	agentNamespace := cluster.Spec.AgentNamespace
	agentID := strings.TrimPrefix(agentNamespace, "rlark-")
	if agentID == agentNamespace || agentID == "" {
		respondError(c, http.StatusInternalServerError, CodeInternalError,
			fmt.Sprintf("cluster %q agentNamespace %q has invalid format (expected rlark-<agentID>)", cluster.Name, agentNamespace))
		return
	}
	kubePath := "/api/v1/nodes/" + url.PathEscape(name)
	native, err := g.readRelayNode(ctx, agentID, kubePath)
	if err != nil {
		respondKubeError(c, "read backend Node", err)
		return
	}
	if node.UID == "" || native.Name != node.Name || native.UID == "" || native.ResourceVersion == "" || !native.DeletionTimestamp.IsZero() || node.Status.KubernetesNodeUID == "" || node.Status.KubernetesNodeUID != native.UID {
		respondError(c, http.StatusConflict, CodeResourceConflict, "backend Node observation is missing or belongs to a different instance; wait for discovery before editing")
		return
	}
	labels, annotations := entries, map[string]any(nil)
	if field == "annotations" {
		labels, annotations = nil, entries
	}
	if err := nodemetadata.ValidateBackendMetadataOwners(node, native, labels, annotations); err != nil {
		respondError(c, http.StatusConflict, CodeResourceConflict, err.Error())
		return
	}
	// Recheck the management object after the remote read. This narrows, but
	// cannot eliminate, the transaction window between two independent APIs.
	current, err := g.kubeClient.RlinfV1alpha1().Nodes(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		respondKubeError(c, "recheck management Node", err)
		return
	}
	if current.UID != node.UID || current.ResourceVersion != node.ResourceVersion || current.Status.KubernetesNodeUID != node.Status.KubernetesNodeUID || tenant.IDOf(current) != tenant.IDOf(node) || !reflect.DeepEqual(current.Spec.NodeLabels, node.Spec.NodeLabels) || !reflect.DeepEqual(current.Spec.NodeAnnotations, node.Spec.NodeAnnotations) || !current.DeletionTimestamp.IsZero() {
		respondError(c, http.StatusConflict, CodeResourceConflict, "management Node changed; read it again before retrying")
		return
	}
	currentCluster, err := g.nodeRelayCluster(ctx, current)
	if err != nil {
		respondKubeError(c, "recheck Node cluster", err)
		return
	}
	if currentCluster.UID != cluster.UID || currentCluster.ResourceVersion != cluster.ResourceVersion || currentCluster.Spec.AgentNamespace != cluster.Spec.AgentNamespace {
		respondError(c, http.StatusConflict, CodeResourceConflict, "Cluster changed; resolve the Node scope again before retrying")
		return
	}

	// Build the strategic merge patch body that the data-plane K8s API accepts.
	// Wrap only the requested metadata map, preserving unrelated native keys.
	patchBody, err := json.Marshal(map[string]any{
		"metadata": map[string]any{
			"uid":             native.UID,
			"resourceVersion": native.ResourceVersion,
			field:             entries,
		},
	})
	if err != nil {
		respondError(c, http.StatusInternalServerError, CodeInternalError, fmt.Sprintf("build patch: %v", err))
		return
	}

	headers := map[string]string{
		"Content-Type": string(types.StrategicMergePatchType),
	}
	resp, err := g.proxyKubeRequestWithHeaders(ctx, http.MethodPatch, agentID, kubePath, patchBody, headers)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, fmt.Sprintf("relay to agent %s: %v", agentID, err))
		return
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "read relay response failed; reread backend state before retrying")
		return
	}
	if resp.StatusCode >= 300 {
		// Surface agent's response verbatim so the caller sees K8s validation
		// errors, including conflicts and the native total annotation size limit.
		c.Data(resp.StatusCode, "application/json", respBody)
		return
	}

	// Relay succeeded. Return a minimal confirmation — the caller doesn't need
	// the full K8s Node object back, and the next UI refresh will pick up the
	// change through observedNodeLabels or observedNodeAnnotations.
	c.JSON(http.StatusOK, gin.H{
		"success":  true,
		"agentId":  agentID,
		"nodeName": name,
	})
}

func (g *Gateway) nodeRelayCluster(ctx context.Context, node *v1alpha1.Node) (*v1alpha1.Cluster, error) {
	resource := v1alpha1.GroupVersion.WithResource("nodes").GroupResource()
	conflict := func(message string) (*v1alpha1.Cluster, error) {
		return nil, apierrors.NewConflict(resource, node.Name, errors.New(message))
	}
	if !node.DeletionTimestamp.IsZero() {
		return conflict("Node deletion is in progress")
	}
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	found, err := nodemetadata.ClusterForNamespace(clusters.Items, node.Namespace)
	if err != nil {
		return conflict(err.Error())
	}
	if err := nodemetadata.ValidateKubernetesScope(node, found); err != nil {
		return conflict(err.Error())
	}
	return found, nil
}

func (g *Gateway) readRelayNode(ctx context.Context, agentID, path string) (*corev1.Node, error) {
	resp, err := g.proxyKubeRequest(ctx, http.MethodGet, agentID, path, nil)
	if err != nil {
		return nil, fmt.Errorf("read backend Node: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read backend Node response: %w", err)
	}
	if resp.StatusCode >= 300 {
		var status metav1.Status
		if json.Unmarshal(data, &status) == nil && status.Kind == "Status" {
			return nil, &apierrors.StatusError{ErrStatus: status}
		}
		return nil, apierrors.NewGenericServerResponse(resp.StatusCode, http.MethodGet, corev1.Resource("nodes"), "", "backend Node read failed", 0, false)
	}
	var node corev1.Node
	if err := json.Unmarshal(data, &node); err != nil {
		return nil, fmt.Errorf("decode backend Node: %w", err)
	}
	return &node, nil
}
