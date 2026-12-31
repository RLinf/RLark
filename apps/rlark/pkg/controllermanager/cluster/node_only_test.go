package cluster

import (
	"context"
	"testing"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodehealth"
	"github.com/stretchr/testify/require"
	coordinationv1 "k8s.io/api/coordination/v1"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestNodeOnlyClusterAggregatesMixedServicesAndRecovers(t *testing.T) {
	ctx, now := context.Background(), time.Now()
	cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "fleet", UID: "cluster-uid", Generation: 1}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "fleet-nodes", ManagementMode: v1alpha1.ClusterManagementModeNodeOnly}}
	scheme := runtime.NewScheme()
	require.NoError(t, v1alpha1.AddToScheme(scheme))
	require.NoError(t, coordinationv1.AddToScheme(scheme))
	objects := []client.Object{cluster}
	objects = append(objects, &v1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "unrelated-task", Namespace: "fleet-nodes"}})
	for _, kind := range []v1alpha1.AgentType{v1alpha1.AgentTypeDocker, v1alpha1.AgentTypeRaw} {
		name, session := string(kind), "session-"+string(kind)
		node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "fleet-nodes", UID: types.UID(name), OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Cluster", Name: cluster.Name, UID: cluster.UID}}}, Spec: v1alpha1.NodeSpec{Runtime: v1alpha1.NodeRuntimeReference{Type: kind}}, Status: v1alpha1.NodeStatus{NodeServiceSessionID: session, AgentService: &v1alpha1.NodeAgentService{SessionID: session, Healthy: true, ReceivedAt: metav1.NewTime(now)}}}
		duration, renewed := int32(60), metav1.NewMicroTime(now)
		lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{Name: "node-heartbeat-" + name, Namespace: node.Namespace, OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Node", Name: node.Name, UID: node.UID}}}, Spec: coordinationv1.LeaseSpec{HolderIdentity: &session, LeaseDurationSeconds: &duration, RenewTime: &renewed}}
		objects = append(objects, node, lease)
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&v1alpha1.Cluster{}, &v1alpha1.Node{}).WithObjects(objects...).Build()
	r := &Reconciler{Client: c}
	check := func(at time.Time, phase v1alpha1.ClusterPhase, healthy int32) {
		require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(cluster), cluster))
		_, err := r.reconcileNodeOnly(ctx, cluster, at)
		require.NoError(t, err)
		require.Equal(t, phase, cluster.Status.Phase)
		require.Equal(t, healthy, cluster.Status.HealthyServiceNodes)
		require.Zero(t, cluster.Status.ReadyNodes)
		require.Nil(t, cluster.Status.LastHeartbeatTime)
		require.Equal(t, "ClusterAgentNotApplicable", apimeta.FindStatusCondition(cluster.Status.Conditions, v1alpha1.ConditionTypeAgentConnected).Reason)
		require.Equal(t, metav1.ConditionFalse, apimeta.FindStatusCondition(cluster.Status.Conditions, v1alpha1.ConditionTypeReady).Status)
	}
	check(now, v1alpha1.ClusterOnline, 2)
	// Duplicate reconciliation is idempotent and does not need a Cluster heartbeat.
	check(now, v1alpha1.ClusterOnline, 2)
	var raw v1alpha1.Node
	require.NoError(t, c.Get(ctx, client.ObjectKey{Namespace: "fleet-nodes", Name: "Raw"}, &raw))
	raw.Status.AgentService.ReceivedAt = metav1.NewTime(now.Add(-31 * time.Second))
	require.NoError(t, c.Status().Update(ctx, &raw))
	check(now, v1alpha1.ClusterDowngraded, 1)
	check(now.Add(31*time.Second), v1alpha1.ClusterOffline, 0)
	raw.Status.AgentService.ReceivedAt = metav1.NewTime(now)
	require.NoError(t, c.Status().Update(ctx, &raw))
	check(now, v1alpha1.ClusterOnline, 2)
	cluster.Spec.Draining = true
	cluster.Generation++
	require.NoError(t, c.Update(ctx, cluster))
	check(now, v1alpha1.ClusterOnline, 2)
	validated := apimeta.FindStatusCondition(cluster.Status.Conditions, v1alpha1.ConditionTypeValidated)
	var untouched v1alpha1.Task
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: "unrelated-task", Namespace: "fleet-nodes"}, &untouched))
	require.False(t, untouched.Spec.Suspended, "unsupported direct API drain must not suspend Tasks")
	require.Equal(t, "WorkloadOperationsUnsupported", validated.Reason)
	require.Equal(t, cluster.Generation, validated.ObservedGeneration)
	cluster.Spec.Draining = false
	cluster.Generation++
	require.NoError(t, c.Update(ctx, cluster))
	check(now, v1alpha1.ClusterOnline, 2)
	require.Equal(t, metav1.ConditionTrue, apimeta.FindStatusCondition(cluster.Status.Conditions, v1alpha1.ConditionTypeValidated).Status)
	// Delete both nodes: do not retain old healthy counts or report an empty fleet healthy.
	for _, name := range []string{"Raw", "Docker"} {
		require.NoError(t, c.Delete(ctx, &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "fleet-nodes"}}))
	}
	check(now, v1alpha1.ClusterOffline, 0)
	require.Equal(t, "NoNodesRegistered", apimeta.FindStatusCondition(cluster.Status.Conditions, "AccessReady").Reason)
}

func TestNodeOnlyServiceHealthRejectsForeignSessionsAndOwnership(t *testing.T) {
	now := time.Now()
	cluster := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "fleet", UID: "cluster"}}
	node := &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node", UID: "node", OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Cluster", Name: "fleet", UID: "cluster"}}}, Spec: v1alpha1.NodeSpec{Runtime: v1alpha1.NodeRuntimeReference{Type: v1alpha1.AgentTypeRaw}}, Status: v1alpha1.NodeStatus{NodeServiceSessionID: "session", AgentService: &v1alpha1.NodeAgentService{SessionID: "session", Healthy: true, ReceivedAt: metav1.NewTime(now)}}}
	session, duration, renewed := "session", int32(60), metav1.NewMicroTime(now)
	lease := &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "Node", Name: "node", UID: "node"}}}, Spec: coordinationv1.LeaseSpec{HolderIdentity: &session, LeaseDurationSeconds: &duration, RenewTime: &renewed}}
	for _, mutate := range []func(*v1alpha1.Node, *coordinationv1.Lease){
		func(n *v1alpha1.Node, l *coordinationv1.Lease) { n.OwnerReferences[0].UID = "old-cluster" },
		func(n *v1alpha1.Node, l *coordinationv1.Lease) { l.OwnerReferences[0].UID = "old-node" },
		func(n *v1alpha1.Node, l *coordinationv1.Lease) { n.Status.AgentService.SessionID = "old-session" },
		func(n *v1alpha1.Node, l *coordinationv1.Lease) {
			n.Status.AgentService.ReceivedAt = metav1.NewTime(now.Add(time.Minute))
		},
		func(n *v1alpha1.Node, l *coordinationv1.Lease) {
			stamp := metav1.NewMicroTime(now.Add(-2 * time.Minute))
			l.Spec.RenewTime = &stamp
		},
	} {
		n, l := node.DeepCopy(), lease.DeepCopy()
		mutate(n, l)
		_, healthy := nodehealth.NodeServiceHealth(cluster, n, l, now)
		require.False(t, healthy)
	}
}
