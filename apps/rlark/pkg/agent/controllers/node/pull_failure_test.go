package node

import (
	"bytes"
	"context"
	"errors"
	"testing"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/base"
	"github.com/rlinf/rlark/apps/rlark/pkg/agent/controllers/task/compatibility/kubernetes/kubernetesobjects"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type pullFailureClient struct {
	client.Client
	backendKey, statusKey string
	failure               error
}

func (c *pullFailureClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	data, err := patch.Data(obj)
	if err != nil {
		return err
	}
	if c.backendKey != "" && bytes.Contains(data, []byte(c.backendKey)) {
		return c.failure
	}
	return c.Client.Patch(ctx, obj, patch, opts...)
}

func (c *pullFailureClient) Status() client.SubResourceWriter {
	return &pullFailureStatus{SubResourceWriter: c.Client.Status(), c: c}
}

type pullFailureStatus struct {
	client.SubResourceWriter
	c *pullFailureClient
}

func (s *pullFailureStatus) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
	data, err := patch.Data(obj)
	if err != nil {
		return err
	}
	if s.c.statusKey != "" && bytes.Contains(data, []byte(s.c.statusKey)) {
		return s.c.failure
	}
	return s.SubResourceWriter.Patch(ctx, obj, patch, opts...)
}

func TestPullMetadataFailuresDoNotBlockDrainOrScheduling(t *testing.T) {
	for _, tc := range []struct{ name, backendKey, statusKey string }{
		{"label backend", nodeLabelsOwnerAnnotation, ""},
		{"annotation backend", nodeAnnotationsOwnerAnnotation, ""},
		{"label feedback", "", "nodeLabelsStatus"},
		{"annotation feedback", "", "nodeAnnotationsStatus"},
		{"both backends", "-owner", ""},
		{"both feedbacks", "", "Status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			management := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "management", Generation: 1}, Spec: v1alpha1.NodeSpec{
				NodeLabels: map[string]string{"team": "a"}, NodeAnnotations: map[string]string{"note": "text"}, Unschedulable: true,
				Operations: []v1alpha1.NodeOperationRequest{{ID: "drain", Type: v1alpha1.NodeOperationDrain}},
			}}
			task := &v1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "task", Namespace: "scope", UID: "task-uid"}}
			local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend", Labels: map[string]string{"foreign": "keep"}}}
			pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "pod", Namespace: "workload", Annotations: map[string]string{
				kubernetesobjects.ManagementTaskNameAnnotation:      task.Name,
				kubernetesobjects.ManagementTaskNamespaceAnnotation: task.Namespace,
				kubernetesobjects.ManagementTaskUIDAnnotation:       string(task.UID),
			}}, Spec: corev1.PodSpec{NodeName: local.Name}}
			failure := errors.New("injected metadata failure")
			managementClient := &pullFailureClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(management).WithObjects(management, task).Build(), statusKey: tc.statusKey, failure: failure}
			backend := &pullFailureClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local, pod).WithIndex(&corev1.Pod{}, podNodeNameField, func(obj client.Object) []string {
				return []string{obj.(*corev1.Pod).Spec.NodeName}
			}).Build(), backendKey: tc.backendKey, failure: failure}
			r := &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: managementClient, LocalKubeClient: backend})}
			request := reconcile.Request{NamespacedName: client.ObjectKeyFromObject(management)}
			for pass := 0; pass < 2; pass++ {
				result, err := r.Reconcile(ctx, request)
				require.ErrorIs(t, err, failure, "preserve errors for retry, including suppressed feedback")
				if tc.name == "both backends" || tc.name == "both feedbacks" {
					require.ErrorContains(t, err, "reconcile labels")
					require.ErrorContains(t, err, "reconcile annotations")
				}
				require.Equal(t, drainRequeueInterval, result.RequeueAfter)
				require.NoError(t, backend.Get(ctx, client.ObjectKeyFromObject(local), local))
				require.Equal(t, "true", local.Labels[nodeUnschedulableLabel])
				require.Equal(t, "keep", local.Labels["foreign"])
				require.False(t, local.Spec.Unschedulable, "do not cordon native Kubernetes scheduling")
				require.NoError(t, managementClient.Get(ctx, client.ObjectKeyFromObject(task), task))
				require.Equal(t, []v1alpha1.TaskDrainRequest{{OperationID: "drain", NodeUID: "backend", NodeName: "node"}}, task.Spec.DrainRequests)
			}
			if tc.name == "label backend" || tc.name == "label feedback" {
				require.NoError(t, managementClient.Get(ctx, request.NamespacedName, management))
				require.Equal(t, v1alpha1.NodeAnnotationsApplied, management.Status.NodeAnnotationsStatus.State,
					"label failure must not block independent annotations")
			}
			// Repair and restart: persisted effects/ownership survive failed feedback.
			backend.backendKey, managementClient.statusKey = "", ""
			r = &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: managementClient, LocalKubeClient: backend})}
			_, err := r.Reconcile(ctx, request)
			require.NoError(t, err)
			require.NoError(t, managementClient.Get(ctx, request.NamespacedName, management))
			require.Equal(t, v1alpha1.NodeLabelsApplied, management.Status.NodeLabelsStatus.State)
			require.Equal(t, v1alpha1.NodeAnnotationsApplied, management.Status.NodeAnnotationsStatus.State)
			// Release and resume must also run when metadata starts failing again.
			management.Spec.Operations = nil
			management.Spec.Unschedulable = false
			management.Spec.NodeLabels["team"] = "b"
			management.Spec.NodeAnnotations["note"] = "updated"
			management.Generation++
			require.NoError(t, managementClient.Update(ctx, management))
			backend.backendKey, managementClient.statusKey = tc.backendKey, tc.statusKey
			_, err = r.Reconcile(ctx, request)
			require.ErrorIs(t, err, failure)
			require.NoError(t, managementClient.Get(ctx, types.NamespacedName{Name: task.Name, Namespace: task.Namespace}, task))
			require.Empty(t, task.Spec.DrainRequests)
			require.NoError(t, backend.Get(ctx, client.ObjectKeyFromObject(local), local))
			require.NotContains(t, local.Labels, nodeUnschedulableLabel)
		})
	}
}

