package cluster

import (
	"context"
	"fmt"
	"reflect"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/controller"
	shared "github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// nodeOnlyServiceHealth trusts only fresh, session-bound observations on Nodes
// owned by this Cluster instance. Runtime is not used to infer management mode.
func nodeOnlyServiceHealth(cluster *v1alpha1.Cluster, node *v1alpha1.Node, lease *coordinationv1.Lease, now time.Time) (connected, healthy bool) {
	if !node.DeletionTimestamp.IsZero() || tenant.IDOf(node) != tenant.IDOf(cluster) || len(node.OwnerReferences) != 1 || cluster.UID == "" {
		return false, false
	}
	owner := node.OwnerReferences[0]
	if owner.APIVersion != v1alpha1.GroupVersion.String() || owner.Kind != "Cluster" || owner.Name != cluster.Name || owner.UID != cluster.UID {
		return false, false
	}
	if node.Spec.Runtime.Type != v1alpha1.AgentTypeDocker && node.Spec.Runtime.Type != v1alpha1.AgentTypeRaw {
		return false, false
	}
	if lease == nil || !lease.DeletionTimestamp.IsZero() || len(lease.OwnerReferences) != 1 || node.UID == "" || lease.Spec.HolderIdentity == nil || *lease.Spec.HolderIdentity == "" || *lease.Spec.HolderIdentity != node.Status.NodeServiceSessionID {
		return false, false
	}
	leaseOwner := lease.OwnerReferences[0]
	if leaseOwner.APIVersion != v1alpha1.GroupVersion.String() || leaseOwner.Kind != "Node" || leaseOwner.Name != node.Name || leaseOwner.UID != node.UID {
		return false, false
	}
	if lease.Spec.RenewTime == nil || lease.Spec.RenewTime.After(now) {
		return false, false
	}
	heartbeat := controller.ObserveLeaseHeartbeat(lease, nil, now, shared.HeartbeatTimeouts{})
	if heartbeat.Expired() {
		return false, false
	}
	observation := node.Status.AgentService
	if observation == nil || observation.SessionID != node.Status.NodeServiceSessionID || observation.ReceivedAt.After(now) || now.Sub(observation.ReceivedAt.Time) > 30*time.Second {
		return true, false
	}
	return true, observation.Healthy
}

func (r *Reconciler) reconcileNodeOnly(ctx context.Context, cluster *v1alpha1.Cluster, now time.Time) (controller.Result, error) {
	if cluster.Spec.AgentNamespace == "" {
		return controller.Result{Reason: controller.ReasonReconcileFailed}, fmt.Errorf("cluster agent namespace is empty")
	}
	var nodes v1alpha1.NodeList
	if err := r.List(ctx, &nodes, client.InNamespace(cluster.Spec.AgentNamespace)); err != nil {
		return controller.Result{Reason: reasonObserveFailed}, fmt.Errorf("list node services: %w", err)
	}
	var leases coordinationv1.LeaseList
	if err := r.List(ctx, &leases, client.InNamespace(cluster.Spec.AgentNamespace)); err != nil {
		return controller.Result{Reason: reasonObserveFailed}, fmt.Errorf("list node service leases: %w", err)
	}
	byName := make(map[string]*coordinationv1.Lease, len(leases.Items))
	for i := range leases.Items {
		byName[leases.Items[i].Name] = &leases.Items[i]
	}
	before := cluster.DeepCopy()
	cluster.Status.TotalNodes = int32(len(nodes.Items))
	cluster.Status.ConnectedNodes, cluster.Status.HealthyServiceNodes = 0, 0
	cluster.Status.UnschedulableNodes = 0
	for i := range nodes.Items {
		node := &nodes.Items[i]
		connected, healthy := nodeOnlyServiceHealth(cluster, node, byName["node-heartbeat-"+node.Name], now)
		if connected {
			cluster.Status.ConnectedNodes++
		}
		if healthy {
			cluster.Status.HealthyServiceNodes++
		}
		if node.Spec.Unschedulable {
			cluster.Status.UnschedulableNodes++
		}
	}
	cluster.Status.ReadyNodes, cluster.Status.OnlineNodes = 0, 0
	cluster.Status.DisconnectedNodes = cluster.Status.TotalNodes - cluster.Status.ConnectedNodes
	cluster.Status.DegradedNodes = cluster.Status.ConnectedNodes - cluster.Status.HealthyServiceNodes
	cluster.Status.LastHeartbeatTime = nil // No invented Cluster Agent heartbeat.
	cluster.Status.ObservedGeneration = cluster.Generation
	access, reason := metav1.ConditionFalse, "NoNodesRegistered"
	cluster.Status.Phase = v1alpha1.ClusterOffline
	if cluster.Status.TotalNodes > 0 {
		reason = "NodeServicesUnavailable"
		if cluster.Status.HealthyServiceNodes == cluster.Status.TotalNodes {
			access, reason = metav1.ConditionTrue, "NodeServicesHealthy"
			cluster.Status.Phase = v1alpha1.ClusterOnline
		} else if cluster.Status.HealthyServiceNodes > 0 {
			reason = "NodeServicesDegraded"
			cluster.Status.Phase = v1alpha1.ClusterDowngraded
		}
	}
	cluster.Status.DominantFailureReason = ""
	if access != metav1.ConditionTrue {
		cluster.Status.DominantFailureReason = reason
	}
	if cluster.Spec.Cordoned {
		cluster.Status.Phase = v1alpha1.ClusterCordoned
	}
	if cluster.Spec.Delisted {
		cluster.Status.Phase = v1alpha1.ClusterDelisted
	}
	validationStatus, validationReason := metav1.ConditionTrue, "SpecValidated"
	if cluster.Spec.Draining {
		validationStatus, validationReason = metav1.ConditionFalse, "WorkloadOperationsUnsupported"
	}
	retireDrainCondition(&cluster.Status.Conditions)
	shared.ApplyConditionMutations(&cluster.Status.Conditions, 0, []shared.ConditionMutation{
		{Condition: metav1.Condition{Type: v1alpha1.ConditionTypeValidated, Status: validationStatus, Reason: validationReason, ObservedGeneration: cluster.Generation, LastTransitionTime: metav1.NewTime(now)}},
		{Condition: metav1.Condition{Type: v1alpha1.ConditionTypeAgentConnected, Status: metav1.ConditionUnknown, Reason: "ClusterAgentNotApplicable", Message: "NodeOnly clusters do not use a Cluster Agent.", LastTransitionTime: metav1.NewTime(now)}},
		{Condition: metav1.Condition{Type: "AccessReady", Status: access, Reason: reason, Message: "Access health is aggregated from fresh, owned node service observations; it is not execution readiness.", LastTransitionTime: metav1.NewTime(now)}},
		{Condition: metav1.Condition{Type: v1alpha1.ConditionTypeReady, Status: metav1.ConditionFalse, Reason: "ExecutionProviderNotConfigured", LastTransitionTime: metav1.NewTime(now)}},
	})
	if cluster.Status.Phase != before.Status.Phase {
		cluster.Status.LastStatusChangeTime = &metav1.Time{Time: now}
	}
	if !reflect.DeepEqual(cluster.Status, before.Status) {
		if err := r.Status().Patch(ctx, cluster, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
			return controller.Result{Reason: controller.ReasonStatusWriteFailed}, fmt.Errorf("patch node-only Cluster status: %w", err)
		}
	}
	return controller.Result{Outcome: shared.OutcomeSucceeded, Reason: reason, Retry: shared.RetryDirective{Class: shared.RetryInProgress, After: 10 * time.Second}}, nil
}
