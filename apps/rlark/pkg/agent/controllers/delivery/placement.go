package delivery

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/rlinf/rlark/apps/rlark/pkg/agent/tenantnamespace"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

type tenantDelivery struct{ local client.Client }

// prepare binds tenant declarations to the namespace proven by the Agent. The
// parsed objects belong to this pass. The management declaration is untouched.
func (d tenantDelivery) prepare(ctx context.Context, declaration *corev1.Secret, def distribution.Definition) error {
	labels := declaration.Labels
	registry := labels[common.ImageRegistryDeliveryLabel] == "true"
	storage := labels[common.StorageClassDeliveryLabel] == "true"
	owner := tenant.IDOf(declaration)
	if !registry && !storage && labels[tenant.IDLabel] == "" {
		return nil // platform delivery
	}
	namespace, err := tenant.WorkloadNamespace(owner)
	if err != nil {
		return err
	}
	if def.Config.Targets.Namespaces != nil || (storage && registry) {
		return fmt.Errorf("tenant delivery must have one workload namespace")
	}
	id := strings.TrimSuffix(declaration.Name, "-delivery")
	for _, object := range def.Objects {
		if label := object.GetLabels()[tenant.IDLabel]; label != "" && label != owner {
			return fmt.Errorf("delivery resource has conflicting tenant ownership")
		}
		switch {
		case storage && object.GroupVersionKind() == storagev1.SchemeGroupVersion.WithKind("StorageClass"):
			if err := d.prepareStorageClass(ctx, object, id, namespace); err != nil {
				return err
			}
		default:
			if err := placeTenantObject(object, id, namespace, storage, registry); err != nil {
				return err
			}
		}
		tenant.SetIdentity(object, owner, "", "")
	}
	_, err = tenantnamespace.Ensure(ctx, d.local, owner)
	return err
}

func placeTenantObject(object *unstructured.Unstructured, id, namespace string, storage, registry bool) error {
	oldNamespace := ""
	switch {
	case storage:
		if object.GroupVersionKind() != corev1.SchemeGroupVersion.WithKind("Secret") || !common.IsStorageClassID(id) || object.GetName() != id+"-secret" {
			return fmt.Errorf("unexpected storage delivery resource")
		}
		oldNamespace = metav1.NamespaceSystem
	case registry:
		if object.GroupVersionKind() != corev1.SchemeGroupVersion.WithKind("Secret") || object.GetName() != id || object.GetLabels()[common.ImageRegistryCredentialLabel] != "true" {
			return fmt.Errorf("unexpected registry delivery resource")
		}
		oldNamespace = apis.Namespace
	}
	current := object.GetNamespace()
	if current != "" && current != namespace && current != oldNamespace {
		return fmt.Errorf("delivery resource requests a different tenant namespace")
	}
	object.SetNamespace(namespace)
	return nil
}

func (d tenantDelivery) prepareStorageClass(ctx context.Context, object *unstructured.Unstructured, id, namespace string) error {
	if object.GetName() != id || !common.IsStorageClassID(id) || object.GetNamespace() != "" {
		return fmt.Errorf("unexpected storage class identity in tenant delivery")
	}
	params, _, err := unstructured.NestedStringMap(object.Object, "parameters")
	if err != nil {
		return err
	}
	ns := params[common.CSINodePublishSecretNamespace]
	if params[common.CSINodePublishSecretName] != id+"-secret" || (ns != namespace && ns != metav1.NamespaceSystem) {
		return fmt.Errorf("storage class has a conflicting CSI credential reference")
	}

	// CSI parameters of an installed class are immutable. Do not replace it
	// in-place or prune its old credential while existing volumes may be live.
	var live storagev1.StorageClass
	err = d.local.Get(ctx, client.ObjectKey{Name: id}, &live)
	if err == nil && live.Parameters[common.CSINodePublishSecretNamespace] != namespace {
		return fmt.Errorf("StorageClass %s requires a maintenance migration: move its volumes and verify their data before retiring the old class and credential", id)
	}
	if client.IgnoreNotFound(err) != nil {
		return err
	}
	params[common.CSINodePublishSecretNamespace] = namespace
	return unstructured.SetNestedStringMap(object.Object, params, "parameters")
}

// checkStorageUse keeps kubelet/CSI consumers operational across upgrades and
// deletion. In particular a Retain PV may remain after its claim disappears.
func (d tenantDelivery) checkStorageUse(ctx context.Context, declaration *corev1.Secret, item distribution.InventoryItem) error {
	if item.Group != "" || item.Resource != "secrets" {
		return nil
	}
	if declaration.Labels[common.ImageRegistryDeliveryLabel] == "true" && item.Namespace == apis.Namespace {
		var pods corev1.PodList
		if err := d.local.List(ctx, &pods, client.InNamespace(item.Namespace)); err != nil {
			return err
		}
		for _, pod := range pods.Items {
			for _, ref := range pod.Spec.ImagePullSecrets {
				if ref.Name == item.Name {
					return fmt.Errorf("legacy pull credential is still referenced by Pod %s/%s", pod.Namespace, pod.Name)
				}
			}
		}
	}
	if declaration.Labels[common.StorageClassDeliveryLabel] != "true" {
		return nil
	}
	if item.Namespace == metav1.NamespaceSystem {
		return fmt.Errorf("retained legacy CSI credential %s/%s requires operator verification and removal after migrating its volumes", item.Namespace, item.Name)
	}
	var volumes corev1.PersistentVolumeList
	if err := d.local.List(ctx, &volumes); err != nil {
		return err
	}
	for _, volume := range volumes.Items {
		if csi := volume.Spec.CSI; csi != nil && csi.NodePublishSecretRef != nil && csi.NodePublishSecretRef.Namespace == item.Namespace && csi.NodePublishSecretRef.Name == item.Name {
			return fmt.Errorf("CSI credential is still referenced by PersistentVolume %s", volume.Name)
		}
	}
	return nil
}
