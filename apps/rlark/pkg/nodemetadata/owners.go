package nodemetadata

import (
	"encoding/json"
	"fmt"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// ValidateBackendOwners reads the existing independent owner records without
// defaulting missing identities. Requested label keys cannot race pending release.
func ValidateBackendOwners(node *v1alpha1.Node, native *corev1.Node, labelPatch map[string]any) error {
	return ValidateBackendMetadataOwners(node, native, labelPatch, nil)
}

// ValidateBackendMetadataOwners checks both private records and rejects edits to
// keys owned by the corresponding desired map or still awaiting release.
func ValidateBackendMetadataOwners(node *v1alpha1.Node, native *corev1.Node, labelPatch, annotationPatch map[string]any) error {
	for _, key := range []string{LabelsOwner, AnnotationsOwner} {
		raw, exists := native.Annotations[key]
		if !exists {
			continue
		}
		var owner struct {
			Version     int               `json:"version"`
			Namespace   string            `json:"namespace"`
			NodeUID     types.UID         `json:"nodeUID"`
			BackendUID  types.UID         `json:"backendUID"`
			Labels      map[string]string `json:"labels"`
			Annotations map[string]string `json:"annotations"`
		}
		if err := json.Unmarshal([]byte(raw), &owner); err != nil {
			return fmt.Errorf("invalid backend ownership record %q: %w", key, err)
		}
		values := owner.Labels
		validate := v1alpha1.ValidateNodeLabels
		if key == AnnotationsOwner {
			values = owner.Annotations
			validate = v1alpha1.ValidateNodeAnnotations
		}
		if owner.Version != 1 || owner.Namespace != node.Namespace || owner.NodeUID != node.UID || owner.BackendUID != native.UID || values == nil {
			return fmt.Errorf("backend ownership record %q belongs to an unknown or different instance", key)
		}
		if err := validate(values); err != nil {
			return fmt.Errorf("invalid backend ownership keys: %w", err)
		}
		requested := labelPatch
		if key == AnnotationsOwner {
			requested = annotationPatch
		}
		for label := range requested {
			if _, owned := values[label]; owned {
				return fmt.Errorf("metadata key %q still belongs to continuous maintenance; release it through Spec and wait for reconciliation", label)
			}
		}
	}
	for key := range labelPatch {
		if _, owned := node.Spec.NodeLabels[key]; owned {
			return fmt.Errorf("label %q is managed through spec.nodeLabels", key)
		}
	}
	for key := range annotationPatch {
		if _, owned := node.Spec.NodeAnnotations[key]; owned {
			return fmt.Errorf("annotation %q is managed through spec.nodeAnnotations", key)
		}
	}
	return nil
}
