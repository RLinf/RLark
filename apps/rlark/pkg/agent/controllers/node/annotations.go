package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const nodeAnnotationsOwnerAnnotation = "rlark.io/node-annotations-owner"

// nodeAnnotationIntentError distinguishes invalid desired input from corrupt
// persisted ownership, which may fail the same validator but requires repair.
type nodeAnnotationIntentError struct{ err error }

func (e *nodeAnnotationIntentError) Error() string { return e.err.Error() }
func (e *nodeAnnotationIntentError) Unwrap() error { return e.err }

// nodeAnnotationsOwner is independent of label ownership. Native privileged
// writers can change it; it is a cooperative ownership record, not authorization.
type nodeAnnotationsOwner struct {
	Version     int               `json:"version"`
	Namespace   string            `json:"namespace"`
	NodeUID     types.UID         `json:"nodeUID"`
	BackendUID  types.UID         `json:"backendUID"`
	Annotations map[string]string `json:"annotations"`
}

func desiredNodeAnnotations(local *corev1.Node, node *v1alpha1.Node) (*corev1.Node, error) {
	if err := v1alpha1.ValidateNodeAnnotations(node.Spec.NodeAnnotations); err != nil {
		return nil, &nodeAnnotationIntentError{err: err}
	}
	if node.UID == "" || local.UID == "" {
		return nil, fmt.Errorf("node identity is missing")
	}
	if node.Status.KubernetesNodeUID != "" && node.Status.KubernetesNodeUID != local.UID {
		return nil, fmt.Errorf("backend Node instance changed")
	}
	owner := nodeAnnotationsOwner{Version: 1, Namespace: node.Namespace, NodeUID: node.UID, BackendUID: local.UID, Annotations: map[string]string{}}
	if raw, exists := local.Annotations[nodeAnnotationsOwnerAnnotation]; exists {
		owner = nodeAnnotationsOwner{}
		if err := json.Unmarshal([]byte(raw), &owner); err != nil {
			return nil, fmt.Errorf("invalid annotation ownership record")
		}
		if owner.Version != 1 || owner.Namespace != node.Namespace || owner.NodeUID != node.UID || owner.BackendUID != local.UID || owner.Annotations == nil {
			return nil, fmt.Errorf("annotation ownership record belongs to a different instance")
		}
		if err := v1alpha1.ValidateNodeAnnotations(owner.Annotations); err != nil {
			return nil, fmt.Errorf("invalid owned annotations")
		}
	}
	for key, value := range owner.Annotations {
		if current, exists := local.Annotations[key]; exists && current != value {
			return nil, fmt.Errorf("owned annotation %q was changed externally", key)
		}
	}
	for key := range node.Spec.NodeAnnotations {
		if _, owned := owner.Annotations[key]; !owned {
			if _, exists := local.Annotations[key]; exists {
				return nil, fmt.Errorf("annotation %q has no proven ownership", key)
			}
		}
	}
	next := local.DeepCopy()
	if next.Annotations == nil {
		next.Annotations = map[string]string{}
	}
	for key := range owner.Annotations {
		delete(next.Annotations, key)
	}
	for key, value := range node.Spec.NodeAnnotations {
		next.Annotations[key] = value
	}
	if len(node.Spec.NodeAnnotations) == 0 {
		delete(next.Annotations, nodeAnnotationsOwnerAnnotation)
	} else {
		owner.Annotations = maps.Clone(node.Spec.NodeAnnotations)
		raw, err := json.Marshal(owner)
		if err != nil {
			return nil, fmt.Errorf("encode annotation ownership: %w", err)
		}
		next.Annotations[nodeAnnotationsOwnerAnnotation] = string(raw)
	}
	return next, nil
}

func (r *pullNodeReconciler) reconcileNodeAnnotations(ctx context.Context, local *corev1.Node, node *v1alpha1.Node) error {
	if !node.DeletionTimestamp.IsZero() {
		return nil
	}
	_, hasOwner := local.Annotations[nodeAnnotationsOwnerAnnotation]
	if node.Spec.NodeAnnotations == nil && !hasOwner && node.Status.NodeAnnotationsStatus == nil {
		return nil
	}
	status := &v1alpha1.NodeAnnotationsStatus{ObservedGeneration: node.Generation, DesiredRevision: v1alpha1.NodeAnnotationsRevision(node.Spec.NodeAnnotations), ObservedAt: metav1.NewTime(time.Now())}
	if previous := node.Status.NodeAnnotationsStatus; previous != nil {
		status.AppliedRevision = previous.AppliedRevision
	}
	next, applyErr := desiredNodeAnnotations(local, node)
	if applyErr != nil {
		status.State, status.Reason = v1alpha1.NodeAnnotationsConflict, "AnnotationOwnershipConflict"
		var invalidIntent *nodeAnnotationIntentError
		if errors.As(applyErr, &invalidIntent) {
			status.Reason = "InvalidNodeAnnotations"
		}
		// Do not expose annotation values, including invalid structured content.
		status.Message = applyErr.Error()
	} else {
		if !maps.Equal(next.Annotations, local.Annotations) {
			patch := client.MergeFromWithOptions(local.DeepCopy(), client.MergeFromWithOptimisticLock{})
			var data []byte
			data, applyErr = patch.Data(next)
			if applyErr == nil {
				var body map[string]any
				applyErr = json.Unmarshal(data, &body)
				if applyErr == nil {
					metadata, ok := body["metadata"].(map[string]any)
					if !ok {
						return fmt.Errorf("annotation patch has no metadata preconditions")
					}
					metadata["uid"] = local.UID
					data, applyErr = json.Marshal(body)
				}
				if applyErr == nil {
					applyErr = r.c.LocalKubeClient.Patch(ctx, next, client.RawPatch(types.MergePatchType, data))
				}
			}
		}
		if applyErr == nil {
			var observed corev1.Node
			applyErr = r.c.LocalKubeClient.Get(ctx, types.NamespacedName{Name: local.Name}, &observed)
			if applyErr == nil {
				if observed.UID != local.UID || !maps.Equal(observed.Annotations, next.Annotations) {
					applyErr = fmt.Errorf("backend annotations changed before confirmation")
				} else {
					*local = observed
				}
			}
		}
		if applyErr != nil {
			status.State, status.Reason = v1alpha1.NodeAnnotationsFailed, "BackendWriteFailed"
			status.Message = "Backend annotation update could not be confirmed; retrying from current state."
		} else {
			status.State, status.Reason, status.AppliedRevision = v1alpha1.NodeAnnotationsApplied, "AnnotationsApplied", status.DesiredRevision
		}
	}
	if previous := node.Status.NodeAnnotationsStatus; previous != nil {
		comparison := *status
		comparison.ObservedAt = previous.ObservedAt
		age := time.Since(previous.ObservedAt.Time)
		if reflect.DeepEqual(&comparison, previous) && age >= 0 && age < 25*time.Second {
			if status.State == v1alpha1.NodeAnnotationsFailed {
				return applyErr
			}
			return nil
		}
	}
	before := node.DeepCopy()
	node.Status.NodeAnnotationsStatus = status
	if err := r.c.ManagementClient.Status().Patch(ctx, node, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("publish node annotation observation: %w", err)
	}
	if status.State == v1alpha1.NodeAnnotationsFailed {
		return applyErr
	}
	return nil
}
