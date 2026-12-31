package addon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
)

func TestEmbodiedAddonUpgradeDisableAndCleanup(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "cluster", UID: "uid", Finalizers: []string{AddonFinalizer}}, Spec: rlarkv1alpha1.AddonSpec{AddonName: "embodied-runtime-device-plugin", Values: map[string]string{"hostMacvlans": "- name: device0\n  host_nic: eno1\n  ip: 172.16.0.0/24"}}}
	mgmt := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithStatusSubresource(addon).WithObjects(addon).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithStatusSubresource(&appsv1.DaemonSet{}).WithReturnManagedFields().Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{ManagementClient: mgmt, LocalKubeClient: local, AgentType: "Kubernetes"}}}
	req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(addon)}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	var observed rlarkv1alpha1.Addon
	if err := mgmt.Get(ctx, req.NamespacedName, &observed); err != nil {
		t.Fatal(err)
	}
	if observed.Status.Phase == rlarkv1alpha1.AddonPhaseFailed {
		t.Fatal(observed.Status.Message)
	}
	key := types.NamespacedName{Name: "embodied-runtime-device-plugin-webhook"}
	var wh admissionregistrationv1.MutatingWebhookConfiguration
	if err := local.Get(ctx, key, &wh); !apierrors.IsNotFound(err) {
		t.Fatalf("chart defaults must not enable webhook: %v", err)
	}
	configKey := types.NamespacedName{Name: "embodied-runtime-device-plugin-config", Namespace: "rlark-system"}
	var config corev1.ConfigMap
	if err := local.Get(ctx, configKey, &config); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(config.Data["device-plugin.yaml"], "device_count: 1") {
		t.Fatal("chart defaults not applied")
	}
	observed.Spec.Values["deviceCount"] = "2"
	if err := mgmt.Update(ctx, &observed); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, configKey, &config); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(config.Data["device-plugin.yaml"], "device_count: 2") {
		t.Fatal("parameter override lost on upgrade")
	}
	foreign := &admissionregistrationv1.MutatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "foreign", Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "other-uid"}}}
	if err := local.Create(ctx, foreign); err != nil {
		t.Fatal(err)
	}
	if err := mgmt.Get(ctx, req.NamespacedName, &observed); err != nil {
		t.Fatal(err)
	}
	// A resource from a previously enabled chart must still be pruned by inventory.
	owned := &admissionregistrationv1.MutatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: key.Name, Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}}}
	if err := local.Create(ctx, owned); err != nil {
		t.Fatal(err)
	}
	var kinds []schema.GroupVersionKind
	if err := json.Unmarshal([]byte(observed.Annotations[AddonResourceKindsAnnotation]), &kinds); err != nil {
		t.Fatal(err)
	}
	kinds = append(kinds, admissionregistrationv1.SchemeGroupVersion.WithKind("MutatingWebhookConfiguration"))
	encoded, err := json.Marshal(kinds)
	if err != nil {
		t.Fatal(err)
	}
	observed.Annotations[AddonResourceKindsAnnotation] = string(encoded)
	delete(observed.Spec.Values, "hostMacvlans")
	if err := mgmt.Update(ctx, &observed); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, key, &wh); client.IgnoreNotFound(err) != nil || err == nil {
		t.Fatalf("obsolete webhook still present: %v", err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(foreign), foreign); err != nil {
		t.Fatal("deleted foreign incarnation")
	}
	if err := r.cleanupAddon(ctx, &observed); err != nil {
		t.Fatal(err)
	}
	var ds appsv1.DaemonSetList
	if err := local.List(ctx, &ds); err != nil || len(ds.Items) != 0 {
		t.Fatalf("cleanup: %v, %d daemonsets", err, len(ds.Items))
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(foreign), foreign); err != nil {
		t.Fatal("cleanup deleted foreign incarnation")
	}
}

