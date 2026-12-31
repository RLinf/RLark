package resources

import (
	"reflect"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodemetadata"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

func validateNodeMetadataCreate(node *rlarkv1alpha1.Node) error {
	// These two fields are supplied by the authenticated Gateway creation path,
	// not by backend observation. No other system metadata may be initialized.
	labels := make(map[string]string, len(node.Labels))
	annotations := make(map[string]string, len(node.Annotations))
	for key, value := range node.Labels {
		if key != tenant.IDLabel {
			labels[key] = value
		}
	}
	for key, value := range node.Annotations {
		if key != tenant.CreatedByAnnotation {
			annotations[key] = value
		}
	}
	if err := nodemetadata.ValidateManagementChange(nil, labels, nil, annotations); err != nil {
		return invalidNodeMetadata(node, err.Error())
	}
	if !reflect.DeepEqual(node.Status, rlarkv1alpha1.NodeStatus{}) {
		return invalidNodeMetadata(node, "Node status is maintained by controllers")
	}
	return nil
}

func validateNodeMetadataUpdate(current, next *rlarkv1alpha1.Node) error {
	if err := nodemetadata.ValidateManagementChange(current.Labels, next.Labels, current.Annotations, next.Annotations); err != nil {
		return invalidNodeMetadata(next, err.Error())
	}
	if !reflect.DeepEqual(next.Status, rlarkv1alpha1.NodeStatus{}) && !apiequality.Semantic.DeepEqual(current.Status, next.Status) {
		return invalidNodeMetadata(next, "Node status is maintained by controllers")
	}
	return nil
}

func invalidNodeMetadata(node *rlarkv1alpha1.Node, message string) error {
	return apierrors.NewInvalid(rlarkv1alpha1.GroupVersion.WithKind("Node").GroupKind(), node.Name,
		field.ErrorList{field.Forbidden(field.NewPath("metadata"), message)})
}

func validateNodeLabelIntent(node *rlarkv1alpha1.Node) error {
	if (node.Spec.Runtime.Type == rlarkv1alpha1.AgentTypeDocker || node.Spec.Runtime.Type == rlarkv1alpha1.AgentTypeRaw) && len(node.Spec.Operations) != 0 {
		return apierrors.NewInvalid(rlarkv1alpha1.GroupVersion.WithKind("Node").GroupKind(), node.Name, field.ErrorList{field.Forbidden(field.NewPath("spec", "operations"), "service-only nodes do not support workload lifecycle operations")})
	}
	if err := rlarkv1alpha1.ValidateNodeLabels(node.Spec.NodeLabels); err != nil {
		return apierrors.NewInvalid(rlarkv1alpha1.GroupVersion.WithKind("Node").GroupKind(), node.Name,
			field.ErrorList{field.Invalid(field.NewPath("spec", "nodeLabels"), nil, err.Error())})
	}
	if err := rlarkv1alpha1.ValidateNodeAnnotations(node.Spec.NodeAnnotations); err != nil {
		return apierrors.NewInvalid(rlarkv1alpha1.GroupVersion.WithKind("Node").GroupKind(), node.Name,
			field.ErrorList{field.Invalid(field.NewPath("spec", "nodeAnnotations"), nil, err.Error())})
	}
	return nil
}

func validateNodeIdentityUpdate(current, next *rlarkv1alpha1.Node) error {
	if current.Spec.Identity.ID == "" || (current.Spec.Runtime.Type != rlarkv1alpha1.AgentTypeDocker && current.Spec.Runtime.Type != rlarkv1alpha1.AgentTypeRaw) {
		return nil
	}
	if current.Spec.Identity.ID != next.Spec.Identity.ID || current.Spec.Runtime.Type != next.Spec.Runtime.Type {
		return apierrors.NewInvalid(rlarkv1alpha1.GroupVersion.WithKind("Node").GroupKind(), next.Name, field.ErrorList{field.Forbidden(field.NewPath("spec", "identity"), "registered service node identity and runtime are immutable")})
	}
	return nil
}
