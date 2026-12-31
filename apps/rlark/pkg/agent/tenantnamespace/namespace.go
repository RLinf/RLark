// Package tenantnamespace manages workload namespace ownership on a Kubernetes data plane.
package tenantnamespace

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const ownerAnnotation = "rlark.io/tenant-namespace-owner-uid"

// Ensure creates the ownership record and namespace on first use. Its record
// lives in the platform namespace and is shared by Task and Delivery writers.
// A namespace cannot refer across scopes to that ConfigMap via ownerReferences.
func Ensure(ctx context.Context, c client.Client, tenantID string) (string, error) {
	return resolve(ctx, c, tenantID, true)
}

// Verify reads both objects without changing either one.
func Verify(ctx context.Context, c client.Client, tenantID string) (string, error) {
	return resolve(ctx, c, tenantID, false)
}

func resolve(ctx context.Context, c client.Client, tenantID string, create bool) (string, error) {
	name, err := tenant.WorkloadNamespace(tenantID)
	if err != nil {
		return "", err
	}
	record := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "tenant-placement-" + tenantID, Namespace: apis.Namespace}, Immutable: ptr.To(true), Data: map[string]string{"tenantID": tenantID, "namespace": name}}
	record, err = getOrCreate(ctx, c, record, &corev1.ConfigMap{}, create)
	if err != nil {
		return "", fmt.Errorf("resolve namespace ownership record: %w", err)
	}
	if record.UID == "" || record.DeletionTimestamp != nil || !ptr.Deref(record.Immutable, false) || record.Data["tenantID"] != tenantID || record.Data["namespace"] != name {
		return "", fmt.Errorf("namespace ownership record %s/%s conflicts with tenant %s", record.Namespace, record.Name, tenantID)
	}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{tenant.IDLabel: tenantID}, Annotations: map[string]string{ownerAnnotation: string(record.UID)}}}
	ns, err = getOrCreate(ctx, c, ns, &corev1.Namespace{}, create)
	if err != nil {
		return "", fmt.Errorf("resolve workload namespace: %w", err)
	}
	if ns.DeletionTimestamp != nil || ns.Status.Phase == corev1.NamespaceTerminating || ns.Labels[tenant.IDLabel] != tenantID || ns.Annotations[ownerAnnotation] != string(record.UID) {
		return "", fmt.Errorf("namespace %s has conflicting ownership or is terminating", name)
	}
	return name, nil
}

// Read into an empty object: decoding into the desired one can retain absent map keys.
func getOrCreate[T client.Object](ctx context.Context, c client.Client, desired, current T, create bool) (T, error) {
	key := client.ObjectKeyFromObject(desired)
	err := c.Get(ctx, key, current)
	if !create || !apierrors.IsNotFound(err) {
		return current, err
	}
	if err = c.Create(ctx, desired); !apierrors.IsAlreadyExists(err) {
		return desired, err
	}
	return current, c.Get(ctx, key, current)
}