func TestAddonSSAPreservesWebhookCABundle(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithReturnManagedFields().Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	desired := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "admissionregistration.k8s.io/v1", "kind": "MutatingWebhookConfiguration",
		"metadata": map[string]any{"name": "webhook"},
		"webhooks": []any{map[string]any{"name": "device.example.com", "clientConfig": map[string]any{"service": map[string]any{"name": "webhook", "namespace": "rlark-system"}}}},
	}}
	injectLabels(desired, "a", "uid")
	if err := r.applyObject(ctx, desired, addon); err != nil {
		t.Fatal(err)
	}
	var wh admissionregistrationv1.MutatingWebhookConfiguration
	key := types.NamespacedName{Name: "webhook"}
	if err := local.Get(ctx, key, &wh); err != nil {
		t.Fatal(err)
	}
	wh.Webhooks[0].ClientConfig.CABundle = []byte("persistent-ca")
	if err := local.Update(ctx, &wh); err != nil {
		t.Fatal(err)
	}
	if err := r.applyObject(ctx, desired, addon); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, key, &wh); err != nil {
		t.Fatal(err)
	}
	if string(wh.Webhooks[0].ClientConfig.CABundle) != "persistent-ca" {
		t.Fatal("CA bundle lost on upgrade")
	}
}

func TestAddonSSAAndOwnership(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid", ResourceVersion: "1"}, Spec: rlarkv1alpha1.AddonSpec{AddonName: "arbitrary-addon"}}
	old := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "config", Namespace: "rlark-system", Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}, Annotations: map[string]string{AddonResourceVersionAnnotation: "1"}}, Data: map[string]string{"config": "old"}}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithReturnManagedFields().Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	desired := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "config", "namespace": "rlark-system"}, "data": map[string]any{"config": "old"}}}
	injectLabels(desired, "a", "uid")
	desired.SetAnnotations(map[string]string{AddonResourceVersionAnnotation: "1"})
	// New resources acquire apply ownership before the first update.
	if err := r.applyObject(ctx, desired, addon); err != nil {
		t.Fatal(err)
	}
	desired.Object["data"] = map[string]any{"config": "new"}
	if err := r.applyObject(ctx, desired, addon); err != nil {
		t.Fatal(err)
	}
	var observed corev1.ConfigMap
	if err := local.Get(ctx, client.ObjectKeyFromObject(old), &observed); err != nil {
		t.Fatal(err)
	}
	if observed.Data["config"] != "new" {
		t.Fatal("unchanged management version suppressed chart upgrade")
	}
	if err := r.applyObject(ctx, desired, addon); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(old), &observed); err != nil {
		t.Fatal(err)
	}
	if observed.Data["config"] != "new" || observed.Annotations[AddonResourceVersionAnnotation] != "1" {
		t.Fatal("repeated apply changed desired fields")
	}
	observed.Labels[addons.LabelAddonUID] = "other-uid"
	if err := local.Update(ctx, &observed); err != nil {
		t.Fatal(err)
	}
	if err := r.applyObject(ctx, desired, addon); err == nil {
		t.Fatal("adopted foreign resource")
	}
}

