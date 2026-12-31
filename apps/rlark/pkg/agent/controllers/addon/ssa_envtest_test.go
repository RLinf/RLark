package addon

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	rlarkenvtest "github.com/rlinf/rlark/apps/rlark/pkg/testutil/envtest"
)

func TestAddonSSAEnvtest(t *testing.T) {
	config := rlarkenvtest.Start(t)
	local, err := client.New(config, client.Options{Scheme: rlarkenvtest.Scheme(t)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := local.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "rlark-system"}}); err != nil {
		t.Fatal(err)
	}
	r := &pullReconciler{c: &Controller{Controller: base.Controller{LocalKubeClient: local}}}
	addon := &rlarkv1alpha1.Addon{ObjectMeta: metav1.ObjectMeta{Name: "a", UID: "uid"}}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "config", "namespace": "rlark-system"},
		"data":     map[string]any{"keep": "one", "removed": "two"},
	}}
	injectLabels(obj, "a", "uid")
	if err := r.applyObject(ctx, obj, addon); err != nil {
		t.Fatal(err)
	}
	runtimeFields := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "ConfigMap",
		"metadata": map[string]any{"name": "config", "namespace": "rlark-system"},
		"data":     map[string]any{"runtime": "retained"},
	}}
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
	if observed.Data["keep"] != "updated" || observed.Data["runtime"] != "retained" {
		t.Fatal("unowned fields lost or desired fields not updated", observed.Data)
	}
	if _, exists := observed.Data["removed"]; exists {
		t.Fatal("removed chart field retained")
	}
	version := observed.ResourceVersion
	if err := r.applyObject(ctx, obj, addon); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(obj), &observed); err != nil {
		t.Fatal(err)
	}
	if observed.ResourceVersion != version {
		t.Fatal("unchanged apply advanced the API resource version")
	}
	obj.Object["data"] = map[string]any{"keep": "updated", "runtime": "overwritten"}
	if err := r.applyObject(ctx, obj, addon); !apierrors.IsConflict(err) {
		t.Fatalf("expected SSA conflict: %v", err)
	}

	service := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1", "kind": "Service",
		"metadata": map[string]any{"name": "service", "namespace": "rlark-system"},
		"spec": map[string]any{
			"selector": map[string]any{"app": "one"},
			"ports":    []any{map[string]any{"port": int64(9443)}},
		},
	}}
	injectLabels(service, "a", "uid")
	if err := r.applyObject(ctx, service, addon); err != nil {
		t.Fatal(err)
	}
	var allocated corev1.Service
	if err := local.Get(ctx, client.ObjectKeyFromObject(service), &allocated); err != nil {
		t.Fatal(err)
	}
	ip := allocated.Spec.ClusterIP
	if ip == "" {
		t.Fatal("API server did not allocate ClusterIP")
	}
	service.Object["spec"].(map[string]any)["selector"] = map[string]any{"app": "two"}
	if err := r.applyObject(ctx, service, addon); err != nil {
		t.Fatal(err)
	}
	if err := local.Get(ctx, client.ObjectKeyFromObject(service), &allocated); err != nil {
		t.Fatal(err)
	}
	if allocated.Spec.ClusterIP != ip || allocated.Spec.Selector["app"] != "two" {
		t.Fatal("allocation lost or desired selector ignored", allocated.Spec)
	}
}
