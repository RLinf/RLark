package cluster

import (
	"context"
	"fmt"
	"reflect"
	"time"

	v1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/controllermanager/controller"
	"github.com/rlinf/rlark/apps/rlark/pkg/nodehealth"
	shared "github.com/rlinf/rlark/apps/rlark/pkg/reconcile"
	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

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
	before := cluster.DeepCopy()
	access, reason := nodehealth.ApplyNodeServices(cluster, nodes.Items, leases.Items, now)
	cluster.Status.LastHeartbeatTime = nil // NodeOnly clusters do not have a Cluster Agent.
	cluster.Status.ObservedGeneration = cluster.Generation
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