func TestAddonSSAHandlesDriftWithUnchangedAnnotations(t *testing.T) {
	for _, manager := range []string{AddonFieldManager, "other-manager"} {
		t.Run(manager, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			if err := clientgoscheme.AddToScheme(scheme); err != nil {
				t.Fatal(err)
			}
			local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithReturnManagedFields().Build()
			r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
			addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid", ResourceVersion: "1"}}
			obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "config", "namespace": "rlark-system"}, "data": map[string]any{"config": "desired"}}}
			injectLabels(obj, "a", "uid")
			// Existing installations may retain the old hash annotation.
			obj.SetAnnotations(map[string]string{AddonResourceVersionAnnotation: "1", "rlark.io/addon-manifest-hash": "same"})
			if err := r.applyObject(ctx, obj, addon); err != nil {
				t.Fatal(err)
			}
			var observed corev1.ConfigMap
			if err := local.Get(ctx, client.ObjectKeyFromObject(obj), &observed); err != nil {
				t.Fatal(err)
			}
			observed.Data["config"] = "drifted"
			if err := local.Update(ctx, &observed, client.FieldOwner(manager)); err != nil {
				t.Fatal(err)
			}
			err := r.applyObject(ctx, obj, addon)
			if manager == AddonFieldManager {
				if err != nil {
					t.Fatal(err)
				}
			} else if !apierrors.IsConflict(err) {
				t.Fatalf("external drift must report an ownership conflict: %v", err)
			}
			if err := local.Get(ctx, client.ObjectKeyFromObject(obj), &observed); err != nil {
				t.Fatal(err)
			}
			want := "desired"
			if manager != AddonFieldManager {
				want = "drifted"
			}
			if observed.Data["config"] != want {
				t.Fatalf("config=%q, want %q", observed.Data["config"], want)
			}
		})
	}
}

func TestAddonCleanupRemovesOwnedWebhook(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	owned := &admissionregistrationv1.MutatingWebhookConfiguration{ObjectMeta: metav1.ObjectMeta{Name: "owned", Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}}}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithObjects(owned).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	addon.Annotations = map[string]string{AddonResourceKindsAnnotation: `[{"group":"admissionregistration.k8s.io","version":"v1","kind":"MutatingWebhookConfiguration"}]`}
	if err := r.cleanupAddon(context.Background(), addon); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(context.Background(), client.ObjectKeyFromObject(owned), owned); err == nil || client.IgnoreNotFound(err) != nil {
		t.Fatalf("webhook not deleted: %v", err)
	}
}

func TestAddonPrunesOnlyRemovedOwnedYAML(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	owned := map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}
	keep := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "keep", Namespace: "rlark-system", Labels: owned}}
	removed := &corev1.Service{ObjectMeta: metav1.ObjectMeta{Name: "removed", Namespace: "rlark-system", Labels: owned}}
	foreign := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "foreign", Namespace: "rlark-system", Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "other"}}}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithObjects(keep, removed, foreign).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}, Spec: rlarkv1alpha1.AddonSpec{AddonName: "arbitrary-addon"}}
	addon.Annotations = map[string]string{AddonResourceKindsAnnotation: `[{"version":"v1","kind":"ConfigMap"},{"version":"v1","kind":"Service"},{"version":"v1","kind":"Secret"}]`}
	desired := map[string]bool{"/ConfigMap/rlark-system/keep": true}
	for i := 0; i < 2; i++ {
		if err := r.pruneResources(ctx, addon, desired); err != nil {
			t.Fatal(err)
		}
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(keep), keep); err != nil {
		t.Fatal("deleted desired YAML")
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(foreign), foreign); err != nil {
		t.Fatal("deleted other incarnation")
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(removed), removed); err == nil || client.IgnoreNotFound(err) != nil {
		t.Fatalf("obsolete YAML not removed: %v", err)
	}
}

func TestGoTemplateAddonReconcileAndCleanup(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "storage", Namespace: "cluster", UID: "storage-uid", Finalizers: []string{AddonFinalizer}}, Spec: rlarkv1alpha1.AddonSpec{AddonName: "csi-driver-rclone"}}
	mgmt := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithStatusSubresource(addon).WithObjects(addon).Build()
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithReturnManagedFields().Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{ManagementClient: mgmt, LocalKubeClient: local, AgentType: "Kubernetes"}}}
	req := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(addon)}
	for i := 0; i < 2; i++ {
		if _, err := r.Reconcile(ctx, req); err != nil {
			t.Fatal(err)
		}
		if err := mgmt.Get(ctx, req.NamespacedName, addon); err != nil {
			t.Fatal(err)
		}
		if addon.Status.Phase == rlarkv1alpha1.AddonPhaseFailed {
			t.Fatal(addon.Status.Message)
		}
	}
	var deployment appsv1.DeploymentList
	if err := local.List(ctx, &deployment, client.MatchingLabels{addons.LabelAddonUID: "storage-uid"}); err != nil || len(deployment.Items) != 1 {
		t.Fatalf("desired deployment pruned: %v", err)
	}
	if err := mgmt.Delete(ctx, addon); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := mgmt.Get(ctx, req.NamespacedName, addon); err == nil || client.IgnoreNotFound(err) != nil {
		t.Fatalf("cleanup finalizer not removed: %v", err)
	}
	if err := local.List(ctx, &deployment); err != nil || len(deployment.Items) != 0 {
		t.Fatalf("cleanup incomplete: %v", err)
	}
}

