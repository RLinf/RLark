package node

import (
	"context"
	"testing"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestServiceNodeNeverInfersExecutionFromConnection(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name, session string
		age           time.Duration
		want          metav1.ConditionStatus
	}{
		{"fresh", "current", time.Second, metav1.ConditionTrue},
		{"stale", "current", 31 * time.Second, metav1.ConditionUnknown},
		{"old-session", "old", time.Second, metav1.ConditionUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := runtime.NewScheme()
			require.NoError(t, v1alpha1.AddToScheme(scheme))
			require.NoError(t, coordinationv1.AddToScheme(scheme))
			node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", Namespace: "scope", UID: "object", Generation: 1}, Spec: v1alpha1.NodeSpec{Runtime: v1alpha1.NodeRuntimeReference{Type: v1alpha1.AgentTypeDocker}}, Status: v1alpha1.NodeStatus{AgentService: &v1alpha1.NodeAgentService{SessionID: tc.session, Healthy: true, ReceivedAt: metav1.NewTime(now.Add(-tc.age))}, BackendObservation: &v1alpha1.NodeBackendObservation{Type: v1alpha1.AgentTypeDocker, State: "Available"}}}
			holder := "current"
			node.Status.NodeServiceSessionID = holder
			duration := int32(60)
			stamp := metav1.NewMicroTime(now.Add(-time.Second))
			lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: "node-heartbeat-node", Namespace: "scope", OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Node", Name: node.Name, UID: node.UID}}}, Spec: coordinationv1.LeaseSpec{HolderIdentity: &holder, LeaseDurationSeconds: &duration, RenewTime: &stamp}}
			c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(node).WithObjects(node, lease).Build()
			node.Spec.Operations = []v1alpha1.NodeOperationRequest{{ID: "unsupported", Type: v1alpha1.NodeOperationDrain}}
			require.NoError(t, c.Update(context.Background(), node))
			r := &Reconciler{Client: c, Now: func() time.Time { return now }}
			_, err := r.reconcileServiceNode(context.Background(), node)
			require.NoError(t, err)
			require.NoError(t, c.Get(context.Background(), types.NamespacedName{Name: "node", Namespace: "scope"}, node))
			require.Equal(t, tc.want, apimeta.FindStatusCondition(node.Status.Conditions, "AgentServiceReady").Status)
			require.Equal(t, tc.want, apimeta.FindStatusCondition(node.Status.Conditions, "BackendAvailable").Status)
			require.Equal(t, metav1.ConditionFalse, apimeta.FindStatusCondition(node.Status.Conditions, v1alpha1.ConditionTypeReady).Status)
			require.Equal(t, metav1.ConditionFalse, apimeta.FindStatusCondition(node.Status.Conditions, v1alpha1.ConditionTypeSchedulable).Status)
			require.Nil(t, node.Status.KubernetesReady)
			require.Equal(t, "WorkloadOperationsUnsupported", apimeta.FindStatusCondition(node.Status.Conditions, v1alpha1.ConditionTypeValidated).Reason)
			require.Equal(t, node.Generation, apimeta.FindStatusCondition(node.Status.Conditions, v1alpha1.ConditionTypeValidated).ObservedGeneration)
			require.Empty(t, node.Status.DrainOperations)
			node.Spec.Operations = nil
			// Fake clients do not advance generation on Spec updates.
			node.Generation++
			require.NoError(t, c.Update(context.Background(), node))
			_, err = r.reconcileServiceNode(context.Background(), node)
			require.NoError(t, err)
			require.Equal(t, metav1.ConditionTrue, apimeta.FindStatusCondition(node.Status.Conditions, v1alpha1.ConditionTypeValidated).Status)
			require.Equal(t, node.Generation, apimeta.FindStatusCondition(node.Status.Conditions, v1alpha1.ConditionTypeValidated).ObservedGeneration)
			lease.OwnerReferences[0].UID = "replacement"
			require.NoError(t, c.Update(context.Background(), lease))
			_, err = r.reconcileServiceNode(context.Background(), node)
			require.NoError(t, err)
			require.Equal(t, metav1.ConditionFalse, apimeta.FindStatusCondition(node.Status.Conditions, v1alpha1.ConditionTypeAgentConnected).Status)
		})
	}
}
