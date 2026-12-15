package agent

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// guardNativeNodeWrite is the execution boundary for Node proxy mutations. The
// native API enforces the final UID/version CAS; this guard checks current scope,
// intent and owners again rather than trusting a preceding Gateway check.
func (a *Agent) guardNativeNodeWrite(c *gin.Context) bool {
	path := c.Request.URL.Path
	if (path != "/api/v1/nodes" && !strings.HasPrefix(path, "/api/v1/nodes/")) || c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
		return true
	}
	name := strings.TrimPrefix(path, "/api/v1/nodes/")
	deny := func(code int, message string) bool {
		c.JSON(code, metav1.Status{TypeMeta: metav1.TypeMeta{Kind: "Status", APIVersion: "v1"}, Status: metav1.StatusFailure, Code: int32(code), Message: message})
		return false
	}
	if strings.Contains(name, "/") {
		return deny(http.StatusForbidden, "Node subresource mutation is not exposed by the metadata proxy")
	}
	if path == "/api/v1/nodes" {
		return deny(http.StatusForbidden, "Node collection mutation is not exposed by the metadata proxy")
	}
	if c.Request.Method != http.MethodPatch {
		return deny(http.StatusForbidden, "Node proxy permits only conditional metadata patches")
	}
	if a.managementClient == nil || a.localKubeClient == nil {
		return deny(http.StatusServiceUnavailable, "Node scope APIs unavailable")
	}
	if typ := c.ContentType(); typ != string(types.MergePatchType) && typ != string(types.StrategicMergePatchType) {
		return deny(http.StatusBadRequest, "Node metadata requires a merge patch")
	}
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, 256<<10))
	if err != nil {
		return deny(http.StatusBadRequest, "invalid Node patch body")
	}
	var patch struct {
		Metadata struct {
			UID             types.UID      `json:"uid"`
			ResourceVersion string         `json:"resourceVersion"`
			Labels          map[string]any `json:"labels"`
			Annotations     map[string]any `json:"annotations"`
		} `json:"metadata"`
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&patch); err != nil {
		return deny(http.StatusBadRequest, "Node proxy accepts metadata keys and identity preconditions only")
	}
	// Explicit null is a whole-map deletion, not an absent map. Reject it even
	// when the other map is valid so ownership records cannot be erased.
	var raw struct {
		Metadata map[string]json.RawMessage `json:"metadata"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return deny(http.StatusBadRequest, "invalid Node patch body")
	}
	_, hasLabels := raw.Metadata["labels"]
	_, hasAnnotations := raw.Metadata["annotations"]
	if hasLabels == hasAnnotations {
		return deny(http.StatusBadRequest, "Node proxy accepts exactly one metadata map")
	}
	if d.Decode(new(any)) != io.EOF || patch.Metadata.UID == "" || patch.Metadata.ResourceVersion == "" || (patch.Metadata.Labels == nil) == (patch.Metadata.Annotations == nil) || len(patch.Metadata.Labels)+len(patch.Metadata.Annotations) == 0 {
		return deny(http.StatusBadRequest, "Node metadata requires UID, resourceVersion and exactly one nonempty map")
	}
	enabled, system := patch.Metadata.Labels[nodemetadata.Enabled]
	if system {
		if len(patch.Metadata.Labels) != 1 || (enabled != nil && enabled != "true") {
			return deny(http.StatusBadRequest, "enrollment changes must contain only enabled=true or null")
		}
	} else if patch.Metadata.Annotations != nil {
		if err := nodemetadata.ValidateRelayAnnotations(patch.Metadata.Annotations); err != nil {
			return deny(http.StatusBadRequest, err.Error())
		}
	} else if err := nodemetadata.ValidateRelayLabels(patch.Metadata.Labels); err != nil {
		return deny(http.StatusBadRequest, err.Error())
	}
	ctx := c.Request.Context()
	namespace := a.config.ClientConfig.ServerNamespace
	clusters, err := a.managementClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return deny(http.StatusServiceUnavailable, "Cluster scope unavailable")
	}
	scope, err := nodemetadata.ClusterForNamespace(clusters.Items, namespace)
	if err != nil {
		return deny(http.StatusConflict, err.Error())
	}
	if scope.Spec.EffectiveManagementMode() != v1alpha1.ClusterManagementModeClusterAgent || scope.Spec.Delisted || !scope.DeletionTimestamp.IsZero() {
		return deny(http.StatusConflict, "Cluster does not permit Kubernetes Node writes")
	}
	node, err := a.managementClient.RlinfV1alpha1().Nodes(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return deny(http.StatusServiceUnavailable, "management Node unavailable")
	}
	if apierrors.IsNotFound(err) {
		node = nil
	}
	native, err := a.localKubeClient.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return deny(http.StatusConflict, "native Node unavailable")
	}
	if native.UID != patch.Metadata.UID || native.ResourceVersion != patch.Metadata.ResourceVersion || !native.DeletionTimestamp.IsZero() {
		return deny(http.StatusConflict, "native Node instance or version changed")
	}
	if node == nil {
		if !system {
			return deny(http.StatusConflict, "management Node observation is required")
		}
		for _, key := range []string{nodemetadata.LabelsOwner, nodemetadata.AnnotationsOwner} {
			if _, exists := native.Annotations[key]; exists {
				return deny(http.StatusConflict, "orphan backend ownership record requires recovery")
			}
		}
	} else {
		if err := nodemetadata.ValidateKubernetesScope(node, scope); err != nil {
			return deny(http.StatusConflict, err.Error())
		}
		if node.Status.KubernetesNodeUID != native.UID {
			return deny(http.StatusConflict, "backend instance has not been observed")
		}
		business := patch.Metadata.Labels
		if system {
			business = nil
		}
		if err := nodemetadata.ValidateBackendMetadataOwners(node, native, business, patch.Metadata.Annotations); err != nil {
			return deny(http.StatusConflict, err.Error())
		}
		if system && enabled == nil {
			if !node.Spec.Unschedulable {
				return deny(http.StatusConflict, "Node must be cordoned before unmanage")
			}
			tasks, err := a.managementClient.RlinfV1alpha1().Tasks(namespace).List(ctx, metav1.ListOptions{})
			if err != nil {
				return deny(http.StatusServiceUnavailable, "Task observation unavailable")
			}
			for _, task := range tasks.Items {
				for _, observed := range task.Status.ObservedNodes {
					if observed == name {
						return deny(http.StatusConflict, "Task still observes Node")
					}
				}
			}
		}
		current, err := a.managementClient.RlinfV1alpha1().Nodes(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil || current.UID != node.UID || current.ResourceVersion != node.ResourceVersion {
			return deny(http.StatusConflict, "management Node changed during execution checks")
		}
	}
	if node == nil {
		_, err := a.managementClient.RlinfV1alpha1().Nodes(namespace).Get(ctx, name, metav1.GetOptions{})
		if !apierrors.IsNotFound(err) {
			return deny(http.StatusConflict, "management Node appeared or became unreadable during execution checks")
		}
	}
	latest, err := a.managementClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return deny(http.StatusServiceUnavailable, "Cluster scope recheck unavailable")
	}
	currentScope, err := nodemetadata.ClusterForNamespace(latest.Items, namespace)
	if err != nil || currentScope.UID != scope.UID || currentScope.ResourceVersion != scope.ResourceVersion {
		return deny(http.StatusConflict, "Cluster changed during execution checks")
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(data))
	return true
}