func TestAddonCleanupWaitsForResourceFinalizers(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	resource := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "waiting", Namespace: "rlark-system", Finalizers: []string{"example.com/cleanup"}, Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}}}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithObjects(resource).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	addon.Annotations = map[string]string{AddonResourceKindsAnnotation: `[{"version":"v1","kind":"ConfigMap"}]`}
	if err := r.cleanupAddon(ctx, addon); err == nil {
		t.Fatal("cleanup finished before owned resource deletion")
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(resource), resource); err != nil {
		t.Fatal(err)
	}
	if resource.DeletionTimestamp == nil {
		t.Fatal("deletion not requested")
	}
	resource.Finalizers = nil
	if err := local.Update(ctx, resource); err != nil {
		t.Fatal(err)
	}
	if err := r.cleanupAddon(ctx, addon); err != nil {
		t.Fatal(err)
	}
}

func TestAddonSSADeletesOnlyOwnedFields(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithReturnManagedFields().Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "config", "namespace": "rlark-system"}, "data": map[string]any{"keep": "one", "removed": "two"}}}
	injectLabels(obj, "a", "uid")
	if err := r.applyObject(ctx, obj, addon); err != nil {
		t.Fatal(err)
	}
	runtimeFields := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "config", "namespace": "rlark-system", "annotations": map[string]any{"example.com/runtime": "retained"}}, "data": map[string]any{"runtime": "retained"}}}
	if err := local.Apply(ctx, client.ApplyConfigurationFromUnstructured(runtimeFields), client.FieldOwner("runtime")); err != nil {
		t.Fatal(err)
	}
	obj.Object["data"] = map[string]any{"keep": "updated"}
	if err := r.applyObject(ctx, obj, addon); err != nil {
		t.Fatal(err)
	}
	var observed corev1.ConfigMap
	if err := local.Get(ctx, client.ObjectKeyFromObject(obj), &observed); err != nil {
		t.Fatal(err)
	}
	if observed.Data["keep"] != "updated" || observed.Data["runtime"] != "retained" || observed.Annotations["example.com/runtime"] != "retained" {
		t.Fatal("unowned fields lost", observed)
	}
	if _, exists := observed.Data["removed"]; exists {
		t.Fatal("removed chart field retained")
	}
	obj.Object["data"] = map[string]any{"keep": "updated", "runtime": "overwritten"}
	if err := r.applyObject(ctx, obj, addon); !apierrors.IsConflict(err) {
		t.Fatalf("expected SSA conflict, got %v", err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(obj), &observed); err != nil {
		t.Fatal(err)
	}
	if observed.Data["runtime"] != "retained" {
		t.Fatal("forced another manager's field")
	}
}

