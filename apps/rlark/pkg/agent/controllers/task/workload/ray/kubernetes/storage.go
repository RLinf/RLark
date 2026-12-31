package kubernetes

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	volumehelpers "k8s.io/component-helpers/storage/volume"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// Validate managed class references before a generated PVC can request a volume
// from a cluster-scoped StorageClass. Kubernetes scopes existing claims to the
// Pod's namespace, but a class name alone has no tenant boundary.
func validateStorageReferences(ctx context.Context, local client.Reader, template *corev1.PodTemplateSpec, namespace string) error {
	for _, volume := range template.Spec.Volumes {
		var claim corev1.PersistentVolumeClaim
		switch {
		case volume.Ephemeral != nil && volume.Ephemeral.VolumeClaimTemplate != nil:
			claim.ObjectMeta = volume.Ephemeral.VolumeClaimTemplate.ObjectMeta
			claim.Spec = volume.Ephemeral.VolumeClaimTemplate.Spec
		case volume.PersistentVolumeClaim != nil:
			key := client.ObjectKey{Namespace: namespace, Name: volume.PersistentVolumeClaim.ClaimName}
			if err := local.Get(ctx, key, &claim); err != nil {
				return fmt.Errorf("resolve workload volume claim: %w", err)
			}
		default:
			continue
		}
		className := volumehelpers.GetPersistentVolumeClaimClass(&claim)
		if !common.IsStorageClassID(className) {
			continue
		}
		var class storagev1.StorageClass
		if err := local.Get(ctx, client.ObjectKey{Name: className}, &class); err != nil {
			return fmt.Errorf("resolve managed workload StorageClass: %w", err)
		}
		if tenant.IDOf(&class) != tenant.IDOf(template) || class.DeletionTimestamp != nil ||
			class.Annotations[distribution.DeliveryMode.OwnershipPrefix+"definition-uid"] == "" ||
			class.Parameters[common.CSINodePublishSecretNamespace] != namespace ||
			class.Parameters[common.CSINodePublishSecretName] != class.Name+"-secret" {
			return fmt.Errorf("managed StorageClass is unavailable to this workload")
		}
	}
	return nil
}

func referencesReservedVolumeSecret(v *corev1.VolumeSource, reserved func(string) bool) bool {
	ref := func(r *corev1.LocalObjectReference) bool { return r != nil && reserved(r.Name) }
	switch {
	case v.Secret != nil:
		return reserved(v.Secret.SecretName)
	case v.CSI != nil:
		return ref(v.CSI.NodePublishSecretRef)
	case v.AzureFile != nil:
		return reserved(v.AzureFile.SecretName)
	case v.CephFS != nil:
		return ref(v.CephFS.SecretRef)
	case v.Cinder != nil:
		return ref(v.Cinder.SecretRef)
	case v.FlexVolume != nil:
		return ref(v.FlexVolume.SecretRef)
	case v.ISCSI != nil:
		return ref(v.ISCSI.SecretRef)
	case v.RBD != nil:
		return ref(v.RBD.SecretRef)
	case v.ScaleIO != nil:
		return ref(v.ScaleIO.SecretRef)
	case v.StorageOS != nil:
		return ref(v.StorageOS.SecretRef)
	}
	return false
}
