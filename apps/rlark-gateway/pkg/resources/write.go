// Package resources owns resource write decoding and metadata propagation.
package resources

import (
	"encoding/json"
	"fmt"

	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DecodeCreate decodes a typed resource and clears caller-provided Task status.
func DecodeCreate[T any](body json.RawMessage) (*T, error) {
	obj := new(T)
	if err := json.Unmarshal(body, obj); err != nil {
		return nil, err
	}
	if task, ok := any(obj).(*rlarkiov1alpha1.Task); ok {
		task.Status = rlarkiov1alpha1.TaskStatus{}
	}
	if node, ok := any(obj).(*rlarkiov1alpha1.Node); ok {
		if err := validateNodeMetadataCreate(node); err != nil {
			return nil, err
		}
		if err := validateNodeLabelIntent(node); err != nil {
			return nil, err
		}
	}
	return obj, nil
}

// DecodeUpdate decodes a resource and propagates the current resource version.
func DecodeUpdate[T any](body json.RawMessage, current *T) (*T, error) {
	obj := new(T)
	if err := json.Unmarshal(body, obj); err != nil {
		return nil, err
	}
	if node, ok := any(obj).(*rlarkiov1alpha1.Node); ok {
		stored := any(current).(*rlarkiov1alpha1.Node)
		if node.Name != stored.Name || (node.Namespace != "" && node.Namespace != stored.Namespace) {
			return nil, invalidNodeMetadata(node, "Node name and namespace must match the update target")
		}
		if (node.UID != "" && node.UID != stored.UID) || (node.ResourceVersion != "" && node.ResourceVersion != stored.ResourceVersion) {
			return nil, apierrors.NewConflict(rlarkiov1alpha1.GroupVersion.WithResource("nodes").GroupResource(), stored.Name, fmt.Errorf("node UID or resourceVersion changed; read the current Node before retrying"))
		}
		if err := validateNodeMetadataUpdate(stored, node); err != nil {
			return nil, err
		}
		node.UID = stored.UID
		node.Namespace = stored.Namespace
		node.ResourceVersion = stored.ResourceVersion
		node.Status = *stored.Status.DeepCopy()
		if err := validateNodeLabelIntent(node); err != nil {
			return nil, err
		}
		if err := validateNodeIdentityUpdate(any(current).(*rlarkiov1alpha1.Node), node); err != nil {
			return nil, err
		}
	} else {
		incoming, stored := any(obj).(metav1.Object), any(current).(metav1.Object)
		// Tenant-scoped updates carry both preconditions from the authorization read.
		// Other callers retain the current-version default of this accessor.
		if incoming.GetUID() == "" || incoming.GetResourceVersion() == "" {
			incoming.SetResourceVersion(stored.GetResourceVersion())
		}
	}
	return obj, nil
}
