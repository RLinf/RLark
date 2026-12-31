package kubernetes

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
)

func TestManagedClassRequiresMatchingTenantAndCredentials(t *testing.T) {
	const id = "sc-0123456789abcdef"
	const owner = "te-aaaaaaaaaaaaaaaa"
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))
	sc := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: id, Labels: map[string]string{tenant.IDLabel: owner}, Annotations: map[string]string{distribution.DeliveryMode.OwnershipPrefix + "definition-uid": "definition"}}, Parameters: map[string]string{common.CSINodePublishSecretName: id + "-secret", common.CSINodePublishSecretNamespace: "ns-" + owner}}
	local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sc).Build()
	pod := &corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{tenant.IDLabel: owner}}, Spec: corev1.PodSpec{Volumes: []corev1.Volume{{VolumeSource: corev1.VolumeSource{Ephemeral: &corev1.EphemeralVolumeSource{VolumeClaimTemplate: &corev1.PersistentVolumeClaimTemplate{Spec: corev1.PersistentVolumeClaimSpec{StorageClassName: ptr.To(id)}}}}}}}}
	require.NoError(t, validateStorageReferences(t.Context(), local, pod, "ns-"+owner))
	pod.Labels[tenant.IDLabel] = "te-bbbbbbbbbbbbbbbb"
	require.ErrorContains(t, validateStorageReferences(t.Context(), local, pod, "ns-te-bbbbbbbbbbbbbbbb"), "unavailable")
	pod.Labels[tenant.IDLabel] = owner
	require.ErrorContains(t, validateStorageReferences(t.Context(), local, pod, "rlark-system"), "unavailable")
}

func TestCSICredentialsReservedDuringDelivery(t *testing.T) {
	const name = "sc-0123456789abcdef-secret"
	for label, spec := range map[string]corev1.PodSpec{
		"secret":                {Volumes: []corev1.Volume{{VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: name}}}}},
		"projected":             {Volumes: []corev1.Volume{{VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{Sources: []corev1.VolumeProjection{{Secret: &corev1.SecretProjection{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}}}}}}},
		"inline CSI":            {Volumes: []corev1.Volume{{VolumeSource: corev1.VolumeSource{CSI: &corev1.CSIVolumeSource{NodePublishSecretRef: &corev1.LocalObjectReference{Name: name}}}}}},
		"ephemeral environment": {EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{EnvFrom: []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}}}}}},
	} {
		t.Run(label, func(t *testing.T) { require.Error(t, validateCredentialReferences(&spec, nil)) })
	}
}

func TestNamedClaimChecksEffectiveStorageClass(t *testing.T) {
	const id = "sc-0123456789abcdef"
	claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "ns-default", Annotations: map[string]string{corev1.BetaStorageClassAnnotation: id}}}
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))
	local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(claim).Build()
	template := &corev1.PodTemplateSpec{Spec: corev1.PodSpec{Volumes: []corev1.Volume{{VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}}}}}
	require.ErrorContains(t, validateStorageReferences(t.Context(), local, template, "ns-default"), "resolve managed workload StorageClass")
}