func TestPullRereadsStateAndStopsOnReplacementOrCancellation(t *testing.T) {
	for _, change := range []string{"desired state", "management replacement", "backend replacement", "cancellation"} {
		t.Run(change, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			scheme := runtime.NewScheme()
			require.NoError(t, corev1.AddToScheme(scheme))
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			management := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "management", Generation: 1}, Spec: v1alpha1.NodeSpec{
				NodeLabels: map[string]string{"team": "a"}, NodeAnnotations: map[string]string{"note": "old"}, Unschedulable: true,
			}}
			local := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "backend"}}
			managementClient := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(management).WithObjects(management).Build()
			backend := &labelFaultClient{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(local).Build()}
			backend.afterPatch = func() {
				backend.afterPatch = nil
				switch change {
				case "desired state":
					current := &v1alpha1.Node{}
					require.NoError(t, managementClient.Get(ctx, client.ObjectKeyFromObject(management), current))
					current.Spec.Unschedulable = false
					current.Spec.NodeAnnotations["note"] = "current"
					current.Generation++
					require.NoError(t, managementClient.Update(ctx, current))
				case "management replacement":
					require.NoError(t, managementClient.Delete(ctx, management))
					replacement := management.DeepCopy()
					replacement.UID, replacement.ResourceVersion = "replacement", ""
					require.NoError(t, managementClient.Create(ctx, replacement))
				case "backend replacement":
					require.NoError(t, backend.Delete(ctx, local))
					replacement := local.DeepCopy()
					replacement.UID, replacement.ResourceVersion = "replacement", ""
					require.NoError(t, backend.Create(ctx, replacement))
				case "cancellation":
					cancel()
				}
			}
			r := &pullNodeReconciler{c: NewNodeController(base.Controller{ManagementClient: managementClient, LocalKubeClient: backend})}
			_, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(management)})
			require.Error(t, err)
			require.NoError(t, backend.Get(context.Background(), client.ObjectKeyFromObject(local), local))
			require.NotContains(t, local.Labels, nodeUnschedulableLabel, "do not apply stale scheduling intent")
			if change == "desired state" {
				require.Equal(t, "current", local.Annotations["note"], "later steps must reread desired state despite earlier status CAS failure")
			} else {
				require.NotContains(t, local.Annotations, "note", "do not continue on a replacement instance or canceled context")
			}
		})
	}
}