func TestAddonSSAPreservesServiceAllocation(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithReturnManagedFields().Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Service", "metadata": map[string]any{"name": "webhook", "namespace": "rlark-system"}, "spec": map[string]any{"selector": map[string]any{"app": "one"}, "ports": []any{map[string]any{"port": int64(9443)}}}}}
	injectLabels(obj, "a", "uid")
	if err := r.applyObject(ctx, obj, addon); err != nil {
		t.Fatal(err)
	}
	var service corev1.Service
	if err := local.Get(ctx, client.ObjectKeyFromObject(obj), &service); err != nil {
		t.Fatal(err)
	}
	service.Spec.ClusterIP = "10.0.0.10"
	service.Spec.ClusterIPs = []string{"10.0.0.10"}
	if err := local.Update(ctx, &service, client.FieldOwner("kube-apiserver")); err != nil {
		t.Fatal(err)
	}
	obj.Object["spec"].(map[string]any)["selector"] = map[string]any{"app": "two"}
	if err := r.applyObject(ctx, obj, addon); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(obj), &service); err != nil {
		t.Fatal(err)
	}
	if service.Spec.ClusterIP != "10.0.0.10" || service.Spec.Selector["app"] != "two" {
		t.Fatal("allocation lost or chart change ignored", service.Spec)
	}
}

func TestAddonSSARejectsConflictingLegacyUpdate(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	old := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "config", Namespace: "rlark-system", Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}}, Data: map[string]string{"config": "legacy"}}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithObjects(old).WithReturnManagedFields().Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "config", "namespace": "rlark-system"}, "data": map[string]any{"config": "changed"}}}
	injectLabels(obj, "a", "uid")
	if err := r.applyObject(ctx, obj, addon); !apierrors.IsConflict(err) {
		t.Fatalf("legacy ownership was forced: %v", err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(old), old); err != nil {
		t.Fatal(err)
	}
	if old.Data["config"] != "legacy" {
		t.Fatal("legacy value overwritten")
	}
}

func TestAddonCreateDoesNotAdoptConcurrentInstallation(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			foreign := obj.DeepCopyObject().(client.Object)
			foreign.SetLabels(map[string]string{addons.LabelAddonName: "other", addons.LabelAddonUID: "other"})
			if err := c.Create(ctx, foreign); err != nil {
				return err
			}
			return c.Create(ctx, obj, opts...)
		},
		Apply: func(context.Context, client.WithWatch, runtime.ApplyConfiguration, ...client.ApplyOption) error {
			return fmt.Errorf("must not apply after failed create")
		},
	}).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "config", "namespace": "rlark-system"}}}
	injectLabels(obj, "a", "uid")
	if err := r.applyObject(ctx, obj, addon); !apierrors.IsAlreadyExists(err) || strings.Contains(err.Error(), "must not apply") {
		t.Fatalf("concurrent installation not fenced: %v", err)
	}
}

func TestAddonSSAUpdateHasVersionFenceAndNoForce(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	old := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "config", Namespace: "rlark-system", Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}}, Data: map[string]string{"config": "old"}}
	calls := 0
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(addonTestRESTMapper(scheme)).WithObjects(old).WithReturnManagedFields().WithInterceptorFuncs(interceptor.Funcs{
		Apply: func(ctx context.Context, c client.WithWatch, obj runtime.ApplyConfiguration, opts ...client.ApplyOption) error {
			calls++
			options := &client.ApplyOptions{}
			options.ApplyOptions(opts)
			if options.FieldManager != AddonFieldManager || (options.Force != nil && *options.Force) {
				t.Fatal("unexpected manager or force")
			}
			data, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			var applied unstructured.Unstructured
			if err := json.Unmarshal(data, &applied); err != nil {
				t.Fatal(err)
			}
			if applied.GetResourceVersion() == "" {
				t.Fatal("update has no resource-version precondition")
			}
			if _, exists := applied.Object["status"]; exists {
				t.Fatal("live fields copied to apply request")
			}
			return c.Apply(ctx, obj, opts...)
		},
	}).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	obj := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "config", "namespace": "rlark-system"}, "data": map[string]any{"config": "old"}}}
	injectLabels(obj, "a", "uid")
	if err := r.applyObject(ctx, obj, addon); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("apply calls: %d", calls)
	}
	if obj.GetResourceVersion() != "" {
		t.Fatal("live resource version leaked into desired YAML")
	}
}

