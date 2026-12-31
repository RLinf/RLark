package task

import (
	"context"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/execution/host"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	kubernetesworkload "github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/workload/ray/kubernetes"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// TestWorkloadIdentityInheritsTenantLabel covers the other half of the same
// link: the Pod template derived from a Task is stamped with the tenant label,
// so Pods inherit the same identity and the gateway can authorize them.
func TestWorkloadIdentityInheritsTenantLabel(t *testing.T) {
	for _, tc := range []struct {
		name   string
		labels map[string]string
		want   string
	}{
		{name: "labelled task", labels: map[string]string{tenant.IDLabel: "team-a"}, want: "team-a"},
		{name: "legacy task without a tenant label", want: tenant.DefaultID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			task := &rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Labels: tc.labels}}
			template := &corev1.PodTemplateSpec{}
			kubernetesworkload.ApplyWorkloadIdentity(template, task)
			if got := template.Labels[tenant.IDLabel]; got != tc.want {
				t.Fatalf("Pod template %s label = %q, want %q", tenant.IDLabel, got, tc.want)
			}
		})
	}
}

// Seed real API-server namespace ownership evidence for controller tests whose
// fake clients do not assign a UID to created objects.
func testPlacementObjects(id string) []client.Object {
	namespace, err := tenant.WorkloadNamespace(id)
	if err != nil {
		panic(err)
	}
	uid := types.UID("placement-" + id)
	return []client.Object{
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "tenant-placement-" + id, Namespace: apis.Namespace, UID: uid}, Immutable: ptr.To(true), Data: map[string]string{"tenantID": id, "namespace": namespace}},
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace, Labels: map[string]string{tenant.IDLabel: id}, Annotations: map[string]string{"rlark.io/tenant-namespace-owner-uid": string(uid)}}},
	}
}

func TestTenantTaskPlacementAndCleanup(t *testing.T) {
	ctx := context.Background()
	const tenantA = "te-aaaaaaaaaaaaaaaa"
	const tenantB = "te-bbbbbbbbbbbbbbbb"
	task := claimedExecutionTask(rlarkv1alpha1.TaskPhasePending)
	tenant.SetIdentity(task, tenantA, "", "")
	// Template metadata is user input and cannot select the execution namespace.
	tenant.SetIdentity(task.Spec.Workload.Template, tenantB, "", "")
	task.Spec.Workload.Template.Spec.Containers = []corev1.Container{{Name: "main", Image: "example:v1"}}
	scheme := executionScheme(t)
	other := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: task.Name, Namespace: "ns-" + tenantB, UID: "other"}}
	local := executionFakeBuilder(scheme).WithObjects(testPlacementObjects(tenantA)...).WithObjects(testPlacementObjects(tenantB)...).WithObjects(other).Build()
	management := executionFakeBuilder(scheme).WithStatusSubresource(task).WithObjects(task).Build()
	e, err := newTestKubernetesExecutionCoordinator(local, "rlark:test")
	require.NoError(t, err)
	c := newHostedTestController(t, base.Controller{ManagementNamespace: "cluster", AgentType: "Kubernetes", ManagementClient: management, LocalKubeClient: local}, e)
	key := client.ObjectKeyFromObject(task)
	for range 4 {
		result, err := c.host.Reconcile(ctx, key)
		require.NoError(t, err)
		if result.Outcome == host.OutcomeBlocked {
			var saved rlarkv1alpha1.Task
			require.NoError(t, management.Get(ctx, key, &saved))
			t.Fatalf("blocked: %s %v", result.Reason, saved.Status.Conditions)
		}
	}
	ownKey := client.ObjectKey{Namespace: "ns-" + tenantA, Name: task.Name}
	var root appsv1.Deployment
	require.NoError(t, local.Get(ctx, ownKey, &root))
	require.Equal(t, tenantA, root.Spec.Template.Labels[tenant.IDLabel])
	scope := KubernetesObservationScope{RuntimeID: "kubernetes", ManagementNamespace: task.Namespace, TenantNamespaces: true}
	valid, err := scope.verifyTaskPlacement(ctx, local, task, root.Namespace)
	require.NoError(t, err)
	require.True(t, valid)
	valid, err = scope.verifyTaskPlacement(ctx, local, task, other.Namespace)
	require.NoError(t, err)
	require.False(t, valid)
	require.NoError(t, management.Get(ctx, key, task))
	task.Spec.Suspended = true
	require.NoError(t, management.Update(ctx, task))
	for range 5 {
		_, err = c.host.Reconcile(ctx, key)
		require.NoError(t, err)
	}
	require.True(t, apierrors.IsNotFound(local.Get(ctx, ownKey, &root)))
	require.NoError(t, local.Get(ctx, client.ObjectKeyFromObject(other), &root))
	require.Equal(t, other.UID, root.UID)
}

func TestLegacyRootBlocksNewExecutionAndClaimRelease(t *testing.T) {
	ctx := context.Background()
	task := claimedExecutionTask(rlarkv1alpha1.TaskPhasePending)
	legacy := &appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Namespace: apis.Namespace, Name: task.Name, UID: "running", Annotations: map[string]string{ManagementTaskUIDAnnotation: string(task.UID)}}}
	scheme := executionScheme(t)
	local := executionFakeBuilder(scheme).WithObjects(legacy).Build()
	management := executionFakeBuilder(scheme).WithStatusSubresource(task).WithObjects(task).Build()
	e, err := newTestKubernetesExecutionCoordinator(local, "rlark:test")
	require.NoError(t, err)
	c := newHostedTestController(t, base.Controller{ManagementNamespace: "cluster", AgentType: "Kubernetes", ManagementClient: management, LocalKubeClient: local}, e)
	key := client.ObjectKeyFromObject(task)
	result, err := c.host.Reconcile(ctx, key)
	require.NoError(t, err)
	require.Equal(t, host.OutcomeBlocked, result.Outcome)
	require.True(t, apierrors.IsNotFound(local.Get(ctx, client.ObjectKey{Namespace: tenant.DefaultNamespace, Name: task.Name}, &appsv1.Deployment{})))
	require.NoError(t, management.Delete(ctx, task))
	_, err = c.host.Reconcile(ctx, key)
	require.ErrorContains(t, err, "maintenance-window migration")
	require.NoError(t, management.Get(ctx, key, task))
	require.Contains(t, task.Finalizers, host.TaskFinalizer)
	require.NoError(t, local.Get(ctx, client.ObjectKeyFromObject(legacy), &appsv1.DaemonSet{}))
}
