package node

import (
	"context"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/controller"
	shared "github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Service-only observations never become Kubernetes readiness or placement
// capacity. The current authenticated Lease fences delayed service reports.
func (r *Reconciler) reconcileServiceNode(ctx context.Context, node *v1alpha1.Node) (controller.Result, error) {
	lease, err := r.getHeartbeatLease(ctx, node.Namespace, node.Name)
	if err != nil {
		return controller.Result{Reason: reasonLeaseLookupFailed}, err
	}
	// A name match is not ownership proof. Ignore old-instance or foreign Leases.
	owned := false
	if lease != nil && lease.DeletionTimestamp.IsZero() && len(lease.OwnerReferences) == 1 {
		owner := lease.OwnerReferences[0]
		owned = node.UID != "" && owner.APIVersion == v1alpha1.GroupVersion.String() && owner.Kind == "Node" && owner.Name == node.Name && owner.UID == node.UID
	}
	if !owned {
		lease = nil
	}
	now := r.now()
	heartbeat := controller.ObserveLeaseHeartbeat(lease, nil, now, shared.HeartbeatTimeouts{Override: r.LeaseTimeout, Grace: r.LeaseGracePeriod})
	connected := !heartbeat.Expired() && lease != nil && lease.Spec.HolderIdentity != nil && *lease.Spec.HolderIdentity != ""
	connectionReason := nodeConnectionReason(heartbeat.State)
	serviceStatus, serviceReason := metav1.ConditionUnknown, "ServiceObservationMissing"
	if observation := node.Status.AgentService; observation != nil {
		if !connected || node.Status.NodeServiceSessionID != observation.SessionID || observation.SessionID != *lease.Spec.HolderIdentity || observation.ReceivedAt.After(now) || now.Sub(observation.ReceivedAt.Time) > 30*time.Second {
			serviceReason = "ServiceObservationStale"
		} else if observation.Healthy {
			serviceStatus, serviceReason = metav1.ConditionTrue, "ManagementServiceRunning"
		} else {
			serviceStatus, serviceReason = metav1.ConditionFalse, "ManagementServiceUnhealthy"
		}
	}
	before := node.DeepCopy()
	executionStatus, executionReason := metav1.ConditionUnknown, "ExecutionObservationMissing"
	if serviceReason == "ManagementServiceRunning" || serviceReason == "ManagementServiceUnhealthy" {
		if node.Status.AgentService.ExecutionSupported {
			executionStatus, executionReason = metav1.ConditionTrue, "ExecutionProviderAvailable"
		} else {
			executionStatus, executionReason = metav1.ConditionFalse, "ExecutionProviderNotConfigured"
		}
	}
	mutations := []shared.ConditionMutation{
		{Condition: metav1.Condition{Type: v1alpha1.ConditionTypeAgentConnected, Status: boolConditionStatus(connected), Reason: connectionReason}},
		{Condition: metav1.Condition{Type: "AgentServiceReady", Status: serviceStatus, Reason: serviceReason}},
		{Condition: metav1.Condition{Type: v1alpha1.ConditionTypeRuntimeReady, Status: executionStatus, Reason: executionReason}},
		{Condition: metav1.Condition{Type: v1alpha1.ConditionTypeReady, Status: metav1.ConditionFalse, Reason: executionReason}},
		{Condition: metav1.Condition{Type: v1alpha1.ConditionTypeSchedulable, Status: metav1.ConditionFalse, Reason: executionReason}},
	}
	validationStatus, validationReason := metav1.ConditionTrue, "SpecValidated"
	if len(node.Spec.Operations) != 0 {
		validationStatus, validationReason = metav1.ConditionFalse, "WorkloadOperationsUnsupported"
	}
	mutations = append(mutations, shared.ConditionMutation{Condition: metav1.Condition{
		Type: v1alpha1.ConditionTypeValidated, Status: validationStatus, Reason: validationReason,
		ObservedGeneration: node.Generation,
	}})
	if node.Spec.Unschedulable {
		mutations[4].Condition.Reason = v1alpha1.ConditionReasonUnschedulable
	}
	backendStatus, backendReason := metav1.ConditionUnknown, "BackendObservationMissing"
	if serviceReason == "ManagementServiceRunning" || serviceReason == "ManagementServiceUnhealthy" {
		if backend := node.Status.BackendObservation; backend != nil && backend.Type == node.Spec.Runtime.Type {
			switch backend.State {
			case "Available":
				backendStatus, backendReason = metav1.ConditionTrue, "BackendReachable"
			case "Unavailable":
				backendStatus, backendReason = metav1.ConditionFalse, "BackendProbeFailed"
			case "NotConfigured":
				backendStatus, backendReason = metav1.ConditionFalse, "BackendNotConfigured"
			}
		}
	} else {
		backendReason = "BackendObservationStale"
	}
	mutations = append(mutations, shared.ConditionMutation{Condition: metav1.Condition{Type: "BackendAvailable", Status: backendStatus, Reason: backendReason}})
	changed := shared.ApplyConditionMutations(&node.Status.Conditions, node.Generation, mutations)
	node.Status.LastHeartbeatTime = controller.HeartbeatTime(heartbeat)
	node.Status.Phase = nodePhase(node, connected)
	if changed || node.Status.Phase != before.Status.Phase {
		node.Status.LastStatusChangeTime = &metav1.Time{Time: now}
	}
	if err := r.Status().Patch(ctx, node, client.MergeFromWithOptions(before, client.MergeFromWithOptimisticLock{})); err != nil {
		return controller.Result{Reason: controller.ReasonReconcileFailed}, err
	}
	return controller.Result{Outcome: shared.OutcomeSucceeded, Reason: "ServiceNodeObserved", Retry: shared.RetryDirective{Class: shared.RetryInProgress, After: 10 * time.Second}}, nil
}