func addonTestRESTMapper(scheme *runtime.Scheme) *meta.DefaultRESTMapper {
	mapper := meta.NewDefaultRESTMapper(nil)
	for gvk := range scheme.AllKnownTypes() {
		scope := meta.RESTScopeNamespace
		switch gvk.Kind {
		case "Namespace", "Node", "PersistentVolume", "ClusterRole", "ClusterRoleBinding", "CSIDriver", "StorageClass", "MutatingWebhookConfiguration", "ValidatingWebhookConfiguration":
			scope = meta.RESTScopeRoot
		}
		mapper.Add(gvk, scope)
	}
	return mapper
}

func TestAddonInventoryRecordsNewKindsAndPrunesAfterRestart(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rlarkv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	gvk := schema.GroupVersion{Group: "example.com", Version: "v1"}.WithKind("Widget")
	scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gvk.GroupVersion().WithKind("WidgetList"), &unstructured.UnstructuredList{})
	mapper := addonTestRESTMapper(scheme)
	mapper.Add(gvk, meta.RESTScopeRoot)
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "cluster", UID: "uid"}}
	mgmt := fake.NewClientBuilder().WithScheme(scheme).WithObjects(addon).Build()
	removed := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "example.com/v1", "kind": "Widget", "metadata": map[string]any{"name": "removed", "labels": map[string]any{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}}}}
	keep := removed.DeepCopy()
	keep.SetName("keep")
	foreign := removed.DeepCopy()
	foreign.SetName("foreign")
	foreign.SetLabels(map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "other"})
	local := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithObjects(removed, keep, foreign).Build()
	r := &pullReconciler{c: &Controller{Controller: base.Controller{ManagementClient: mgmt, LocalKubeClient: local}}}
	if err := r.defaultNamespace(keep); err != nil || keep.GetNamespace() != "" {
		t.Fatalf("cluster-scoped new Kind got namespace: %v", err)
	}
	if err := r.recordResourceKinds(ctx, addon, []*unstructured.Unstructured{keep}); err != nil {
		t.Fatal(err)
	}
	version := addon.ResourceVersion
	if err := r.recordResourceKinds(ctx, addon, []*unstructured.Unstructured{keep}); err != nil || addon.ResourceVersion != version {
		t.Fatalf("unchanged inventory caused write: %v", err)
	}
	var recovered rlarkv1alpha1.Addon
	if err := mgmt.Get(ctx, client.ObjectKeyFromObject(addon), &recovered); err != nil {
		t.Fatal(err)
	}
	r = &pullReconciler{c: &Controller{Controller: base.Controller{ManagementClient: mgmt, LocalKubeClient: local}}}
	if err := r.pruneResources(ctx, &recovered, map[string]bool{resourceKey(keep): true}); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(removed), removed); !apierrors.IsNotFound(err) {
		t.Fatalf("obsolete new Kind not pruned: %v", err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(keep), keep); err != nil {
		t.Fatal("desired new Kind deleted")
	}
	if err := r.cleanupAddon(ctx, &recovered); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(keep), keep); !apierrors.IsNotFound(err) {
		t.Fatalf("uninstall did not delete new Kind: %v", err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(foreign), foreign); err != nil {
		t.Fatal("other incarnation deleted")
	}
}

