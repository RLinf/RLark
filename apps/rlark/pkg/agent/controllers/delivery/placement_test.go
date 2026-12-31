package delivery

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/distribution"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	"github.com/stretchr/testify/require"
)

func deliveryLocal(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, storagev1.AddToScheme(scheme))
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			obj.SetUID(types.UID("uid-" + obj.GetName()))
			return c.Create(ctx, obj, opts...)
		},
	}).Build()
}

func TestRegistryDeliveryCreatesTenantNamespaceAndNormalizesLegacy(t *testing.T) {
	ctx := t.Context()
	local := deliveryLocal(t)
	d := tenantDelivery{local}
	for _, owner := range []string{"te-aaaaaaaaaaaaaaaa", "te-bbbbbbbbbbbbbbbb", tenant.DefaultID} {
		decl := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ir-0123456789abcdef-delivery", Labels: map[string]string{common.ImageRegistryDeliveryLabel: "true", tenant.IDLabel: owner}}}
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
		obj.SetName("ir-0123456789abcdef")
		obj.SetNamespace(apis.Namespace)
		obj.SetLabels(map[string]string{common.ImageRegistryCredentialLabel: "true"})
		def := distribution.Definition{Objects: []*unstructured.Unstructured{obj}}
		require.NoError(t, d.prepare(ctx, decl, def))
		want, err := tenant.WorkloadNamespace(owner)
		require.NoError(t, err)
		require.Equal(t, want, obj.GetNamespace())
		require.Equal(t, owner, tenant.IDOf(obj))
		var ns corev1.Namespace
		require.NoError(t, local.Get(ctx, client.ObjectKey{Name: want}, &ns))
		require.NoError(t, d.prepare(ctx, decl, def))
		obj.SetNamespace("foreign")
		require.ErrorContains(t, d.prepare(ctx, decl, def), "different tenant")
	}
}

func TestStorageDeliveryRequiresMaintenanceForInstalledLegacyClass(t *testing.T) {
	const id = "sc-0123456789abcdef"
	const owner = "te-aaaaaaaaaaaaaaaa"
	live := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: id}, Parameters: map[string]string{common.CSINodePublishSecretNamespace: metav1.NamespaceSystem}}
	local := deliveryLocal(t, live)
	d := tenantDelivery{local}
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(storagev1.SchemeGroupVersion.WithKind("StorageClass"))
	obj.SetName(id)
	require.NoError(t, unstructured.SetNestedStringMap(obj.Object, map[string]string{common.CSINodePublishSecretName: id + "-secret", common.CSINodePublishSecretNamespace: metav1.NamespaceSystem}, "parameters"))
	decl := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: id + "-delivery", Labels: map[string]string{common.StorageClassDeliveryLabel: "true", tenant.IDLabel: owner}}}
	secret := &unstructured.Unstructured{}
	secret.SetGroupVersionKind(corev1.SchemeGroupVersion.WithKind("Secret"))
	secret.SetName(id + "-secret")
	secret.SetNamespace(metav1.NamespaceSystem)
	def := distribution.Definition{Objects: []*unstructured.Unstructured{secret, obj}}
	require.ErrorContains(t, d.prepare(t.Context(), decl, def), "maintenance migration")
	require.NoError(t, local.Delete(t.Context(), live))
	require.NoError(t, d.prepare(t.Context(), decl, def))
	ns, _, err := unstructured.NestedString(obj.Object, "parameters", common.CSINodePublishSecretNamespace)
	require.NoError(t, err)
	require.Equal(t, "ns-"+owner, ns)
	require.Equal(t, ns, secret.GetNamespace())
}

func TestRetainedVolumesAndLegacyConsumersKeepCredentials(t *testing.T) {
	ref := corev1.SecretReference{Name: "sc-0123456789abcdef-secret", Namespace: "ns-default"}
	pv := &corev1.PersistentVolume{ObjectMeta: metav1.ObjectMeta{Name: "retained"}, Spec: corev1.PersistentVolumeSpec{PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain, PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{NodePublishSecretRef: &ref}}}}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "running", Namespace: apis.Namespace}, Spec: corev1.PodSpec{ImagePullSecrets: []corev1.LocalObjectReference{{Name: "ir-0123456789abcdef"}}}}
	local := deliveryLocal(t, pv, pod)
	d := tenantDelivery{local}
	decl := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{common.StorageClassDeliveryLabel: "true"}}}
	item := distribution.InventoryItem{Resource: "secrets", Name: ref.Name, Namespace: ref.Namespace}
	require.ErrorContains(t, d.checkStorageUse(t.Context(), decl, item), "PersistentVolume retained")
	require.NoError(t, local.Delete(t.Context(), pv))
	require.NoError(t, d.checkStorageUse(t.Context(), decl, item))
	item.Namespace = metav1.NamespaceSystem
	require.ErrorContains(t, d.checkStorageUse(t.Context(), decl, item), "operator verification")
	item.Namespace = apis.Namespace
	item.Name = pod.Spec.ImagePullSecrets[0].Name
	decl.Labels = map[string]string{common.ImageRegistryDeliveryLabel: "true"}
	require.ErrorContains(t, d.checkStorageUse(t.Context(), decl, item), "still referenced")
	require.NoError(t, local.Delete(t.Context(), pod))
	require.NoError(t, d.checkStorageUse(t.Context(), decl, item))
}
