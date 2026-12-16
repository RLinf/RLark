package node

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const nodeLabelsOwnerAnnotation = "rlark.io/node-labels-owner"

// This record is persisted with the labels on the backend object. It is a
// cooperative ownership contract, not protection from privileged native writers.
type nodeLabelsOwner struct {
	Version    int               `json:"version"`
	Namespace  string            `json:"namespace"`
	NodeUID    types.UID         `json:"nodeUID"`
	BackendUID types.UID         `json:"backendUID"`
	Labels     map[string]string `json:"labels"`
}

func desiredNodeLabels(local *corev1.Node, node *rlarkv1alpha1.Node) (*corev1.Node, error) {
	if err := rlarkv1alpha1.ValidateNodeLabels(node.Spec.NodeLabels); err != nil {
		return nil, err
	}
	if node.UID == "" || local.UID == "" {
		return nil, fmt.Errorf("node identity is missing")
	}
	if node.Status.KubernetesNodeUID != "" && node.Status.KubernetesNodeUID != local.UID {
		return nil, fmt.Errorf("backend Node instance changed")
	}
	owner := nodeLabelsOwner{Version: 1, Namespace: node.Namespace, NodeUID: node.UID, BackendUID: local.UID, Labels: map[string]string{}}
	if raw, exists := local.Annotations[nodeLabelsOwnerAnnotation]; exists {
		// Decode into an empty record: defaulting identity fields here would
		// silently adopt an incomplete legacy/foreign ownership marker.
		owner = nodeLabelsOwner{}
		if err := json.Unmarshal([]byte(raw), &owner); err != nil {
			return nil, fmt.Errorf("invalid label ownership record")
		}
		if owner.Version != 1 || owner.Namespace != node.Namespace || owner.NodeUID != node.UID || owner.BackendUID != local.UID || owner.Labels == nil {
			return nil, fmt.Errorf("label ownership record belongs to a different instance")
		}
		if err := rlarkv1alpha1.ValidateNodeLabels(owner.Labels); err != nil {
			return nil, fmt.Errorf("invalid owned labels")
		}
	}
	for key, value := range owner.Labels {
		if current, exists := local.Labels[key]; exists && current != value {
			return nil, fmt.Errorf("owned label %q was changed externally", key)
		}
	}
	for key := range node.Spec.NodeLabels {
		if _, owned := owner.Labels[key]; !owned {
			if _, exists := local.Labels[key]; exists {
				return nil, fmt.Errorf("label %q has no proven ownership", key)
			}
		}
	}
	next := local.DeepCopy()
	if next.Labels == nil {
		next.Labels = map[string]string{}
	}
	for key := range owner.Labels {
		delete(next.Labels, key)
	}
	for key, value := range node.Spec.NodeLabels {
		next.Labels[key] = value
	}
	if next.Annotations == nil {
		next.Annotations = map[string]string{}
	}
	if len(node.Spec.NodeLabels) == 0 {
		delete(next.Annotations, nodeLabelsOwnerAnnotation)
	} else {
		owner.Labels = maps.Clone(node.Spec.NodeLabels)
		raw, err := json.Marshal(owner)
		if err != nil {
			return nil, fmt.Errorf("encode label ownership: %w", err)
		}
		next.Annotations[nodeLabelsOwnerAnnotation] = string(raw)
	}
	return next, nil
}

func (r *pullNodeReconciler) reconcileNodeLabels(ctx context.Context, local *corev1.Node, node *rlarkv1alpha1.Node) error {
	// No adoption/cleanup during management deletion, and no status churn for
	// existing installations that never opted into this contract.
	if !node.DeletionTimestamp.IsZero() {
		return nil
	}
	_, hasOwner := local.Annotations[nodeLabelsOwnerAnnotation]
	if node.Spec.NodeLabels == nil && !hasOwner && node.Status.NodeLabelsStatus == nil {
		return nil
	}
	status := &rlarkv1alpha1.NodeLabelsStatus{
		ObservedGeneration: node.Generation,
		DesiredRevision:    rlarkv1alpha1.NodeLabelsRevision(node.Spec.NodeLabels),
		ObservedAt:         metav1.NewTime(time.Now()),
	}
	if node.Status.NodeLabelsStatus != nil {
		status.AppliedRevision = node.Status.NodeLabelsStatus.AppliedRevision
	}
	next, applyErr := desiredNodeLabels(local, node)
	if applyErr != nil {
		status.State = rlarkv1alpha1.NodeLabelsConflict
		status.Reason = "LabelOwnershipConflict"
		status.Message = applyErr.Error()
	} else {
		if !maps.Equal(next.Labels, local.Labels) || !maps.Equal(next.Annotations, local.Annotations) {
			patch := client.MergeFromWithOptions(local.DeepCopy(), client.MergeFromWithOptimisticLock{})
			var data []byte
			data, applyErr = patch.Data(next)
			if applyErr == nil {
				var body map[string]any
				applyErr = json.Unmarshal(data, &body)
				if applyErr == nil {
					metadata, ok := body["metadata"].(map[string]any)
					if !ok {
						return fmt.Errorf("label patch has no metadata preconditions")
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
				if observed.UID != local.UID || !maps.Equal(observed.Labels, next.Labels) || observed.Annotations[nodeLabelsOwnerAnnotation] != next.Annotations[nodeLabelsOwnerAnnotation] {
					applyErr = fmt.Errorf("backend labels changed before confirmation")
				} else {
					*local = observed
				}
			}
		}
		if applyErr != nil {
			status.State = rlarkv1alpha1.NodeLabelsFailed
			status.Reason = "BackendWriteFailed"
			status.Message = "Backend label update could not be confirmed; retrying from current state."
		} else {
			status.State = rlarkv1alpha1.NodeLabelsApplied
			status.Reason = "LabelsApplied"
			status.AppliedRevision = status.DesiredRevision
		}
	}
	// Status updates trigger the management watch too. Refresh the timestamp at
	// most once per periodic observation interval instead of creating a hot loop.
	if previous := node.Status.NodeLabelsStatus; previous != nil {
		comparison := *status
		comparison.ObservedAt = previous.ObservedAt
		age := time.Since(previous.ObservedAt.Time)
		if reflect.DeepEqual(&comparison, previous) && age >= 0 && age < 25*time.Second {
			if status.State == rlarkv1alpha1.NodeLabelsFailed {
				return applyErr
			}
			return nil
		}
	}
	before := node.DeepCopy()
	node.Status.NodeLabelsStatus = status
	if err := r.c.ManagementClient.Status().Patch(ctx, node, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return fmt.Errorf("publish node label observation: %w", err)
	}
	// Ownership conflicts are durable until inputs/backend change. Periodic
	// reconciliation still notices external repair, including lost watch events.
	if status.State == rlarkv1alpha1.NodeLabelsFailed {
		return applyErr
	}
	return nil
}