func TestAddonWithoutInventorySkipsDeletion(t *testing.T) {
	for _, annotations := range []map[string]string{nil, {AddonResourceKindsAnnotation: ""}, {AddonResourceKindsAnnotation: "[]"}} {
		ctx := context.Background()
		scheme := runtime.NewScheme()
		if err := clientgoscheme.AddToScheme(scheme); err != nil {
			t.Fatal(err)
		}
		owned := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "keep", Namespace: "rlark-system", Labels: map[string]string{addons.LabelAddonName: "a", addons.LabelAddonUID: "uid"}}}
		local := fake.NewClientBuilder().WithScheme(scheme).WithObjects(owned).WithInterceptorFuncs(interceptor.Funcs{
			List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
				t.Fatal("missing inventory must not list deletion candidates")
				return nil
			},
			Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
				t.Fatal("missing inventory must not delete resources")
				return nil
			},
		}).Build()
		r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
		addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid", Annotations: annotations}}
		if err := r.pruneResources(ctx, addon, map[string]bool{}); err != nil {
			t.Fatal(err)
		}
		if err := r.cleanupAddon(ctx, addon); err != nil {
			t.Fatal(err)
		}
		if err := local.Get(ctx, client.ObjectKeyFromObject(owned), owned); err != nil {
			t.Fatal("resource was removed without inventory")
		}
	}
}

func TestResourceKeyIgnoresVersion(t *testing.T) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"})
	obj.SetNamespace("rlark-system")
	obj.SetName("keep")
	key := resourceKey(obj)
	for _, tc := range []struct {
		name string
		gvk  schema.GroupVersionKind
		ns   string
		obj  string
		same bool
	}{
		{"version", schema.GroupVersionKind{Group: "example.com", Version: "v1beta1", Kind: "Widget"}, "rlark-system", "keep", true},
		{"group", schema.GroupVersionKind{Group: "other.com", Version: "v1", Kind: "Widget"}, "rlark-system", "keep", false},
		{"kind", schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Other"}, "rlark-system", "keep", false},
		{"namespace", obj.GroupVersionKind(), "other", "keep", false},
		{"name", obj.GroupVersionKind(), "rlark-system", "removed", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := obj.DeepCopy()
			item.SetGroupVersionKind(tc.gvk)
			item.SetNamespace(tc.ns)
			item.SetName(tc.obj)
			if same := resourceKey(item) == key; same != tc.same {
				t.Fatalf("same resource key = %v, want %v", same, tc.same)
			}
		})
	}
}

func TestAddonPrunePreservesDesiredResourceAcrossVersions(t *testing.T) {
	old := schema.GroupVersionKind{Group: "example.com", Version: "v1beta1", Kind: "Widget"}
	current := schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"}
	keep := &unstructured.Unstructured{}
	keep.SetGroupVersionKind(current)
	keep.SetNamespace("rlark-system")
	keep.SetName("keep")
	keep.SetUID("same-uid")
	keep.SetResourceVersion("10")
	removed := keep.DeepCopy()
	removed.SetName("removed")
	removed.SetUID("removed-uid")
	deleted := false
	listed := 0
	local := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{
		List: func(_ context.Context, _ client.WithWatch, list client.ObjectList, _ ...client.ListOption) error {
			listed++
			u := list.(*unstructured.UnstructuredList)
			u.Items = []unstructured.Unstructured{*keep.DeepCopy()}
			if !deleted {
				u.Items = append(u.Items, *removed.DeepCopy())
			}
			for i := range u.Items {
				u.Items[i].SetGroupVersionKind(u.GroupVersionKind().GroupVersion().WithKind("Widget"))
			}
			return nil
		},
		Delete: func(_ context.Context, _ client.WithWatch, item client.Object, _ ...client.DeleteOption) error {
			if item.GetUID() == keep.GetUID() {
				t.Fatal("desired resource deleted through historical API version")
			}
			deleted = true
			return nil
		},
	}).Build()
	kinds, err := json.Marshal([]schema.GroupVersionKind{old, current})
	if err != nil {
		t.Fatal(err)
	}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid", Annotations: map[string]string{AddonResourceKindsAnnotation: string(kinds)}}}
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	if err := r.pruneResources(context.Background(), addon, map[string]bool{resourceKey(keep): true}); err != nil {
		t.Fatal(err)
	}
	if !deleted || listed != 2 {
		t.Fatalf("obsolete resource deleted = %v, versions listed = %d", deleted, listed)
	}
}
