package tenantnamespace

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

func TestEnsureAndVerify(t *testing.T) {
	const id = "te-0123456789abcdef"
	ctx := t.Context()
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		obj.SetUID(types.UID("uid-" + obj.GetName()))
		return c.Create(ctx, obj, opts...)
	}}).Build()
	if _, err := Verify(ctx, c, id); !apierrors.IsNotFound(err) {
		t.Fatalf("verify before ensure: %v", err)
	}
	for range 2 {
		if got, err := Ensure(ctx, c, id); err != nil || got != "ns-"+id {
			t.Fatalf("ensure = %q, %v", got, err)
		}
	}
	if _, err := Verify(ctx, c, id); err != nil {
		t.Fatal(err)
	}
	var ns corev1.Namespace
	if err := c.Get(ctx, client.ObjectKey{Name: "ns-" + id}, &ns); err != nil {
		t.Fatal(err)
	}
	delete(ns.Annotations, ownerAnnotation)
	if err := c.Update(ctx, &ns); err != nil {
		t.Fatal(err)
	}
	if _, err := Ensure(ctx, c, id); err == nil {
		t.Fatal("adopted a namespace missing its ownership record UID")
	}
	if err := c.Delete(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: apis.Namespace, Name: "tenant-placement-" + id}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(ctx, c, id); !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
}
func TestEnsureRejectsConflictingRecord(t *testing.T) {
	record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: apis.Namespace, Name: "tenant-placement-default", UID: "irrelevant"}}
	c := fake.NewClientBuilder().WithObjects(record).Build()
	if _, err := Ensure(t.Context(), c, tenant.DefaultID); err == nil {
		t.Fatal("adopted existing unrelated ConfigMap")
	}
	if err := c.Get(t.Context(), client.ObjectKey{Name: tenant.DefaultNamespace}, &corev1.Namespace{}); !apierrors.IsNotFound(err) {
		t.Fatalf("unexpected namespace: %v", err)
	}
}

func TestEnsureRecoversConcurrentFirstDelivery(t *testing.T) {
	const id = "te-0123456789abcdef"
	// A second writer wins both creates after our reader observed NotFound.
	c := fake.NewClientBuilder().WithInterceptorFuncs(interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		winner := obj.DeepCopyObject().(client.Object)
		winner.SetUID(types.UID("winner-" + winner.GetName()))
		if err := c.Create(ctx, winner, opts...); err != nil {
			return err
		}
		return apierrors.NewAlreadyExists(schema.GroupResource{Resource: "placement"}, obj.GetName())
	}}).Build()
	if got, err := Ensure(t.Context(), c, id); err != nil || got != "ns-"+id {
		t.Fatalf("concurrent create: %q, %v", got, err)
	}
	if _, err := Verify(t.Context(), c, id); err != nil {
		t.Fatal(err)
	}
}
